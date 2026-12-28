-- +goose Up
-- Fase 1A+ — column-level lineage edges (derived from compiled SQL / explicit refs).

-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS lineage_column_edges (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    from_asset_id UUID NOT NULL REFERENCES catalog_assets(id) ON DELETE CASCADE,
    from_column TEXT NOT NULL,
    to_asset_id UUID NOT NULL REFERENCES catalog_assets(id) ON DELETE CASCADE,
    to_column TEXT NOT NULL,
    edge_source TEXT NOT NULL DEFAULT 'dbt',
    transform TEXT NOT NULL DEFAULT 'Direct',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (from_asset_id, from_column, to_asset_id, to_column, edge_source)
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_lineage_column_edges_from ON lineage_column_edges (from_asset_id);
CREATE INDEX IF NOT EXISTS idx_lineage_column_edges_to ON lineage_column_edges (to_asset_id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS lineage_column_edges;
-- +goose StatementEnd
