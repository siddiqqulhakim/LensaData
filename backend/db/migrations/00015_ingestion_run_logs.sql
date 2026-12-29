-- +goose Up
-- Fase 4C — Per-run execution logs (debug query trace) shown in the Ingestion Runs UI.
-- Idempotent: IF NOT EXISTS. No FK: worker logs may arrive slightly before the
-- ingestion_runs row is created for auto-ingested dbt runs (same run_id text).

-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS ingestion_run_logs (
    id BIGSERIAL PRIMARY KEY,
    run_id TEXT NOT NULL,
    ts TIMESTAMPTZ NOT NULL DEFAULT now(),
    level TEXT NOT NULL DEFAULT 'info',
    logger TEXT NOT NULL DEFAULT '',
    message TEXT NOT NULL DEFAULT '',
    extra JSONB NOT NULL DEFAULT '{}'::jsonb
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_ingestion_run_logs_run_id ON ingestion_run_logs (run_id, id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX IF EXISTS idx_ingestion_run_logs_run_id;
DROP TABLE IF EXISTS ingestion_run_logs;
-- +goose StatementEnd
