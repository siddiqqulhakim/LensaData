-- +goose Up
-- Ingestion Scheduler: recurring cron schedules for connector services.
-- Idempotent: IF NOT EXISTS.

-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS ingestion_schedules (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    service_id UUID NOT NULL REFERENCES services(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    cron_expr TEXT NOT NULL,
    timezone TEXT NOT NULL DEFAULT 'Asia/Jakarta',
    is_enabled BOOLEAN NOT NULL DEFAULT true,
    next_run_at TIMESTAMPTZ NULL,
    last_run_at TIMESTAMPTZ NULL,
    last_run_id TEXT NULL,
    last_run_status TEXT NULL,
    last_skip_reason TEXT NULL,
    last_skipped_at TIMESTAMPTZ NULL,
    created_by UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    updated_by UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE UNIQUE INDEX IF NOT EXISTS uq_ingestion_schedules_service_name
    ON ingestion_schedules (service_id, lower(name));
CREATE INDEX IF NOT EXISTS idx_ingestion_schedules_service_id
    ON ingestion_schedules (service_id);
CREATE INDEX IF NOT EXISTS idx_ingestion_schedules_due
    ON ingestion_schedules (next_run_at)
    WHERE is_enabled = true AND next_run_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_ingestion_schedules_last_run_id
    ON ingestion_schedules (last_run_id)
    WHERE last_run_id IS NOT NULL;
-- +goose StatementEnd

-- +goose StatementBegin
ALTER TABLE ingestion_runs
    ADD COLUMN IF NOT EXISTS schedule_id UUID NULL REFERENCES ingestion_schedules(id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS idx_ingestion_runs_schedule_id
    ON ingestion_runs (schedule_id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX IF EXISTS idx_ingestion_runs_schedule_id;
ALTER TABLE ingestion_runs
    DROP COLUMN IF EXISTS schedule_id;
DROP INDEX IF EXISTS idx_ingestion_schedules_last_run_id;
DROP INDEX IF EXISTS idx_ingestion_schedules_due;
DROP INDEX IF EXISTS idx_ingestion_schedules_service_id;
DROP INDEX IF EXISTS uq_ingestion_schedules_service_name;
DROP TABLE IF EXISTS ingestion_schedules;
-- +goose StatementEnd
