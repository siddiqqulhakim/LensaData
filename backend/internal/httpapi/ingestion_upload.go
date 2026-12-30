package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"lensadata/backend/internal/auth"
	"lensadata/backend/internal/authz"
	sqlcdb "lensadata/backend/internal/db"
	"lensadata/backend/internal/jobs"
)

const (
	maxUploadTotalBytes = 100 << 20 // 100 MiB
	maxUploadFileBytes  = 64 << 20  // per-file cap
)

var serviceNameRe = regexp.MustCompile(`^[a-z0-9_$-]+$`)

var allowedPlatforms = map[string]bool{
	"": true, "snowflake": true, "postgres": true, "bigquery": true, "duckdb": true, "spark": true,
}

type dbtUploadResponse struct {
	RunID  string `json:"run_id"`
	JobID  int64  `json:"job_id"`
	Status string `json:"status"`
}

func validateJSONObject(name string, data []byte, requireNodes bool) error {
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("%s is not a valid JSON object", name)
	}
	if doc == nil {
		return fmt.Errorf("%s must be a JSON object", name)
	}
	if requireNodes {
		if _, ok := doc["nodes"]; !ok {
			if _, ok2 := doc["sources"]; !ok2 {
				return fmt.Errorf("%s must contain a 'nodes' or 'sources' key", name)
			}
		}
	}
	return nil
}

// handleDbtUpload accepts multipart dbt artifacts, stores them under
// /data/uploads/<run_id>/ and enqueues a dbt_upload_ingest River job.
func (s *Server) handleDbtUpload(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, "unauthenticated", "A valid session is required")
		return
	}
	if !authz.Can(user.Subject, "ingestion:run", nil) && !authz.Can(user.Subject, "admin:manage", nil) {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Missing required permission: ingestion:run")
		return
	}
	if s.cfg.UploadsDir == "" {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Upload storage is not configured")
		return
	}
	// Cap the request body before parsing.
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadTotalBytes+1<<20)
	if err := r.ParseMultipartForm(16 << 20); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			WriteError(w, r, http.StatusRequestEntityTooLarge, "payload_too_large", "Upload exceeds 100 MiB limit")
			return
		}
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid multipart form upload")
		return
	}
	defer func() { _ = r.MultipartForm.RemoveAll() }()

	platform := strings.ToLower(strings.TrimSpace(r.FormValue("platform")))
	if !allowedPlatforms[platform] {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Unsupported platform: "+platform)
		return
	}
	serviceName := strings.ToLower(strings.TrimSpace(r.FormValue("service_name")))
	if serviceName != "" && !serviceNameRe.MatchString(serviceName) {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "service_name must match ^[a-z0-9_$-]+$", ErrorDetail{Path: "/service_name", Message: "invalid service name"})
		return
	}
	serviceIDRaw := strings.TrimSpace(r.FormValue("service_id"))
	uploadServiceID, resolvedServiceName, serr := s.resolveUploadService(r.Context(), serviceIDRaw, serviceName, platform)
	if serr != nil {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", serr.Error(), ErrorDetail{Path: "/service_id", Message: serr.Error()})
		return
	}
	if resolvedServiceName != "" {
		serviceName = resolvedServiceName
	}

	readFile := func(field string) ([]byte, error) {
		file, _, err := r.FormFile(field)
		if err != nil {
			return nil, err
		}
		defer file.Close()
		data, err := io.ReadAll(io.LimitReader(file, maxUploadFileBytes+1))
		if err != nil {
			return nil, err
		}
		if len(data) > maxUploadFileBytes {
			return nil, fmt.Errorf("payload_too_large")
		}
		return data, nil
	}

	manifest, err := readFile("manifest")
	if err != nil {
		if errors.Is(err, http.ErrMissingFile) {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "manifest file is required", ErrorDetail{Path: "/manifest", Message: "required .json file"})
			return
		}
		if err.Error() == "payload_too_large" {
			WriteError(w, r, http.StatusRequestEntityTooLarge, "payload_too_large", "manifest exceeds 64 MiB limit")
			return
		}
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Failed to read manifest upload")
		return
	}
	if err := validateJSONObject("manifest", manifest, true); err != nil {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", err.Error())
		return
	}
	catalogData, catalogErr := readFile("catalog")
	if catalogErr != nil && !errors.Is(catalogErr, http.ErrMissingFile) {
		if catalogErr.Error() == "payload_too_large" {
			WriteError(w, r, http.StatusRequestEntityTooLarge, "payload_too_large", "catalog exceeds 64 MiB limit")
			return
		}
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Failed to read catalog upload")
		return
	}
	if catalogErr == nil {
		if err := validateJSONObject("catalog", catalogData, false); err != nil {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", err.Error())
			return
		}
	}
	runResultsData, rrErr := readFile("run_results")
	if rrErr != nil && !errors.Is(rrErr, http.ErrMissingFile) {
		if rrErr.Error() == "payload_too_large" {
			WriteError(w, r, http.StatusRequestEntityTooLarge, "payload_too_large", "run_results exceeds 64 MiB limit")
			return
		}
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Failed to read run_results upload")
		return
	}
	if rrErr == nil {
		if err := validateJSONObject("run_results", runResultsData, false); err != nil {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", err.Error())
			return
		}
	}

	total := len(manifest) + len(catalogData) + len(runResultsData)
	if total > maxUploadTotalBytes {
		WriteError(w, r, http.StatusRequestEntityTooLarge, "payload_too_large", "Upload exceeds 100 MiB limit")
		return
	}

	runID := uuid.NewString()
	dir := filepath.Join(s.cfg.UploadsDir, runID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to create upload directory")
		return
	}
	writeFile := func(name string, data []byte) error {
		return os.WriteFile(filepath.Join(dir, name), data, 0o644)
	}
	if err := writeFile("manifest.json", manifest); err != nil {
		_ = os.RemoveAll(dir)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to store manifest")
		return
	}
	if catalogErr == nil {
		if err := writeFile("catalog.json", catalogData); err != nil {
			_ = os.RemoveAll(dir)
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to store catalog")
			return
		}
	}
	if rrErr == nil {
		if err := writeFile("run_results.json", runResultsData); err != nil {
			_ = os.RemoveAll(dir)
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to store run_results")
			return
		}
	}

	ctx := r.Context()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		_ = os.RemoveAll(dir)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to start transaction")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := sqlcdb.New(tx)

	summary, _ := json.Marshal(map[string]any{
		"files":    map[string]bool{"manifest": true, "catalog": catalogErr == nil, "run_results": rrErr == nil},
		"platform": platform, "service_name": serviceName, "service_id": serviceIDRaw,
	})
	if _, err := q.CreateUploadIngestionRun(ctx, sqlcdb.CreateUploadIngestionRunParams{
		SourceType: "dbt", RunID: runID, Producer: "lensadata-ui", Status: "queued",
		UploadedBy: pgUUID(user.ID), Summary: summary,
	}); err != nil {
		_ = os.RemoveAll(dir)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to record ingestion run")
		return
	}
	if s.dbtUploadEnqueue == nil {
		_ = os.RemoveAll(dir)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Job enqueue is not configured")
		return
	}
	if uploadServiceID.Valid {
		_, _ = q.SetIngestionRunServiceID(ctx, sqlcdb.SetIngestionRunServiceIDParams{ServiceID: uploadServiceID, RunID: runID})
	}
	jobID, err := s.dbtUploadEnqueue(ctx, tx, jobs.DbtUploadIngestArgs{RunID: runID, Dir: dir, Platform: platform, ServiceName: serviceName, ServiceID: serviceIDRaw})
	if err != nil {
		_ = os.RemoveAll(dir)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to enqueue ingestion job")
		return
	}
	_, _ = q.InsertAuditLog(ctx, insertAuditParams(&user.ID, "ingestion.dbt.uploaded", "ingestion_run", runID, map[string]any{
		"job_id": jobID, "platform": platform, "service_name": serviceName, "service_id": serviceIDRaw, "files_bytes": total,
	}))
	if err := tx.Commit(ctx); err != nil {
		_ = os.RemoveAll(dir)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit")
		return
	}
	WriteJSON(w, http.StatusAccepted, dbtUploadResponse{RunID: runID, JobID: jobID, Status: "queued"})
}

func (s *Server) handleIngestionRuns(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, "unauthenticated", "A valid session is required")
		return
	}
	if !authz.Can(user.Subject, "ingestion:run", nil) && !authz.Can(user.Subject, "admin:manage", nil) {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Missing required permission: ingestion:run")
		return
	}
	q := r.URL.Query()
	lim := 25
	if v := q.Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 {
			lim = min(n, 100)
		}
	}
	off := 0
	if v := q.Get("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			off = n
		}
	}
	var serviceID pgtype.UUID
	if v := strings.TrimSpace(q.Get("service_id")); v != "" {
		if sid, err := uuid.Parse(v); err == nil {
			serviceID = pgUUID(sid)
		}
	}
	params := sqlcdb.ListIngestionRunsByServiceParams{
		ServiceID:  serviceID,
		Platform:   textOrNull(strings.ToLower(strings.TrimSpace(q.Get("platform")))),
		SourceType: textOrNull(q.Get("source_type")),
		Status:     textOrNull(q.Get("status")),
		Lim:        int32(lim), Off: int32(off),
	}
	rows, err := s.pool.Queries.ListIngestionRunsByService(r.Context(), params)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to list ingestion runs")
		return
	}
	total, _ := s.pool.Queries.CountIngestionRunsByService(r.Context(), sqlcdb.CountIngestionRunsByServiceParams{
		ServiceID: params.ServiceID, Platform: params.Platform, SourceType: params.SourceType, Status: params.Status,
	})
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, map[string]any{
			"id": uuidString(row.ID), "source_type": row.SourceType, "run_id": row.RunID,
			"producer": row.Producer, "status": row.Status,
			"service_id": uuidPtrFromPg(row.ServiceID), "service_name": nullableText(row.ServiceName),
			"service_platform": nullableText(row.ServicePlatform),
			"uploaded_by":      uuidPtrFromPg(row.UploadedBy), "uploaded_by_name": nullableText(row.UploadedByName),
			"assets_upserted": row.AssetsUpserted, "assets_enriched": row.AssetsEnriched,
			"assets_stale": row.AssetsStale, "edges_upserted": row.EdgesUpserted,
			"column_edges_upserted": row.ColumnEdgesUpserted,
			"warnings":              rawOrEmptyArray(row.Warnings),
			"summary":               rawOrEmptyObject(row.Summary), "progress": rawOrEmptyObject(row.Progress),
			"started_at":  row.StartedAt.Time.UTC().Format(time.RFC3339),
			"finished_at": nullableTime(row.FinishedAt), "error_message": nullableText(row.ErrorMessage),
		})
	}
	WriteJSON(w, http.StatusOK, map[string]any{"runs": out, "total": total, "limit": lim, "offset": off})
}

func rawOrEmptyArray(b []byte) json.RawMessage {
	if len(b) == 0 {
		return json.RawMessage("[]")
	}
	return json.RawMessage(b)
}
