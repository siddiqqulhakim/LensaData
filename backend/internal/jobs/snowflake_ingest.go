package jobs

import (
	"bytes"
	"context"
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
)

// SnowflakeIngestArgs triggers a Snowflake metadata extraction run through the
// Python ingestion worker's /internal/ingest-snowflake endpoint.
type SnowflakeIngestArgs struct {
	RunID       string         `json:"run_id"`
	ServiceID   string         `json:"service_id"`
	ServiceName string         `json:"service_name"`
	Config      map[string]any `json:"connection_config"`
}

func (SnowflakeIngestArgs) Kind() string { return "snowflake_ingest" }

// SnowflakeIngestWorker processes snowflake_ingest jobs.
type SnowflakeIngestWorker struct {
	river.WorkerDefaults[SnowflakeIngestArgs]
	DBTX      sqlcdb.DBTX
	WorkerURL string
	Token     string
	Logger    *slog.Logger
}

type snowflakeWorkerResp struct {
	OK             bool     `json:"ok"`
	Assets         int      `json:"assets"`
	AssetsEnriched int      `json:"assets_enriched"`
	AssetsStale    int      `json:"assets_stale"`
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

	cfg := args.Config
	if cfg == nil {
		cfg = map[string]any{}
	}
	body, _ := json.Marshal(map[string]any{
		"run_id":            args.RunID,
		"service_id":        args.ServiceID,
		"service_name":      args.ServiceName,
		"connection_config": cfg,
	})
	url := strings.TrimRight(w.WorkerURL, "/") + "/internal/ingest-snowflake"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		updateRun("failed", err.Error())
		updateService("failed")
		return river.JobCancel(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+w.Token)
	client := &http.Client{Timeout: 45 * time.Minute}
	resp, err := client.Do(req)
	if err != nil {
		updateRun("failed", err.Error())
		updateService("failed")
		return river.JobCancel(fmt.Errorf("call ingestion-worker: %w", err))
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		var parsed snowflakeWorkerResp
		_ = json.Unmarshal(respBody, &parsed)
		msg := parsed.Error
		if msg == "" {
			msg = strings.TrimSpace(string(respBody))
		}
		msg = fmt.Sprintf("ingestion-worker returned %d: %s", resp.StatusCode, msg)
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
	updateRun(status, "")
	updateService(status)
	logger.Info("snowflake_ingest_completed", "run_id", args.RunID, "assets", parsed.Assets, "warnings", len(parsed.Warnings))
	return nil
}