-- +goose Up
-- Fase 1A — Catalog core (dbt metadata ingestion).
-- Idempotent: semua CREATE memakai IF NOT EXISTS.

-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS ingestion_runs (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    source_type TEXT NOT NULL DEFAULT 'dbt',
    run_id TEXT NOT NULL UNIQUE,
    producer TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'running',
    assets_upserted INT NOT NULL DEFAULT 0,
    edges_upserted INT NOT NULL DEFAULT 0,
    summary JSONB NOT NULL DEFAULT '{}'::jsonb,
    started_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    finished_at TIMESTAMPTZ NULL
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS catalog_assets (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    asset_key TEXT NOT NULL UNIQUE,
    platform TEXT NOT NULL,
    database_name TEXT NOT NULL DEFAULT '',
    schema_name TEXT NOT NULL DEFAULT '',
    name TEXT NOT NULL,
    asset_type TEXT NOT NULL,
    domain_id UUID NULL REFERENCES domains(id) ON DELETE SET NULL,
    description TEXT NOT NULL DEFAULT '',
    source_origin TEXT[] NOT NULL DEFAULT '{}',
    dbt_unique_id TEXT NULL,
    materialization TEXT NULL,
    package_name TEXT NULL,
    tags TEXT[] NOT NULL DEFAULT '{}',
    meta JSONB NOT NULL DEFAULT '{}'::jsonb,
    owner_hint TEXT NULL,
    latest_run_status TEXT NULL,
    latest_run_duration_ms DOUBLE PRECISION NULL,
    latest_run_at TIMESTAMPTZ NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_catalog_assets_domain_id ON catalog_assets (domain_id);
CREATE INDEX IF NOT EXISTS idx_catalog_assets_platform ON catalog_assets (platform);
CREATE INDEX IF NOT EXISTS idx_catalog_assets_asset_type ON catalog_assets (asset_type);
CREATE INDEX IF NOT EXISTS idx_catalog_assets_dbt_unique_id ON catalog_assets (dbt_unique_id);
CREATE INDEX IF NOT EXISTS idx_catalog_assets_tags_gin ON catalog_assets USING GIN (tags);
CREATE INDEX IF NOT EXISTS idx_catalog_assets_name_trgm ON catalog_assets USING GIN (name gin_trgm_ops);
CREATE INDEX IF NOT EXISTS idx_catalog_assets_asset_key_trgm ON catalog_assets USING GIN (asset_key gin_trgm_ops);
-- +goose StatementEnd

-- ParadeDB BM25 full-text index (pg_search V2 API, no key_field needed).
-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_catalog_assets_bm25 ON catalog_assets USING paradedb (name, description, asset_key, tags);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS catalog_columns (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    asset_id UUID NOT NULL REFERENCES catalog_assets(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    ordinal_position INT NULL,
    data_type TEXT NULL,
    description TEXT NOT NULL DEFAULT '',
    tags TEXT[] NOT NULL DEFAULT '{}',
    meta JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (asset_id, name)
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_catalog_columns_asset_id ON catalog_columns (asset_id);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS lineage_edges (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    source_asset_id UUID NOT NULL REFERENCES catalog_assets(id) ON DELETE CASCADE,
    target_asset_id UUID NOT NULL REFERENCES catalog_assets(id) ON DELETE CASCADE,
    edge_source TEXT NOT NULL DEFAULT 'dbt',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (source_asset_id, target_asset_id, edge_source)
);
-- +goose StatementEnd

-- Two-directional indexes for recursive upstream/downstream queries.
-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_lineage_edges_source ON lineage_edges (source_asset_id);
CREATE INDEX IF NOT EXISTS idx_lineage_edges_target ON lineage_edges (target_asset_id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS lineage_edges;
DROP TABLE IF EXISTS catalog_columns;
DROP INDEX IF EXISTS idx_catalog_assets_bm25;
DROP TABLE IF EXISTS catalog_assets;
DROP TABLE IF EXISTS ingestion_runs;
-- +goose StatementEnd
