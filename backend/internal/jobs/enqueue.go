package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"lensadata/backend/internal/config"
	sqlcdb "lensadata/backend/internal/db"
	"lensadata/backend/internal/secrets"
)

// EnqueueResult mirrors the API response for POST /api/v1/jobs/ping.
type EnqueueResult struct {
	JobID      int64     `json:"job_id"`
	Status     string    `json:"status"`
	EnqueuedAt time.Time `json:"enqueued_at"`
}

// Enqueuer inserts River jobs transactionally alongside an audit log entry.
type Enqueuer struct {
	client *river.Client[pgx.Tx]
	pool   *pgxpool.Pool
}

// NewEnqueuer creates an insert-only River client (no workers/queues).
func NewEnqueuer(pool *pgxpool.Pool) (*Enqueuer, error) {
	if pool == nil {
		return nil, errors.New("pool is required")
	}
	client, err := river.NewClient(riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		return nil, fmt.Errorf("create river client: %w", err)
	}
	return &Enqueuer{client: client, pool: pool}, nil
}

// EnqueuePing inserts a ping job and an audit log row in one transaction.
func (e *Enqueuer) EnqueuePing(ctx context.Context, actorUserID uuid.UUID) (EnqueueResult, error) {
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		return EnqueueResult{}, fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	res, err := e.client.InsertTx(ctx, tx, PingArgs{Message: "pong"}, nil)
	if err != nil {
		return EnqueueResult{}, fmt.Errorf("insert ping job: %w", err)
	}

	meta, _ := json.Marshal(map[string]any{"job_id": res.Job.ID, "kind": "ping"})
	q := sqlcdb.New(tx)
	if _, err := q.InsertAuditLog(ctx, sqlcdb.InsertAuditLogParams{
		ActorUserID:  pgtype.UUID{Bytes: actorUserID, Valid: true},
		Action:       "job.ping.enqueued",
		ResourceType: "river_job",
		ResourceID:   pgtype.Text{String: fmt.Sprintf("%d", res.Job.ID), Valid: true},
		Metadata:     meta,
	}); err != nil {
		return EnqueueResult{}, fmt.Errorf("insert audit log: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return EnqueueResult{}, fmt.Errorf("commit tx: %w", err)
	}

	return EnqueueResult{
		JobID:      res.Job.ID,
		Status:     string(res.Job.State),
		EnqueuedAt: res.Job.CreatedAt,
	}, nil
}

// EnqueueSnowflakeIngestTx inserts a snowflake_ingest job inside the caller's transaction.
func (e *Enqueuer) EnqueueSnowflakeIngestTx(ctx context.Context, tx pgx.Tx, args SnowflakeIngestArgs) (int64, error) {
	res, err := e.client.InsertTx(ctx, tx, args, nil)
	if err != nil {
		return 0, fmt.Errorf("insert snowflake ingest job: %w", err)
	}
	return res.Job.ID, nil
}

// EnqueuePowerbiIngestTx inserts a powerbi_ingest job inside the caller's transaction.
func (e *Enqueuer) EnqueuePowerbiIngestTx(ctx context.Context, tx pgx.Tx, args PowerbiIngestArgs) (int64, error) {
	res, err := e.client.InsertTx(ctx, tx, args, nil)
	if err != nil {
		return 0, fmt.Errorf("insert powerbi ingest job: %w", err)
	}
	return res.Job.ID, nil
}

// EnqueueDbtUploadTx inserts a dbt_upload_ingest job inside the caller's transaction.
func (e *Enqueuer) EnqueueDbtUploadTx(ctx context.Context, tx pgx.Tx, args DbtUploadIngestArgs) (int64, error) {
	res, err := e.client.InsertTx(ctx, tx, args, nil)
	if err != nil {
		return 0, fmt.Errorf("insert dbt upload job: %w", err)
	}
	return res.Job.ID, nil
}

// EnqueuePiiGapAlertTx inserts a non-blocking pii_gap_alert webhook job inside tx.
func (e *Enqueuer) EnqueuePiiGapAlertTx(ctx context.Context, tx pgx.Tx, args PiiGapAlertArgs) (int64, error) {
	res, err := e.client.InsertTx(ctx, tx, args, nil)
	if err != nil {
		return 0, fmt.Errorf("insert pii gap alert job: %w", err)
	}
	return res.Job.ID, nil
}

// EnqueueEmbedSyncTx inserts an asynchronous embed_sync job inside tx.
func (e *Enqueuer) EnqueueEmbedSyncTx(ctx context.Context, tx pgx.Tx, args EmbedSyncArgs) (int64, error) {
	res, err := e.client.InsertTx(ctx, tx, args, nil)
	if err != nil {
		return 0, fmt.Errorf("insert embed sync job: %w", err)
	}
	return res.Job.ID, nil
}

// EnqueueEmbedSync inserts an asynchronous embed_sync job using the pool directly.
func (e *Enqueuer) EnqueueEmbedSync(ctx context.Context, args EmbedSyncArgs) (int64, error) {
	res, err := e.client.Insert(ctx, args, nil)
	if err != nil {
		return 0, fmt.Errorf("insert embed sync job: %w", err)
	}
	return res.Job.ID, nil
}

// StartWorker creates and starts the River worker client that processes the
// registered jobs (including `ping`).
func StartWorker(ctx context.Context, cfg *config.Config, pool *pgxpool.Pool, logger *slog.Logger, errCh chan<- error) (*river.Client[pgx.Tx], error) {
	primarySecretsKey := secrets.DeriveKey(cfg.EffectiveSecretsKey())
	var fallbackSecretsKey []byte
	if cfg.SecretsEncryptionKey != "" && cfg.SessionSecret != "" && cfg.SecretsEncryptionKey != cfg.SessionSecret {
		fallbackSecretsKey = secrets.DeriveKey(cfg.SessionSecret)
	}

	workers := river.NewWorkers()
	river.AddWorker(workers, &PingWorker{Logger: logger})
	river.AddWorker(workers, &DbtUploadIngestWorker{
		DBTX: pool, WorkerURL: cfg.IngestionWorkerURL, Token: cfg.IngestionServiceToken,
		UploadsDir: cfg.UploadsDir, HTTPClient: &http.Client{Timeout: 5 * time.Minute}, Logger: logger,
	})
	river.AddWorker(workers, &SnowflakeIngestWorker{
		DBTX: pool, WorkerURL: cfg.IngestionWorkerURL, Token: cfg.IngestionServiceToken,
		SecretsKey: primarySecretsKey, FallbackSecretsKey: fallbackSecretsKey,
		HTTPClient: &http.Client{}, Logger: logger,
	})
	river.AddWorker(workers, &PowerbiIngestWorker{
		Cfg: cfg, DBTX: pool, WorkerURL: cfg.IngestionWorkerURL, Token: cfg.IngestionServiceToken,
		SecretsKey: primarySecretsKey, FallbackSecretsKey: fallbackSecretsKey,
		HTTPClient: &http.Client{}, Logger: logger,
	})
	webhookURL := ""
	if cfg != nil {
		webhookURL = cfg.AlertWebhookURL
	}
	river.AddWorker(workers, &PiiGapAlertWorker{
		WebhookURL: webhookURL,
		HTTPClient: &http.Client{Timeout: 10 * time.Second},
		Logger:     logger,
	})
	river.AddWorker(workers, &EmbedSyncWorker{
		Pool:       pool,
		WorkerURL:  cfg.IngestionWorkerURL,
		Token:      cfg.IngestionServiceToken,
		Enabled:    cfg == nil || cfg.VectorSearchEnabled,
		HTTPClient: &http.Client{Timeout: defaultEmbedHTTPTimeout},
		Logger:     logger,
	})

	client, err := river.NewClient(riverpgxv5.New(pool), &river.Config{
		Logger:  logger,
		Queues:  map[string]river.QueueConfig{river.QueueDefault: {MaxWorkers: 10}},
		Workers: workers,
	})
	if err != nil {
		return nil, fmt.Errorf("create river worker client: %w", err)
	}
	if err := client.Start(ctx); err != nil {
		return nil, fmt.Errorf("start river worker: %w", err)
	}
	if cfg == nil || cfg.SchedulerEnabled {
		pollInterval := defaultSchedulerPollInterval
		if cfg != nil && cfg.SchedulerPollInterval > 0 {
			pollInterval = cfg.SchedulerPollInterval
		}
		sched := &Scheduler{
			Pool:         pool,
			Client:       client,
			Logger:       logger,
			PollInterval: pollInterval,
		}
		go sched.Run(ctx)
	}
	if errCh != nil {
		go func() {
			<-client.Stopped()
			errCh <- errors.New("river worker stopped")
		}()
	}
	return client, nil
}
