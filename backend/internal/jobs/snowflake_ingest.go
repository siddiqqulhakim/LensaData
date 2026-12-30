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
	"os"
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
	// Fresh indicates the run already existed and was re-queued by /retry;
	// status/progress were reset by the API and the worker continues from the
	// checkpoint on the shared volume.
	Fresh bool `json:"fresh,omitempty"`
}

func (SnowflakeIngestArgs) Kind() string { return "snowflake_ingest" }

// snowflakeJobTimeout is the River job timeout for snowflake_ingest. The HTTP
// call to ingestion-worker is async (202 + polling), so this only bounds the
// total wall-clock time of the job; override with SNOWFLAKE_JOB_TIMEOUT (Go
// duration string, e.g. "2h").
const snowflakeJobTimeout = 2 * time.Hour

const (
	snowflakeAcceptTimeout = 30 * time.Second
	snowflakeStatusTimeout = 30 * time.Second
	snowflakePollInterval  = 5 * time.Second
)

// SnowflakeIngestWorker processes snowflake_ingest jobs. It starts the run
// asynchronously on ingestion-worker (202) and polls /internal/ingest-status
// until the worker finishes, keeping the River job bounded by Timeout().
type SnowflakeIngestWorker struct {
	river.WorkerDefaults[SnowflakeIngestArgs]
	DBTX       sqlcdb.DBTX
	WorkerURL  string
	Token      string
	SecretsKey []byte
	Logger     *slog.Logger
	UploadsDir string
}

// Timeout overrides River's 1-minute default. The job only polls; the actual
// extraction runs in ingestion-worker (async + checkpointed). SNOWFLAKE_JOB_TIMEOUT
// can override the default.
func (w *SnowflakeIngestWorker) Timeout(*river.Job[SnowflakeIngestArgs]) time.Duration {
	if v := strings.TrimSpace(os.Getenv("SNOWFLAKE_JOB_TIMEOUT")); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			return d
		}
	}
	return snowflakeJobTimeout
}

type snowflakeWorkerResp struct {
	OK             bool           `json:"ok"`
	RunID          string         `json:"run_id"`
	Status         string         `json:"status"`
	Active         bool           `json:"active"`
	Progress       map[string]any `json:"progress"`
	Summary        map[string]any `json:"summary"`
	Assets         int            `json:"assets"`
	AssetsEnriched int            `json:"assets_enriched"`
	AssetsStale    int            `json:"assets_stale"`
	Edges          int            `json:"edges"`
	ColumnEdges    int            `json:"column_edges"`
	Warnings       []string       `json:"warnings"`
	Error          string         `json:"error"`
	UpdatedAt      float64        `json:"updated_at"`
	FromCheckpoint bool           `json:"from_checkpoint"`
}

// Work starts a Snowflake extraction on the ingestion-worker (async) and polls
// its status endpoint until completion, updating the ingestion run along the way.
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
	updateProgress := func(progress map[string]any, status string) {
		if w.DBTX == nil || progress == nil {
			return
		}
		raw, err := json.Marshal(progress)
		if err != nil {
			return
		}
		q := sqlcdb.New(w.DBTX)
		params := sqlcdb.UpdateIngestionRunProgressParams{
			Progress: raw,
			RunID:    args.RunID,
		}
		if status != "" {
			params.Status = pgtype.Text{String: status, Valid: true}
		}
		if _, uerr := q.UpdateIngestionRunProgress(context.Background(), params); uerr != nil {
			logger.Debug("snowflake_progress_update_failed", "run_id", args.RunID, "error", uerr)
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
	fail := func(msg string, cause error) error {
		w.logRun(args.RunID, "error", "job_worker", "snowflake_job_failed", map[string]any{"error": msg})
		updateRun("failed", msg)
		updateService("failed")
		if cause != nil {
			return river.JobCancel(fmt.Errorf("%s: %w", msg, cause))
		}
		return river.JobCancel(fmt.Errorf("%s", msg))
	}

	if !args.Fresh {
		updateRun("running", "")
	}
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
		"fresh":             args.Fresh,
	})
	startURL := strings.TrimRight(w.WorkerURL, "/") + "/internal/ingest-snowflake"
	logger.Debug("calling_ingestion_worker", "run_id", args.RunID, "url", startURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, startURL, bytes.NewReader(body))
	if err != nil {
		return fail("build ingestion-worker request", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+w.Token)

	t0 := time.Now()
	client := &http.Client{}
	acceptCtx, cancel := context.WithTimeout(ctx, snowflakeAcceptTimeout)
	resp, err := client.Do(req.WithContext(acceptCtx))
	cancel()
	if err != nil {
		return fail("start snowflake ingest on ingestion-worker", err)
	}
	startBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fail(fmt.Sprintf("ingestion-worker returned %d: %s", resp.StatusCode, strings.TrimSpace(string(startBody))), nil)
	}
	var accepted snowflakeWorkerResp
	_ = json.Unmarshal(startBody, &accepted)
	logger.Debug("ingestion_worker_accepted", "run_id", args.RunID, "status", resp.StatusCode)

	// Poll /internal/ingest-status/{run_id} until the async task finishes.
	statusURL := strings.TrimRight(w.WorkerURL, "/") + "/internal/ingest-status/" + args.RunID
	jobTimeout := w.Timeout(job)
	deadline := t0.Add(jobTimeout)
	lastProgressLog := time.Time{}
	for {
		select {
		case <-ctx.Done():
			return fail("snowflake ingest canceled", ctx.Err())
		case <-time.After(snowflakePollInterval):
		}
		if time.Now().After(deadline) {
			return fail(fmt.Sprintf("snowflake ingest did not finish within %s", jobTimeout), nil)
		}
		pollCtx, pcancel := context.WithTimeout(ctx, snowflakeStatusTimeout)
		preq, perr := http.NewRequestWithContext(pollCtx, http.MethodGet, statusURL, nil)
		if perr != nil {
			pcancel()
			return fail("build ingestion-worker status request", perr)
		}
		preq.Header.Set("Authorization", "Bearer "+w.Token)
		presp, perr := client.Do(preq)
		var pbody []byte
		if perr == nil {
			pbody, _ = io.ReadAll(io.LimitReader(presp.Body, 1<<20))
			_ = presp.Body.Close()
		}
		pcancel()
		if perr != nil {
			// Transient: the worker may be restarting. Keep polling until deadline.
			logger.Warn("snowflake_status_poll_failed", "run_id", args.RunID, "error", perr)
			continue
		}
		if presp.StatusCode == http.StatusNotFound {
			// Unknown run in this worker (e.g. restart before any checkpoint write).
			return fail("ingestion-worker lost the run (no status or checkpoint found)", nil)
		}
		if presp.StatusCode >= 300 {
			logger.Warn("snowflake_status_poll_bad_status", "run_id", args.RunID, "status", presp.StatusCode)
			continue
		}
		var snap snowflakeWorkerResp
		if jerr := json.Unmarshal(pbody, &snap); jerr != nil {
			continue
		}
		if len(snap.Progress) > 0 {
			updateProgress(snap.Progress, "")
			if time.Since(lastProgressLog) > 30*time.Second {
				lastProgressLog = time.Now()
				phase, _ := snap.Progress["phase"].(string)
				counters := map[string]any{"run_id": args.RunID, "phase": phase}
				for _, k := range []string{"tables_total", "columns_total", "tags_total", "dependencies_total", "assets_total", "edges_total", "events_total", "events_sent", "lineaged_queries_total"} {
					if v, ok := snap.Progress[k]; ok {
						counters[k] = v
					}
				}
				logger.Info("snowflake_progress", "run_id", args.RunID, "phase", phase)
				w.logRun(args.RunID, "info", "job_worker", "snowflake_progress", counters)
			}
		}
		if snap.Active {
			continue
		}
		switch snap.Status {
		case "completed":
			status := "completed"
			parsed := snap
			if parsed.Assets == 0 {
				if v, ok := parsed.Summary["assets"].(float64); ok {
					parsed.Assets = int(v)
				}
			}
			if parsed.Edges == 0 {
				if v, ok := parsed.Summary["edges"].(float64); ok {
					parsed.Edges = int(v)
				}
			}
			if parsed.ColumnEdges == 0 {
				if v, ok := parsed.Summary["column_edges"].(float64); ok {
					parsed.ColumnEdges = int(v)
				}
			}
			w.logRun(args.RunID, "info", "job_worker", "snowflake_job_finished", map[string]any{
				"status": status, "assets": parsed.Assets, "edges": parsed.Edges,
				"column_edges": parsed.ColumnEdges, "warnings": len(parsed.Warnings),
				"duration_ms": time.Since(t0).Milliseconds(),
			})
			updateRun(status, "")
			updateService(status)
			logger.Info("snowflake_ingest_completed", "run_id", args.RunID, "assets", parsed.Assets, "warnings", len(parsed.Warnings))
			return nil
		case "interrupted":
			msg := "ingestion-worker restarted or lost run state; resume the run from its last checkpoint"
			if strings.TrimSpace(snap.Error) != "" {
				msg = snap.Error
			}
			return fail(msg, nil)
		default:
			msg := snap.Error
			if msg == "" {
				msg = fmt.Sprintf("snowflake ingest %s", snap.Status)
			}
			return fail(msg, nil)
		}
	}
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
