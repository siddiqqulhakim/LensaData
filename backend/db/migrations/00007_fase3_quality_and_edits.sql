-- +goose Up
-- Fase 3 — inline edit optimistic locking, quality assertions & asset profiles.

-- +goose StatementBegin
ALTER TABLE catalog_assets ADD COLUMN IF NOT EXISTS edit_version INT NOT NULL DEFAULT 1;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS asset_profiles (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    asset_id UUID NOT NULL REFERENCES catalog_assets(id) ON DELETE CASCADE,
    row_count BIGINT NULL,
    size_bytes BIGINT NULL,
    column_stats JSONB NOT NULL DEFAULT '{}'::jsonb,
    profiled_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (asset_id)
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS quality_assertions (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    asset_id UUID NOT NULL REFERENCES catalog_assets(id) ON DELETE CASCADE,
    column_name TEXT NULL,
    assertion_type TEXT NOT NULL DEFAULT 'custom',
    name TEXT NOT NULL,
    config JSONB NOT NULL DEFAULT '{}'::jsonb,
    status TEXT NOT NULL DEFAULT 'unknown',
    last_result JSONB NOT NULL DEFAULT '{}'::jsonb,
    last_run_at TIMESTAMPTZ NULL,
    created_by UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE UNIQUE INDEX IF NOT EXISTS uq_quality_assertions
    ON quality_assertions (asset_id, COALESCE(column_name, ''), assertion_type, name);
CREATE INDEX IF NOT EXISTS idx_quality_assertions_asset ON quality_assertions (asset_id);
CREATE INDEX IF NOT EXISTS idx_quality_assertions_status ON quality_assertions (status);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS quality_assertions;
DROP TABLE IF EXISTS asset_profiles;
ALTER TABLE catalog_assets DROP COLUMN IF EXISTS edit_version;
-- +goose StatementEnd