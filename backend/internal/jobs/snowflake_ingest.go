package jobs

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/riverqueue/river"

	sqlcdb "lensadata/backend/internal/db"
	"lensadata/backend/internal/secrets"
)

// SnowflakeIngestArgs triggers a Snowflake metadata extraction run through the
// Python ingestion worker's /internal/ingest-snowflake endpoint.
type SnowflakeIngestArgs struct {
	RunID       string         `json:"run_id"`
	ServiceID   string         `json:"service_id"`
	ServiceName string         `json:"service_name"`
	Config      map[string]any `json:"connection_config"`
	// SecretsEnc is the base64 AES-256-GCM blob from services.secrets_enc; the
	// worker decrypts it with its own SESSION_SECRET-derived key.
	SecretsEnc string `json:"secrets_enc,omitempty"`
}

func (SnowflakeIngestArgs) Kind() string { return "snowflake_ingest" }

// snowflakeJobTimeout must stay above the HTTP client timeout used in Work
// (45m). River's default JobTimeout is 1 minute, which would cancel large
// accounts mid-extraction with "context deadline exceeded".
const snowflakeJobTimeout = 50 * time.Minute

// SnowflakeIngestWorker processes snowflake_ingest jobs.
type SnowflakeIngestWorker struct {
	river.WorkerDefaults[SnowflakeIngestArgs]
	DBTX          sqlcdb.DBTX
	WorkerURL     string
	Token         string
	SecretsKey    []byte
	Logger        *slog.Logger
}

// Timeout overrides River's 1-minute default so full-account Snowflake
// extraction (tables, columns, DDL, tags, query history) can finish.
func (w *SnowflakeIngestWorker) Timeout(*river.Job[SnowflakeIngestArgs]) time.Duration {
	return snowflakeJobTimeout
}

type snowflakeWorkerResp struct {
	OK             bool     `json:"ok"`
	Assets         int      `json:"assets"`
	AssetsEnriched int      `json:"assets_enriched"`
	AssetsStale    int      `json:"assets_stale"`
	Edges          int      `json:"edges"`
	ColumnEdges    int      `json:"column_edges"`
	Warnings       []string `json:"warnings"`
	Error          string   `json:"error"`
}

// Work calls the ingestion-worker, which extracts Snowflake metadata and posts
// chunked events to the API; then updates the ingestion run and service status.
func (w *SnowflakeIngestWorker) Work(ctx context.Context, job *river.Job[SnowflakeIngestArgs]) error {
	logger := w.Logger
	if logger == nil {
		logger = slog.Default()
	}
	args := job.Args
	updateRun := func(status, errMsg string) {
		if w.DBTX == nil {
			return
		}
		q := sqlcdb.New(w.DBTX)
		var em pgtype.Text
		if errMsg != "" {
			if len(errMsg) > 500 {
				errMsg = errMsg[:500]
			}
			em = pgtype.Text{String: errMsg, Valid: true}
		}
		var fin pgtype.Timestamptz
		if status == "completed" || status == "failed" {
			fin = pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true}
		}
		if _, uerr := q.UpdateIngestionRunState(context.Background(), sqlcdb.UpdateIngestionRunStateParams{
			Status: status, ErrorMessage: em, FinishedAt: fin, RunID: args.RunID,
		}); uerr != nil {
			logger.Error("snowflake_run_state_update_failed", "run_id", args.RunID, "error", uerr)
		}
	}
	updateService := func(status string) {
		if w.DBTX == nil || strings.TrimSpace(args.ServiceID) == "" {
			return
		}
		sid, perr := uuid.Parse(strings.TrimSpace(args.ServiceID))
		if perr != nil {
			return
		}
		q := sqlcdb.New(w.DBTX)
		if _, uerr := q.UpdateServiceLastRunStatus(context.Background(), sqlcdb.UpdateServiceLastRunStatusParams{
			Status: pgtype.Text{String: status, Valid: true}, ID: pgtype.UUID{Bytes: sid, Valid: true},
		}); uerr != nil {
			logger.Warn("service_last_run_update_failed", "service_id", args.ServiceID, "error", uerr)
		}
	}

	updateRun("running", "")
	updateService("running")
	w.logRun(args.RunID, "info", "job_worker", "snowflake_job_started", map[string]any{
		"service_id": args.ServiceID, "service_name": args.ServiceName, "job_id": job.ID,
	})

	cfg := args.Config
	if cfg == nil {
		cfg = map[string]any{}
	}
	workerCfg := make(map[string]any, len(cfg)+3)
	for k, v := range cfg {
		workerCfg[k] = v
	}
	if strings.TrimSpace(args.SecretsEnc) != "" && len(w.SecretsKey) > 0 {
		if blob, derr := base64.StdEncoding.DecodeString(args.SecretsEnc); derr == nil {
			if creds, cerr := secrets.Decrypt(w.SecretsKey, blob); cerr == nil {
				for k, v := range creds {
					workerCfg[k] = v
				}
			}
		}
	}
	body, _ := json.Marshal(map[string]any{
		"run_id":            args.RunID,
		"service_id":        args.ServiceID,
		"service_name":      args.ServiceName,
		"connection_config": workerCfg,
	})
	url := strings.TrimRight(w.WorkerURL, "/") + "/internal/ingest-snowflake"
	logger.Debug("calling_ingestion_worker", "run_id", args.RunID, "url", url)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		w.logRun(args.RunID, "error", "job_worker", "snowflake_job_failed", map[string]any{"error": err.Error()})
		updateRun("failed", err.Error())
		updateService("failed")
		return river.JobCancel(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+w.Token)
	client := &http.Client{Timeout: 45 * time.Minute}
	t0 := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		w.logRun(args.RunID, "error", "job_worker", "snowflake_job_failed", map[string]any{
			"error": err.Error(), "duration_ms": time.Since(t0).Milliseconds(),
		})
		updateRun("failed", err.Error())
		updateService("failed")
		return river.JobCancel(fmt.Errorf("call ingestion-worker: %w", err))
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	logger.Debug("ingestion_worker_response", "run_id", args.RunID, "status", resp.StatusCode, "duration_ms", time.Since(t0).Milliseconds())
	if resp.StatusCode >= 300 {
		var parsed snowflakeWorkerResp
		_ = json.Unmarshal(respBody, &parsed)
		msg := parsed.Error
		if msg == "" {
			msg = strings.TrimSpace(string(respBody))
		}
		msg = fmt.Sprintf("ingestion-worker returned %d: %s", resp.StatusCode, msg)
		w.logRun(args.RunID, "error", "job_worker", "snowflake_job_failed", map[string]any{"error": msg})
		updateRun("failed", msg)
		updateService("failed")
		return river.JobCancel(fmt.Errorf("%s", msg))
	}
	var parsed snowflakeWorkerResp
	_ = json.Unmarshal(respBody, &parsed)
	// Partial success when warnings exist but assets were ingested.
	status := "completed"
	if len(parsed.Warnings) > 0 && parsed.Assets == 0 {
		status = "partial"
	}
	w.logRun(args.RunID, "info", "job_worker", "snowflake_job_finished", map[string]any{
		"status": status, "assets": parsed.Assets, "edges": parsed.Edges,
		"column_edges": parsed.ColumnEdges, "assets_enriched": parsed.AssetsEnriched,
		"assets_stale": parsed.AssetsStale, "warnings": len(parsed.Warnings),
		"duration_ms": time.Since(t0).Milliseconds(),
	})
	updateRun(status, "")
	updateService(status)
	logger.Info("snowflake_ingest_completed", "run_id", args.RunID, "assets", parsed.Assets, "warnings", len(parsed.Warnings))
	return nil
}

// logRun appends one backend-originated entry to the run's log stream (best-effort).
func (w *SnowflakeIngestWorker) logRun(runID, level, loggerName, message string, extra map[string]any) {
	if w.DBTX == nil || runID == "" {
		return
	}
	extraJSON, _ := json.Marshal(extra)
	if extraJSON == nil {
		extraJSON = []byte("{}")
	}
	q := sqlcdb.New(w.DBTX)
	_ = q.InsertIngestionRunLog(context.Background(), sqlcdb.InsertIngestionRunLogParams{
		RunID: runID, Ts: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
		Level: level, Logger: loggerName, Message: message, Extra: extraJSON,
	})
}