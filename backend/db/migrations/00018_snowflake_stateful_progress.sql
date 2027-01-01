-- +goose Up
-- Fase 4D — Stateful async Snowflake ingest: progress + checkpoint pointer.
-- Idempotent: IF NOT EXISTS.

-- +goose StatementBegin
ALTER TABLE ingestion_runs
    ADD COLUMN IF NOT EXISTS progress JSONB NOT NULL DEFAULT '{}'::jsonb,
    ADD COLUMN IF NOT EXISTS checkpoint_path TEXT NULL;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE ingestion_runs
    DROP COLUMN IF EXISTS checkpoint_path,
    DROP COLUMN IF EXISTS progress;
-- +goose StatementEnd