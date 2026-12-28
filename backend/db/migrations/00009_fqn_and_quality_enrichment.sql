-- +goose Up
-- Fase 3.8 — FQN-based asset identity (service prefix), enriched dbt quality assertions.

-- 1) Rewrite existing asset keys to use the amman_snowflake service prefix.
--    Existing keys are `<platform>.<database>.<schema>.<name>` where platform = snowflake.
--    FQN becomes `<service>.<database>.<schema>.<name>`; platform column stays `snowflake`.
-- +goose StatementBegin
UPDATE catalog_assets
SET asset_key = 'amman_snowflake.' || substr(asset_key, length('snowflake.') + 1)
WHERE asset_key LIKE 'snowflake.%'
  AND NOT EXISTS (
    SELECT 1 FROM catalog_assets other
    WHERE other.id <> catalog_assets.id
      AND other.asset_key = 'amman_snowflake.' || substr(catalog_assets.asset_key, length('snowflake.') + 1)
  );
-- +goose StatementEnd

-- 2) Explicit indexed service/database/schema columns for fast /explore filtering.
-- +goose StatementBegin
ALTER TABLE catalog_assets ADD COLUMN IF NOT EXISTS service_name TEXT NOT NULL DEFAULT '';
UPDATE catalog_assets SET service_name = split_part(asset_key, '.', 1) WHERE service_name = '';
-- +goose StatementEnd

-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_catalog_assets_service_name ON catalog_assets (service_name);
CREATE INDEX IF NOT EXISTS idx_catalog_assets_database_name ON catalog_assets (database_name);
CREATE INDEX IF NOT EXISTS idx_catalog_assets_schema_name ON catalog_assets (schema_name);
CREATE UNIQUE INDEX IF NOT EXISTS uq_catalog_assets_asset_key_lower ON catalog_assets (lower(asset_key));
CREATE INDEX IF NOT EXISTS idx_catalog_assets_data_product ON catalog_assets ((meta->>'data_product'));
-- +goose StatementEnd

-- 3) Enriched dbt test attributes on quality_assertions.
-- +goose StatementBegin
ALTER TABLE quality_assertions ADD COLUMN IF NOT EXISTS dimension TEXT NULL;
ALTER TABLE quality_assertions ADD COLUMN IF NOT EXISTS severity TEXT NULL;
ALTER TABLE quality_assertions ADD COLUMN IF NOT EXISTS blocking BOOL NULL;
ALTER TABLE quality_assertions ADD COLUMN IF NOT EXISTS threshold_pct DOUBLE PRECISION NULL;
ALTER TABLE quality_assertions ADD COLUMN IF NOT EXISTS level TEXT NULL;
ALTER TABLE quality_assertions ADD COLUMN IF NOT EXISTS dbt_unique_id TEXT NULL;
ALTER TABLE quality_assertions ADD COLUMN IF NOT EXISTS attached_node TEXT NULL;
ALTER TABLE quality_assertions ADD COLUMN IF NOT EXISTS alias TEXT NULL;
ALTER TABLE quality_assertions ADD COLUMN IF NOT EXISTS original_file_path TEXT NULL;
ALTER TABLE quality_assertions ADD COLUMN IF NOT EXISTS fail_calc TEXT NULL;
ALTER TABLE quality_assertions ADD COLUMN IF NOT EXISTS warn_if TEXT NULL;
ALTER TABLE quality_assertions ADD COLUMN IF NOT EXISTS error_if TEXT NULL;
ALTER TABLE quality_assertions ADD COLUMN IF NOT EXISTS where_clause TEXT NULL;
ALTER TABLE quality_assertions ADD COLUMN IF NOT EXISTS raw_code TEXT NULL;
ALTER TABLE quality_assertions ADD COLUMN IF NOT EXISTS compiled_code TEXT NULL;
ALTER TABLE quality_assertions ADD COLUMN IF NOT EXISTS tags TEXT[] NOT NULL DEFAULT '{}';
ALTER TABLE quality_assertions ADD COLUMN IF NOT EXISTS failures INT NULL;
ALTER TABLE quality_assertions ADD COLUMN IF NOT EXISTS execution_time DOUBLE PRECISION NULL;
ALTER TABLE quality_assertions ADD COLUMN IF NOT EXISTS message TEXT NULL;
ALTER TABLE quality_assertions ADD COLUMN IF NOT EXISTS source TEXT NOT NULL DEFAULT 'manual';
ALTER TABLE quality_assertions ADD COLUMN IF NOT EXISTS kwargs JSONB NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE quality_assertions ADD COLUMN IF NOT EXISTS test_metadata JSONB NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE quality_assertions ADD COLUMN IF NOT EXISTS meta JSONB NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE quality_assertions ADD COLUMN IF NOT EXISTS timing JSONB NOT NULL DEFAULT '[]'::jsonb;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_quality_assertions_dimension ON quality_assertions (dimension);
CREATE INDEX IF NOT EXISTS idx_quality_assertions_severity ON quality_assertions (severity);
CREATE INDEX IF NOT EXISTS idx_quality_assertions_blocking ON quality_assertions (blocking);
CREATE INDEX IF NOT EXISTS idx_quality_assertions_level ON quality_assertions (level);
CREATE INDEX IF NOT EXISTS idx_quality_assertions_source ON quality_assertions (source);
CREATE INDEX IF NOT EXISTS idx_quality_assertions_dbt_unique_id ON quality_assertions (dbt_unique_id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX IF EXISTS idx_quality_assertions_dbt_unique_id;
DROP INDEX IF EXISTS idx_quality_assertions_source;
DROP INDEX IF EXISTS idx_quality_assertions_level;
DROP INDEX IF EXISTS idx_quality_assertions_blocking;
DROP INDEX IF EXISTS idx_quality_assertions_severity;
DROP INDEX IF EXISTS idx_quality_assertions_dimension;
ALTER TABLE quality_assertions DROP COLUMN IF EXISTS timing;
ALTER TABLE quality_assertions DROP COLUMN IF EXISTS meta;
ALTER TABLE quality_assertions DROP COLUMN IF EXISTS test_metadata;
ALTER TABLE quality_assertions DROP COLUMN IF EXISTS kwargs;
ALTER TABLE quality_assertions DROP COLUMN IF EXISTS source;
ALTER TABLE quality_assertions DROP COLUMN IF EXISTS message;
ALTER TABLE quality_assertions DROP COLUMN IF EXISTS execution_time;
ALTER TABLE quality_assertions DROP COLUMN IF EXISTS failures;
ALTER TABLE quality_assertions DROP COLUMN IF EXISTS tags;
ALTER TABLE quality_assertions DROP COLUMN IF EXISTS compiled_code;
ALTER TABLE quality_assertions DROP COLUMN IF EXISTS raw_code;
ALTER TABLE quality_assertions DROP COLUMN IF EXISTS where_clause;
ALTER TABLE quality_assertions DROP COLUMN IF EXISTS error_if;
ALTER TABLE quality_assertions DROP COLUMN IF EXISTS warn_if;
ALTER TABLE quality_assertions DROP COLUMN IF EXISTS fail_calc;
ALTER TABLE quality_assertions DROP COLUMN IF EXISTS original_file_path;
ALTER TABLE quality_assertions DROP COLUMN IF EXISTS alias;
ALTER TABLE quality_assertions DROP COLUMN IF EXISTS attached_node;
ALTER TABLE quality_assertions DROP COLUMN IF EXISTS dbt_unique_id;
ALTER TABLE quality_assertions DROP COLUMN IF EXISTS level;
ALTER TABLE quality_assertions DROP COLUMN IF EXISTS threshold_pct;
ALTER TABLE quality_assertions DROP COLUMN IF EXISTS blocking;
ALTER TABLE quality_assertions DROP COLUMN IF EXISTS severity;
ALTER TABLE quality_assertions DROP COLUMN IF EXISTS dimension;
DROP INDEX IF EXISTS idx_catalog_assets_data_product;
DROP INDEX IF EXISTS uq_catalog_assets_asset_key_lower;
DROP INDEX IF EXISTS idx_catalog_assets_schema_name;
DROP INDEX IF EXISTS idx_catalog_assets_database_name;
DROP INDEX IF EXISTS idx_catalog_assets_service_name;
ALTER TABLE catalog_assets DROP COLUMN IF EXISTS service_name;
UPDATE catalog_assets
SET asset_key = 'snowflake.' || substr(asset_key, length('amman_snowflake.') + 1)
WHERE asset_key LIKE 'amman_snowflake.%';
-- +goose StatementEnd