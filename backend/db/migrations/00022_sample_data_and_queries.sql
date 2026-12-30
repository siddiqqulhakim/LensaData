-- +goose Up
-- Milestone 1 — Sample Data & Sample Queries (safe preview controls).

CREATE TABLE IF NOT EXISTS asset_sample_data (
    asset_id UUID PRIMARY KEY REFERENCES catalog_assets(id) ON DELETE CASCADE,
    columns JSONB NOT NULL DEFAULT '[]'::jsonb,
    rows JSONB NOT NULL DEFAULT '[]'::jsonb,
    row_limit INT NOT NULL DEFAULT 10,
    row_count_sampled INT NOT NULL DEFAULT 0,
    redacted_columns TEXT[] NOT NULL DEFAULT '{}',
    warnings TEXT[] NOT NULL DEFAULT '{}',
    run_id TEXT NULL,
    sampled_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS asset_sample_queries (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    asset_id UUID NOT NULL REFERENCES catalog_assets(id) ON DELETE CASCADE,
    title TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    sql_text TEXT NOT NULL,
    language TEXT NOT NULL DEFAULT 'sql',
    source TEXT NOT NULL CHECK (source IN ('manual', 'query_history', 'auto_template')),
    execution_count INT NOT NULL DEFAULT 0,
    avg_duration_ms INT NULL,
    last_executed_at TIMESTAMPTZ NULL,
    is_public BOOLEAN NOT NULL DEFAULT false,
    sql_hash TEXT NOT NULL,
    last_seen_run_id TEXT NULL,
    created_by UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_asset_sample_queries_source_hash
    ON asset_sample_queries (asset_id, source, sql_hash);
CREATE INDEX IF NOT EXISTS idx_asset_sample_queries_asset_id
    ON asset_sample_queries (asset_id);
CREATE INDEX IF NOT EXISTS idx_asset_sample_queries_public
    ON asset_sample_queries (is_public) WHERE is_public = true;

-- +goose Down
DROP TABLE IF EXISTS asset_sample_queries;
DROP TABLE IF EXISTS asset_sample_data;
