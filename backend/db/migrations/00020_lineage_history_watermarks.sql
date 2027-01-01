-- Fase 4F — Query/Access History incremental watermarks.
-- Per-service watermarks let Snowflake lineage phases resume from the last
-- completed window instead of re-fetching the full lookback on every run.
-- +goose Up
ALTER TABLE services
    ADD COLUMN IF NOT EXISTS query_history_watermark TIMESTAMPTZ NULL,
    ADD COLUMN IF NOT EXISTS access_history_watermark TIMESTAMPTZ NULL;

-- +goose Down
ALTER TABLE services
    DROP COLUMN IF EXISTS access_history_watermark,
    DROP COLUMN IF EXISTS query_history_watermark;
