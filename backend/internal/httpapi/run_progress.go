package httpapi

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	sqlcdb "lensadata/backend/internal/db"
	"lensadata/backend/internal/jobs"
)

type runProgressPostReq struct {
	Progress       map[string]any `json:"progress"`
	Status         string         `json:"status,omitempty"`
	CheckpointPath string         `json:"checkpoint_path,omitempty"`
	// Optional per-service incremental watermarks reported by the worker when a
	// query/access history phase finishes (RFC3339 UTC timestamps).
	QueryHistoryWatermark  string `json:"query_history_watermark,omitempty"`
	AccessHistoryWatermark string `json:"access_history_watermark,omitempty"`
}

// handlePostRunProgress receives stateful Snowflake ingest progress from the
// ingestion worker (service-token auth, same contract as /ingestion/events).
func (s *Server) handlePostRunProgress(w http.ResponseWriter, r *http.Request) {
	if !verifyServiceToken(r, s.cfg.IngestionServiceToken) {
		WriteError(w, r, http.StatusUnauthorized, "unauthorized", "Invalid service token")
		return
	}
	runID := strings.TrimSpace(chi.URLParam(r, "run_id"))
	if runID == "" || len(runID) > 200 {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid run_id")
		return
	}
	var req runProgressPostReq
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid JSON body")
		return
	}
	if req.Progress == nil {
		req.Progress = map[string]any{}
	}
	raw, err := json.Marshal(req.Progress)
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid progress object")
		return
	}
	params := sqlcdb.UpdateIngestionRunProgressParams{
		Progress: raw,
		RunID:    runID,
	}
	if p := strings.TrimSpace(req.CheckpointPath); p != "" {
		params.CheckpointPath = pgtype.Text{String: p, Valid: true}
	}
	status := strings.ToLower(strings.TrimSpace(req.Status))
	switch status {
	case "completed", "failed", "partial":
		params.Status = pgtype.Text{String: status, Valid: true}
	default:
		status = ""
	}
	updated, uerr := s.pool.Queries.UpdateIngestionRunProgress(r.Context(), params)
	if uerr != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to store run progress")
		return
	}
	if updated == 0 {
		WriteError(w, r, http.StatusNotFound, "not_found", "Run not found")
		return
	}
	// Persist lineage-history watermarks on the owning service so the next run
	// starts from the last completed window (incremental history mode).
	if req.QueryHistoryWatermark != "" || req.AccessHistoryWatermark != "" {
		if runRow, rerr := s.pool.Queries.GetIngestionRunProgress(r.Context(), runID); rerr == nil && runRow.ServiceID.Valid {
			if t, perr := time.Parse(time.RFC3339Nano, strings.TrimSpace(req.QueryHistoryWatermark)); perr == nil {
				_, _ = s.pool.Queries.UpdateServiceQueryHistoryWatermark(r.Context(), sqlcdb.UpdateServiceQueryHistoryWatermarkParams{
					Watermark: pgtype.Timestamptz{Time: t.UTC(), Valid: true}, ID: runRow.ServiceID,
				})
			}
			if t, perr := time.Parse(time.RFC3339Nano, strings.TrimSpace(req.AccessHistoryWatermark)); perr == nil {
				_, _ = s.pool.Queries.UpdateServiceAccessHistoryWatermark(r.Context(), sqlcdb.UpdateServiceAccessHistoryWatermarkParams{
					Watermark: pgtype.Timestamptz{Time: t.UTC(), Valid: true}, ID: runRow.ServiceID,
				})
			}
		}
	}
	if status == "completed" || status == "failed" || status == "partial" {
		// The ingestion worker reports terminal states for resumed/async runs that
		// the job-worker is also polling; keep finished_at/error in sync.
		var em pgtype.Text
		if status != "completed" {
			if msg, ok := req.Progress["error"].(string); ok && msg != "" {
				em = pgtype.Text{String: msg, Valid: true}
			}
		}
		fin := pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true}
		_, _ = s.pool.Queries.UpdateIngestionRunState(r.Context(), sqlcdb.UpdateIngestionRunStateParams{
			Status: status, ErrorMessage: em, FinishedAt: fin, RunID: runID,
		})
	}
	WriteJSON(w, http.StatusAccepted, map[string]any{"accepted": true, "run_id": runID})
}

// handleGetRunProgress returns the stored progress for one ingestion run.
// Session auth, same permissions as the run list/logs.
func (s *Server) handleGetRunProgress(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAnyGlobal(w, r, "ingestion:read", "ingestion:run", "admin:manage"); !ok {
		return
	}
	runID := strings.TrimSpace(chi.URLParam(r, "run_id"))
	if runID == "" {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid run_id")
		return
	}
	row, err := s.pool.Queries.GetIngestionRunProgress(r.Context(), runID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Run not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load run progress")
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"run_id":          row.RunID,
		"status":          row.Status,
		"service_id":      uuidPtrFromPg(row.ServiceID),
		"progress":        rawOrEmptyObject(row.Progress),
		"checkpoint_path": nullableText(row.CheckpointPath),
		"error_message":   nullableText(row.ErrorMessage),
		"finished_at":     nullableTime(row.FinishedAt),
	})
}

// handleRetryRun resumes a failed/partial Snowflake run from its checkpoint and
// re-enqueues the River job with the same run_id.
func (s *Server) handleRetryRun(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireIngestionRun(w, r)
	if !ok {
		return
	}
	runID := strings.TrimSpace(chi.URLParam(r, "run_id"))
	if runID == "" {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid run_id")
		return
	}
	ctx := r.Context()
	row, qerr := s.pool.Queries.GetIngestionRunWithService(ctx, runID)
	if qerr != nil {
		if errors.Is(qerr, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Run not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load run")
		return
	}
	if row.Platform != "snowflake" && row.Platform != "powerbi" {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Only Snowflake and Power BI runs can be resumed")
		return
	}
	if row.Platform == "snowflake" && s.snowflakeRunEnqueue == nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Job enqueue is not configured")
		return
	}
	if row.Platform == "powerbi" && s.powerbiRunEnqueue == nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Job enqueue is not configured")
		return
	}
	if row.Status == "queued" || row.Status == "running" {
		WriteError(w, r, http.StatusConflict, "conflict", "Run is already queued or running")
		return
	}
	if !row.IsEnabled {
		WriteError(w, r, http.StatusConflict, "conflict", "Service is disabled")
		return
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to start transaction")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := sqlcdb.New(tx)
	active, aerr := q.HasActiveServiceIngestionRun(ctx, row.ServiceID)
	if aerr != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to check active runs")
		return
	}
	if active {
		WriteError(w, r, http.StatusConflict, "conflict", "Another ingestion run is queued or running for this service")
		return
	}
	if _, rerr := q.RequeueRunForResume(ctx, runID); rerr != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to reset run for resume")
		return
	}
	var cfg map[string]any
	_ = json.Unmarshal(row.ConnectionConfig, &cfg)
	var jobID int64
	var jerr error
	if row.Platform == "powerbi" {
		targetName := ""
		if row.TargetServiceName.Valid {
			targetName = row.TargetServiceName.String
		}
		args := jobs.PowerbiIngestArgs{
			RunID: runID, ServiceID: uuidString(row.ServiceID), ServiceName: row.ServiceName,
			TargetServiceName: targetName,
			Config:            cfg, SecretsEnc: base64.StdEncoding.EncodeToString(row.SecretsEnc),
			Fresh: true,
		}
		jobID, jerr = s.powerbiRunEnqueue(ctx, tx, args)
	} else {
		s.attachLineageWatermarks(ctx, row.ServiceID, cfg)
		args := jobs.SnowflakeIngestArgs{
			RunID: runID, ServiceID: uuidString(row.ServiceID), ServiceName: row.ServiceName,
			Config: cfg, SecretsEnc: base64.StdEncoding.EncodeToString(row.SecretsEnc),
			Fresh: true,
		}
		jobID, jerr = s.snowflakeRunEnqueue(ctx, tx, args)
	}
	if jerr != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to enqueue ingestion job")
		return
	}
	_ = recordAuditQ(ctx, q, AuditEntry{
		Actor:        user,
		Action:       "run.resumed",
		ResourceType: "ingestion_run",
		ResourceID:   runID,
		Before:       map[string]any{"status": row.Status},
		After:        map[string]any{"status": "queued"},
		Metadata: map[string]any{
			"job_id": jobID, "previous_status": row.Status,
		},
	})
	if cerr := tx.Commit(ctx); cerr != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit")
		return
	}
	WriteJSON(w, http.StatusAccepted, map[string]any{"run_id": runID, "job_id": jobID, "status": "running", "resumed": true})
}
