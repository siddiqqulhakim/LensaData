package jobs

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/riverqueue/river"

	sqlcdb "lensadata/backend/internal/db"
)

// DbtUploadIngestArgs triggers ingestion of an uploaded dbt artifact directory
// through the Python ingestion worker's internal endpoint.
type DbtUploadIngestArgs struct {
	RunID       string `json:"run_id"`
	Dir         string `json:"dir"`
	Platform    string `json:"platform,omitempty"`
	ServiceName string `json:"service_name,omitempty"`
	ServiceID   string `json:"service_id,omitempty"`
}

func (DbtUploadIngestArgs) Kind() string { return "dbt_upload_ingest" }

// DbtUploadIngestWorker processes dbt_upload_ingest jobs.
type DbtUploadIngestWorker struct {
	river.WorkerDefaults[DbtUploadIngestArgs]
	DBTX       sqlcdb.DBTX
	WorkerURL  string
	Token      string
	UploadsDir string
	HTTPClient *http.Client
	Logger     *slog.Logger
}

// Timeout overrides River's 1-minute default so large dbt artifacts can finish
// (HTTP client timeout in Work is 5m; keep the job timeout above it).
func (w *DbtUploadIngestWorker) Timeout(*river.Job[DbtUploadIngestArgs]) time.Duration {
	return 10 * time.Minute
}

// Work marks the ingestion run as running, calls the ingestion-worker internal
// endpoint, then records completed/failed and removes the upload directory.
func (w *DbtUploadIngestWorker) Work(ctx context.Context, job *river.Job[DbtUploadIngestArgs]) error {
	logger := w.Logger
	if logger == nil {
		logger = slog.Default()
	}
	args := job.Args
	dir := args.Dir
	if dir == "" && w.UploadsDir != "" {
		dir = filepath.Join(w.UploadsDir, args.RunID)
	}
	// Best-effort cleanup of the upload folder after processing.
	if dir != "" {
		defer func() {
			if rmErr := os.RemoveAll(dir); rmErr != nil {
				logger.Warn("dbt_upload_cleanup_failed", "run_id", args.RunID, "error", rmErr)
			}
		}()
	}

	updateState := func(status, errMsg string) {
		updateRunState(w.DBTX, logger, "ingestion_run_state_update_failed", args.RunID, status, errMsg)
	}

	updateState("running", "")
	logRun(w.DBTX, args.RunID, "info", "job_worker", "dbt_upload_job_started", map[string]any{
		"dir": dir, "platform": args.Platform, "service_id": args.ServiceID, "job_id": job.ID,
	})
	body, _ := json.Marshal(map[string]any{
		"run_id":       args.RunID,
		"dir":          dir,
		"platform":     strings.TrimSpace(args.Platform),
		"service_name": strings.TrimSpace(args.ServiceName),
		"service_id":   strings.TrimSpace(args.ServiceID),
	})
	url := strings.TrimRight(w.WorkerURL, "/") + "/internal/ingest-dbt"
	logger.Debug("calling_ingestion_worker", "run_id", args.RunID, "url", url)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		logRun(w.DBTX, args.RunID, "error", "job_worker", "dbt_upload_job_failed", map[string]any{"error": err.Error()})
		updateState("failed", err.Error())
		return river.JobCancel(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+w.Token)
	client := httpClientOrDefault(w.HTTPClient, 5*time.Minute)
	t0 := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		logRun(w.DBTX, args.RunID, "error", "job_worker", "dbt_upload_job_failed", map[string]any{
			"error": err.Error(), "duration_ms": time.Since(t0).Milliseconds(),
		})
		updateState("failed", err.Error())
		// The upload directory is removed by the deferred cleanup, so a retry could never succeed.
		return river.JobCancel(fmt.Errorf("call ingestion-worker: %w", err))
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 300 {
		msg := fmt.Sprintf("ingestion-worker returned %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
		logRun(w.DBTX, args.RunID, "error", "job_worker", "dbt_upload_job_failed", map[string]any{
			"error": msg, "duration_ms": time.Since(t0).Milliseconds(),
		})
		updateState("failed", msg)
		// Do not retry: the deferred cleanup already removed the uploaded artifacts.
		return river.JobCancel(fmt.Errorf("%s", msg))
	}
	logRun(w.DBTX, args.RunID, "info", "job_worker", "dbt_upload_job_finished", map[string]any{
		"duration_ms": time.Since(t0).Milliseconds(), "status": resp.StatusCode,
	})
	updateState("completed", "")
	logger.Info("dbt_upload_ingest_completed", "run_id", args.RunID)
	return nil
}
