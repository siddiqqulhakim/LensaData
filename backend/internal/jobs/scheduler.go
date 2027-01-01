package jobs

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	sqlcdb "lensadata/backend/internal/db"
	"lensadata/backend/internal/schedule"
)

const (
	defaultSchedulerPollInterval = 15 * time.Second
	defaultSchedulerBatchSize    = 10
)

// Scheduler polls PostgreSQL for due ingestion_schedules rows using
// FOR UPDATE SKIP LOCKED and atomically enqueues River snowflake_ingest jobs.
type Scheduler struct {
	Pool         *pgxpool.Pool
	Client       *river.Client[pgx.Tx]
	Logger       *slog.Logger
	PollInterval time.Duration
	BatchSize    int32
	Now          func() time.Time
}

// Run starts the polling loop and exits when ctx is canceled.
func (s *Scheduler) Run(ctx context.Context) {
	interval := s.PollInterval
	if interval <= 0 {
		interval = defaultSchedulerPollInterval
	}
	logger := s.Logger
	if logger == nil {
		logger = slog.Default()
	}
	logger.Info("ingestion_scheduler_started", "poll_interval", interval.String())

	// Run one immediate check on startup, then tick periodically.
	if _, err := s.Tick(ctx); err != nil && ctx.Err() == nil {
		logger.Error("ingestion_scheduler_tick_failed", "error", err)
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			logger.Info("ingestion_scheduler_stopped")
			return
		case <-ticker.C:
			if _, err := s.Tick(ctx); err != nil && ctx.Err() == nil {
				logger.Error("ingestion_scheduler_tick_failed", "error", err)
			}
		}
	}
}

// Tick claims up to BatchSize due schedules and dispatches or skips them inside
// a single transaction. Returns the number of schedules processed.
func (s *Scheduler) Tick(ctx context.Context) (int, error) {
	if s.Pool == nil || s.Client == nil {
		return 0, nil
	}
	nowFn := s.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn().UTC()
	batchSize := s.BatchSize
	if batchSize <= 0 {
		batchSize = defaultSchedulerBatchSize
	}
	logger := s.Logger
	if logger == nil {
		logger = slog.Default()
	}

	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin scheduler tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	q := sqlcdb.New(tx)
	due, err := q.ClaimDueIngestionSchedules(ctx, sqlcdb.ClaimDueIngestionSchedulesParams{
		NowTs: pgtype.Timestamptz{Time: now, Valid: true},
		Lim:   batchSize,
	})
	if err != nil {
		return 0, fmt.Errorf("claim due schedules: %w", err)
	}
	if len(due) == 0 {
		return 0, nil
	}

	for _, row := range due {
		schedID := uuid.UUID(row.ID.Bytes).String()
		svcID := uuid.UUID(row.ServiceID.Bytes).String()

		nextRun, calcErr := computeNextScheduleTime(row.CronExpr, row.Timezone, now)
		if calcErr != nil {
			reason := fmt.Sprintf("Invalid schedule expression/timezone: %v", calcErr)
			_, _ = q.MarkIngestionScheduleSkipped(ctx, sqlcdb.MarkIngestionScheduleSkippedParams{
				NextRunAt:  pgtype.Timestamptz{},
				SkipReason: pgtype.Text{String: reason, Valid: true},
				ID:         row.ID,
			})
			logger.Warn("ingestion_schedule_invalid", "schedule_id", schedID, "service", row.ServiceName, "error", calcErr)
			continue
		}
		nextTS := pgtype.Timestamptz{Time: nextRun.UTC(), Valid: true}

		if row.ServicePlatform != "snowflake" && row.ServicePlatform != "powerbi" {
			reason := fmt.Sprintf("Skipped: scheduled runs are not supported for platform %q", row.ServicePlatform)
			_, _ = q.MarkIngestionScheduleSkipped(ctx, sqlcdb.MarkIngestionScheduleSkippedParams{
				NextRunAt:  nextTS,
				SkipReason: pgtype.Text{String: reason, Valid: true},
				ID:         row.ID,
			})
			logger.Info("ingestion_schedule_skipped", "schedule_id", schedID, "service", row.ServiceName, "reason", reason)
			continue
		}

		if !row.ServiceIsEnabled {
			reason := "Skipped: service is disabled"
			_, _ = q.MarkIngestionScheduleSkipped(ctx, sqlcdb.MarkIngestionScheduleSkippedParams{
				NextRunAt:  nextTS,
				SkipReason: pgtype.Text{String: reason, Valid: true},
				ID:         row.ID,
			})
			logger.Info("ingestion_schedule_skipped", "schedule_id", schedID, "service", row.ServiceName, "reason", reason)
			continue
		}

		// Single-flight per service: skip when another run is already queued/running.
		active, aerr := q.HasActiveServiceIngestionRun(ctx, row.ServiceID)
		if aerr != nil {
			return 0, fmt.Errorf("check active run for service %s: %w", row.ServiceName, aerr)
		}
		if active {
			reason := "Skipped: another ingestion run is already active for this service"
			_, _ = q.MarkIngestionScheduleSkipped(ctx, sqlcdb.MarkIngestionScheduleSkippedParams{
				NextRunAt:  nextTS,
				SkipReason: pgtype.Text{String: reason, Valid: true},
				ID:         row.ID,
			})
			logger.Info("ingestion_schedule_skipped", "schedule_id", schedID, "service", row.ServiceName, "reason", reason)
			continue
		}

		runPrefix := "sf-"
		if row.ServicePlatform == "powerbi" {
			runPrefix = "pbi-"
		}
		runID := runPrefix + uuid.NewString()
		cfg := map[string]any{}
		if len(row.ConnectionConfig) > 0 {
			_ = json.Unmarshal(row.ConnectionConfig, &cfg)
		}
		if row.ServicePlatform == "snowflake" {
			if row.QueryHistoryWatermark.Valid {
				cfg["query_history_watermark"] = row.QueryHistoryWatermark.Time.UTC().Format(time.RFC3339)
			}
			if row.AccessHistoryWatermark.Valid {
				cfg["access_history_watermark"] = row.AccessHistoryWatermark.Time.UTC().Format(time.RFC3339)
			}
		}
		summaryJSON, _ := json.Marshal(map[string]any{
			"trigger":       "schedule",
			"schedule_id":   schedID,
			"schedule_name": row.Name,
			"cron_expr":     row.CronExpr,
			"timezone":      row.Timezone,
		})

		if _, cerr := q.CreateScheduledServiceIngestionRun(ctx, sqlcdb.CreateScheduledServiceIngestionRunParams{
			SourceType:  row.ServicePlatform,
			RunID:       runID,
			Producer:    "lensadata-scheduler",
			Status:      "running",
			ServiceID:   row.ServiceID,
			ScheduleID:  row.ID,
			TriggeredBy: pgtype.UUID{},
			Summary:     summaryJSON,
		}); cerr != nil {
			return 0, fmt.Errorf("create scheduled ingestion run: %w", cerr)
		}

		var jobArgs river.JobArgs
		if row.ServicePlatform == "powerbi" {
			targetSvcName := ""
			if row.TargetServiceName.Valid {
				targetSvcName = row.TargetServiceName.String
			}
			jobArgs = PowerbiIngestArgs{
				RunID:             runID,
				ServiceID:         svcID,
				ServiceName:       row.ServiceName,
				TargetServiceName: targetSvcName,
				Config:            cfg,
				SecretsEnc:        base64.StdEncoding.EncodeToString(row.SecretsEnc),
				Fresh:             false,
			}
		} else {
			jobArgs = SnowflakeIngestArgs{
				RunID:       runID,
				ServiceID:   svcID,
				ServiceName: row.ServiceName,
				Config:      cfg,
				SecretsEnc:  base64.StdEncoding.EncodeToString(row.SecretsEnc),
				Fresh:       false,
			}
		}
		jobRes, jerr := s.Client.InsertTx(ctx, tx, jobArgs, nil)
		if jerr != nil {
			return 0, fmt.Errorf("enqueue scheduled %s job: %w", row.ServicePlatform, jerr)
		}

		if _, uerr := q.MarkIngestionScheduleTriggered(ctx, sqlcdb.MarkIngestionScheduleTriggeredParams{
			NextRunAt:     nextTS,
			LastRunID:     pgtype.Text{String: runID, Valid: true},
			LastRunStatus: pgtype.Text{String: "running", Valid: true},
			ID:            row.ID,
		}); uerr != nil {
			return 0, fmt.Errorf("mark schedule triggered: %w", uerr)
		}

		auditMeta, _ := json.Marshal(map[string]any{
			"schedule_name": row.Name,
			"service_id":    svcID,
			"service_name":  row.ServiceName,
			"run_id":        runID,
			"job_id":        jobRes.Job.ID,
			"next_run_at":   nextRun.UTC().Format(time.RFC3339),
		})
		_, _ = q.InsertAuditLog(ctx, sqlcdb.InsertAuditLogParams{
			ActorUserID:  pgtype.UUID{},
			Action:       "ingestion.schedule.triggered",
			ResourceType: "ingestion_schedule",
			ResourceID:   pgtype.Text{String: schedID, Valid: true},
			Metadata:     auditMeta,
		})

		logger.Info("ingestion_schedule_triggered",
			"schedule_id", schedID,
			"schedule_name", row.Name,
			"service", row.ServiceName,
			"run_id", runID,
			"job_id", jobRes.Job.ID,
			"next_run_at", nextRun.UTC().Format(time.RFC3339),
		)
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit scheduler tx: %w", err)
	}
	return len(due), nil
}

func computeNextScheduleTime(cronExpr, tz string, after time.Time) (time.Time, error) {
	parsed, err := schedule.Parse(cronExpr)
	if err != nil {
		return time.Time{}, err
	}
	loc, _, err := schedule.LoadTimezone(tz)
	if err != nil {
		return time.Time{}, err
	}
	return parsed.Next(after, loc)
}
