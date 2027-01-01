-- Ingestion Scheduler CRUD and worker dispatch queries.

-- name: ListIngestionSchedules :many
SELECT sch.id, sch.service_id, s.name AS service_name, s.display_name AS service_display_name,
       s.platform AS service_platform, s.is_enabled AS service_is_enabled,
       sch.name, sch.description, sch.cron_expr, sch.timezone, sch.is_enabled,
       sch.next_run_at, sch.last_run_at, sch.last_run_id, sch.last_run_status,
       sch.last_skip_reason, sch.last_skipped_at,
       sch.created_by, cu.display_name AS created_by_name,
       sch.updated_by, uu.display_name AS updated_by_name,
       sch.created_at, sch.updated_at,
       count(*) OVER()::int AS total
FROM ingestion_schedules sch
JOIN services s ON s.id = sch.service_id
LEFT JOIN users cu ON cu.id = sch.created_by
LEFT JOIN users uu ON uu.id = sch.updated_by
WHERE (sqlc.narg(service_id)::uuid IS NULL OR sch.service_id = sqlc.narg(service_id)::uuid)
  AND (sqlc.narg(is_enabled)::bool IS NULL OR sch.is_enabled = sqlc.narg(is_enabled)::bool)
ORDER BY s.name ASC, sch.name ASC
LIMIT sqlc.arg(lim)::int OFFSET sqlc.arg(off)::int;

-- name: GetIngestionScheduleByID :one
SELECT sch.id, sch.service_id, s.name AS service_name, s.display_name AS service_display_name,
       s.platform AS service_platform, s.is_enabled AS service_is_enabled,
       sch.name, sch.description, sch.cron_expr, sch.timezone, sch.is_enabled,
       sch.next_run_at, sch.last_run_at, sch.last_run_id, sch.last_run_status,
       sch.last_skip_reason, sch.last_skipped_at,
       sch.created_by, cu.display_name AS created_by_name,
       sch.updated_by, uu.display_name AS updated_by_name,
       sch.created_at, sch.updated_at
FROM ingestion_schedules sch
JOIN services s ON s.id = sch.service_id
LEFT JOIN users cu ON cu.id = sch.created_by
LEFT JOIN users uu ON uu.id = sch.updated_by
WHERE sch.id = @id::uuid;

-- name: CreateIngestionSchedule :one
INSERT INTO ingestion_schedules (
    service_id, name, description, cron_expr, timezone, is_enabled, next_run_at, created_by, updated_by
) VALUES (
    @service_id, @name, @description, @cron_expr, @timezone, @is_enabled, @next_run_at, @created_by, @updated_by
)
RETURNING id;

-- name: UpdateIngestionSchedule :one
UPDATE ingestion_schedules
SET name = @name,
    description = @description,
    cron_expr = @cron_expr,
    timezone = @timezone,
    is_enabled = @is_enabled,
    next_run_at = @next_run_at,
    updated_by = @updated_by,
    updated_at = now()
WHERE id = @id::uuid
RETURNING id;

-- name: DeleteIngestionSchedule :execrows
DELETE FROM ingestion_schedules WHERE id = @id::uuid;

-- name: ClaimDueIngestionSchedules :many
SELECT sch.id, sch.service_id, sch.name, sch.cron_expr, sch.timezone, sch.next_run_at,
       s.name AS service_name, s.platform AS service_platform, s.is_enabled AS service_is_enabled,
       ts.name AS target_service_name,
       s.connection_config, s.secrets_enc, s.query_history_watermark, s.access_history_watermark
FROM ingestion_schedules sch
JOIN services s ON s.id = sch.service_id
LEFT JOIN services ts ON ts.id = s.target_service_id
WHERE sch.is_enabled = true
  AND sch.next_run_at IS NOT NULL
  AND sch.next_run_at <= @now_ts::timestamptz
ORDER BY sch.next_run_at ASC
LIMIT sqlc.arg(lim)::int
FOR UPDATE OF sch SKIP LOCKED;

-- name: MarkIngestionScheduleTriggered :execrows
UPDATE ingestion_schedules
SET next_run_at = @next_run_at,
    last_run_at = now(),
    last_run_id = @last_run_id,
    last_run_status = @last_run_status,
    last_skip_reason = NULL,
    last_skipped_at = NULL,
    updated_at = now()
WHERE id = @id::uuid;

-- name: MarkIngestionScheduleManualTriggered :execrows
UPDATE ingestion_schedules
SET last_run_at = now(),
    last_run_id = @last_run_id,
    last_run_status = @last_run_status,
    last_skip_reason = NULL,
    last_skipped_at = NULL,
    updated_at = now()
WHERE id = @id::uuid;

-- name: MarkIngestionScheduleSkipped :execrows
UPDATE ingestion_schedules
SET next_run_at = @next_run_at,
    last_skip_reason = @skip_reason,
    last_skipped_at = now(),
    updated_at = now()
WHERE id = @id::uuid;

-- name: UpdateIngestionScheduleLastRunStatus :execrows
UPDATE ingestion_schedules
SET last_run_status = @status,
    updated_at = now()
WHERE last_run_id = @run_id::text;

-- name: CreateScheduledServiceIngestionRun :one
INSERT INTO ingestion_runs (source_type, run_id, producer, status, service_id, schedule_id, triggered_by, summary, started_at)
VALUES (@source_type, @run_id, @producer, @status, @service_id, @schedule_id, @triggered_by, @summary, now())
RETURNING id, run_id;
