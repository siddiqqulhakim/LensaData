-- +goose Up
-- Trigram GIN indexes to keep ILIKE search fast after catalog_columns/catalog_assets
-- gained 384-dim pgvector columns (prevents 20k-page sequential scans on 80k+ columns).

-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_catalog_columns_name_trgm
    ON catalog_columns USING gin (name gin_trgm_ops);
CREATE INDEX IF NOT EXISTS idx_catalog_columns_description_trgm
    ON catalog_columns USING gin (description gin_trgm_ops);
CREATE INDEX IF NOT EXISTS idx_catalog_assets_description_trgm
    ON catalog_assets USING gin (description gin_trgm_ops);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX IF EXISTS idx_catalog_assets_description_trgm;
DROP INDEX IF EXISTS idx_catalog_columns_description_trgm;
DROP INDEX IF EXISTS idx_catalog_columns_name_trgm;
-- +goose StatementEnd
