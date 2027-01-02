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
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/riverqueue/river"

	"lensadata/backend/internal/config"
	sqlcdb "lensadata/backend/internal/db"
)

// PowerbiIngestArgs triggers a Power BI metadata extraction run through the
// Python ingestion worker's /internal/ingest-powerbi endpoint.
type PowerbiIngestArgs struct {
	RunID             string         `json:"run_id"`
	ServiceID         string         `json:"service_id"`
	ServiceName       string         `json:"service_name"`
	TargetServiceName string         `json:"target_service_name,omitempty"`
	Config            map[string]any `json:"connection_config"`
	SecretsEnc        string         `json:"secrets_enc,omitempty"`
	Fresh             bool           `json:"fresh,omitempty"`
}

func (PowerbiIngestArgs) Kind() string { return "powerbi_ingest" }

const powerbiJobTimeout = 1 * time.Hour

const (
	powerbiAcceptTimeout = 30 * time.Second
	powerbiStatusTimeout = 30 * time.Second
	powerbiPollInterval  = 3 * time.Second
)

// PowerbiIngestWorker processes powerbi_ingest jobs asynchronously by calling
// /internal/ingest-powerbi (202) and polling /internal/ingest-status/{run_id}.
type PowerbiIngestWorker struct {
	river.WorkerDefaults[PowerbiIngestArgs]
	Cfg                *config.Config
	DBTX               sqlcdb.DBTX
	WorkerURL          string
	Token              string
	SecretsKey         []byte
	FallbackSecretsKey []byte
	HTTPClient         *http.Client
	Logger             *slog.Logger
}

func (w *PowerbiIngestWorker) Timeout(*river.Job[PowerbiIngestArgs]) time.Duration {
	if v := strings.TrimSpace(os.Getenv("POWERBI_JOB_TIMEOUT")); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			return d
		}
	}
	return powerbiJobTimeout
}

type powerbiWorkerResp struct {
	OK          bool           `json:"ok"`
	RunID       string         `json:"run_id"`
	Status      string         `json:"status"`
	Active      bool           `json:"active"`
	Progress    map[string]any `json:"progress"`
	Summary     map[string]any `json:"summary"`
	Assets      int            `json:"assets"`
	Edges       int            `json:"edges"`
	ColumnEdges int            `json:"column_edges"`
	Warnings    []string       `json:"warnings"`
	Error       string         `json:"error"`
}

func (w *PowerbiIngestWorker) Work(ctx context.Context, job *river.Job[PowerbiIngestArgs]) error {
	logger := w.Logger
	if logger == nil {
		logger = slog.Default()
	}
	args := job.Args
	updateRun := func(status, errMsg string) {
		updateRunState(w.DBTX, logger, "powerbi_run_state_update_failed", args.RunID, status, errMsg)
	}
	updateProgress := func(progress map[string]any, status string) {
		if w.DBTX == nil || progress == nil {
			return
		}
		raw, err := json.Marshal(progress)
		if err != nil {
			return
		}
		dbCtx, dbCancel := context.WithTimeout(context.Background(), dbUpdateTimeout)
		defer dbCancel()
		q := sqlcdb.New(w.DBTX)
		params := sqlcdb.UpdateIngestionRunProgressParams{
			Progress: raw,
			RunID:    args.RunID,
		}
		if status != "" {
			params.Status = pgtype.Text{String: status, Valid: true}
		}
		if _, uerr := q.UpdateIngestionRunProgress(dbCtx, params); uerr != nil {
			logger.Debug("powerbi_progress_update_failed", "run_id", args.RunID, "error", uerr)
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
		dbCtx, dbCancel := context.WithTimeout(context.Background(), dbUpdateTimeout)
		defer dbCancel()
		q := sqlcdb.New(w.DBTX)
		if _, uerr := q.UpdateServiceLastRunStatus(dbCtx, sqlcdb.UpdateServiceLastRunStatusParams{
			Status: pgtype.Text{String: status, Valid: true}, ID: pgtype.UUID{Bytes: sid, Valid: true},
		}); uerr != nil {
			logger.Warn("service_last_run_update_failed", "service_id", args.ServiceID, "error", uerr)
		}
		if _, serr := q.UpdateIngestionScheduleLastRunStatus(dbCtx, sqlcdb.UpdateIngestionScheduleLastRunStatusParams{
			Status: pgtype.Text{String: status, Valid: true}, RunID: args.RunID,
		}); serr != nil {
			logger.Warn("schedule_last_run_update_failed", "run_id", args.RunID, "error", serr)
		}
	}
	fail := func(msg string, cause error) error {
		logRun(w.DBTX, args.RunID, "error", "job_worker", "powerbi_job_failed", map[string]any{"error": msg})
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
	logRun(w.DBTX, args.RunID, "info", "job_worker", "powerbi_job_started", map[string]any{
		"service_id": args.ServiceID, "service_name": args.ServiceName, "job_id": job.ID,
	})

	cfg := args.Config
	if cfg == nil {
		cfg = map[string]any{}
	}
	workerCfg := make(map[string]any, len(cfg)+4)
	for k, v := range cfg {
		workerCfg[k] = v
	}
	if strings.TrimSpace(args.TargetServiceName) != "" {
		workerCfg["target_service_name"] = strings.ToLower(strings.TrimSpace(args.TargetServiceName))
	}
	creds, cerr := decryptJobSecrets(args.SecretsEnc, w.SecretsKey, w.FallbackSecretsKey)
	if cerr != nil {
		logger.Error("powerbi_secrets_decrypt_failed",
			"run_id", args.RunID,
			"service_id", args.ServiceID,
			"service_name", args.ServiceName,
			"error", cerr,
		)
		return fail("failed to decrypt stored Power BI credentials; check SECRETS_ENCRYPTION_KEY / SESSION_SECRET or re-save service credentials", cerr)
	}
	for k, v := range creds {
		workerCfg[k] = v
	}
	if useEnv, _ := workerCfg["use_env_credentials"].(bool); useEnv && w.Cfg != nil {
		tid, cid, csec, _ := w.Cfg.EffectivePowerBIEnvCredentials()
		if tid != "" && strings.TrimSpace(fmt.Sprint(workerCfg["tenant_id"])) == "" {
			workerCfg["tenant_id"] = tid
		}
		if cid != "" && strings.TrimSpace(fmt.Sprint(workerCfg["client_id"])) == "" {
			workerCfg["client_id"] = cid
		}
		if csec != "" && strings.TrimSpace(fmt.Sprint(workerCfg["client_secret"])) == "" {
			workerCfg["client_secret"] = csec
		}
		if tid != "" && workerCfg["tenant_id"] == nil {
			workerCfg["tenant_id"] = tid
		}
		if cid != "" && workerCfg["client_id"] == nil {
			workerCfg["client_id"] = cid
		}
		if csec != "" && workerCfg["client_secret"] == nil {
			workerCfg["client_secret"] = csec
		}
	}

	body, _ := json.Marshal(map[string]any{
		"run_id":            args.RunID,
		"service_id":        args.ServiceID,
		"service_name":      args.ServiceName,
		"connection_config": workerCfg,
		"fresh":             args.Fresh,
	})
	startURL := strings.TrimRight(w.WorkerURL, "/") + "/internal/ingest-powerbi"
	logger.Debug("calling_ingestion_worker", "run_id", args.RunID, "url", startURL)

	t0 := time.Now()
	client := httpClientOrDefault(w.HTTPClient, 0)
	acceptCtx, cancel := context.WithTimeout(ctx, powerbiAcceptTimeout)
	req, err := http.NewRequestWithContext(acceptCtx, http.MethodPost, startURL, bytes.NewReader(body))
	if err != nil {
		cancel()
		return fail("build ingestion-worker request", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+w.Token)

	resp, err := client.Do(req)
	if err != nil {
		cancel()
		return fail("start powerbi ingest on ingestion-worker", err)
	}
	startBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()
	cancel()
	if resp.StatusCode >= 300 {
		return fail(fmt.Sprintf("ingestion-worker returned %d: %s", resp.StatusCode, strings.TrimSpace(string(startBody))), nil)
	}

	statusURL := strings.TrimRight(w.WorkerURL, "/") + "/internal/ingest-status/" + args.RunID
	jobTimeout := w.Timeout(job)
	deadline := t0.Add(jobTimeout)
	lastProgressLog := time.Time{}
	for {
		select {
		case <-ctx.Done():
			return fail("powerbi ingest canceled", ctx.Err())
		case <-time.After(powerbiPollInterval):
		}
		if time.Now().After(deadline) {
			return fail(fmt.Sprintf("powerbi ingest did not finish within %s", jobTimeout), nil)
		}
		pollCtx, pcancel := context.WithTimeout(ctx, powerbiStatusTimeout)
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
			logger.Warn("powerbi_status_poll_failed", "run_id", args.RunID, "error", perr)
			continue
		}
		if presp.StatusCode == http.StatusNotFound {
			return fail("ingestion-worker lost the run (no status or checkpoint found)", nil)
		}
		if presp.StatusCode >= 300 {
			logger.Warn("powerbi_status_poll_bad_status", "run_id", args.RunID, "status", presp.StatusCode)
			continue
		}
		var snap powerbiWorkerResp
		if jerr := json.Unmarshal(pbody, &snap); jerr != nil {
			continue
		}
		if len(snap.Progress) > 0 {
			updateProgress(snap.Progress, "")
			if time.Since(lastProgressLog) > 30*time.Second {
				lastProgressLog = time.Now()
				phase, _ := snap.Progress["phase"].(string)
				logger.Info("powerbi_progress", "run_id", args.RunID, "phase", phase)
				logRun(w.DBTX, args.RunID, "info", "job_worker", "powerbi_progress", snap.Progress)
			}
		}
		if snap.Active {
			continue
		}
		switch snap.Status {
		case "completed":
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
			logRun(w.DBTX, args.RunID, "info", "job_worker", "powerbi_job_finished", map[string]any{
				"status": "completed", "assets": parsed.Assets, "edges": parsed.Edges,
				"warnings": len(parsed.Warnings), "duration_ms": time.Since(t0).Milliseconds(),
			})
			updateRun("completed", "")
			updateService("completed")
			logger.Info("powerbi_ingest_completed", "run_id", args.RunID, "assets", parsed.Assets, "warnings", len(parsed.Warnings))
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
				msg = fmt.Sprintf("powerbi ingest %s", snap.Status)
			}
			return fail(msg, nil)
		}
	}
}
