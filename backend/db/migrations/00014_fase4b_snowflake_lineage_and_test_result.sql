-- +goose Up
-- Fase 4B — Snowflake lineage (DDL sqlglot + OBJECT_DEPENDENCIES + optional QUERY_HISTORY)
-- and persisted Test Connection capability result.
-- Idempotent: IF NOT EXISTS.

-- +goose StatementBegin
ALTER TABLE services
    ADD COLUMN IF NOT EXISTS last_test_result JSONB NULL;
-- +goose StatementEnd

-- +goose StatementBegin
ALTER TABLE ingestion_runs
    ADD COLUMN IF NOT EXISTS column_edges_upserted INT NOT NULL DEFAULT 0;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE ingestion_runs
    DROP COLUMN IF EXISTS column_edges_upserted;
ALTER TABLE services
    DROP COLUMN IF EXISTS last_test_result;
-- +goose StatementEnd
