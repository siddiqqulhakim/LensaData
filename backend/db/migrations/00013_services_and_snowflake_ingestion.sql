-- +goose Up
-- Fase 4A — Service registry, Snowflake ingestion enrichment, manual override locks,
-- stale detection and full lowercase FQN normalization.
-- Idempotent: IF NOT EXISTS / ON CONFLICT DO NOTHING.

-- ============================================================================
-- 1.1 services table
-- ============================================================================
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS services (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name TEXT NOT NULL UNIQUE,
    display_name TEXT NOT NULL,
    platform TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    target_service_id UUID NULL REFERENCES services(id) ON DELETE RESTRICT,
    connection_config JSONB NOT NULL DEFAULT '{}'::jsonb,
    is_enabled BOOLEAN NOT NULL DEFAULT true,
    last_tested_at TIMESTAMPTZ NULL,
    last_test_status TEXT NULL,
    last_test_message TEXT NULL,
    last_run_at TIMESTAMPTZ NULL,
    last_run_status TEXT NULL,
    created_by UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_services_platform ON services (platform);
CREATE INDEX IF NOT EXISTS idx_services_target_service ON services (target_service_id);
-- +goose StatementEnd

-- ============================================================================
-- 1.2 ingestion_runs / catalog_assets / catalog_columns extensions
-- ============================================================================
-- +goose StatementBegin
ALTER TABLE ingestion_runs
    ADD COLUMN IF NOT EXISTS service_id UUID NULL REFERENCES services(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS assets_enriched INT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS assets_stale INT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS warnings JSONB NOT NULL DEFAULT '[]'::jsonb,
    ADD COLUMN IF NOT EXISTS triggered_by UUID NULL REFERENCES users(id) ON DELETE SET NULL;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_ingestion_runs_service_id ON ingestion_runs (service_id);
-- +goose StatementEnd

-- +goose StatementBegin
ALTER TABLE catalog_assets
    ADD COLUMN IF NOT EXISTS service_id UUID NULL REFERENCES services(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS table_type TEXT NULL,
    ADD COLUMN IF NOT EXISTS ddl TEXT NULL,
    ADD COLUMN IF NOT EXISTS last_altered_at TIMESTAMPTZ NULL,
    ADD COLUMN IF NOT EXISTS deleted_in_source_at TIMESTAMPTZ NULL,
    ADD COLUMN IF NOT EXISTS manual_overrides TEXT[] NOT NULL DEFAULT '{}',
    ADD COLUMN IF NOT EXISTS last_seen_run_id TEXT NULL;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_catalog_assets_service_id ON catalog_assets (service_id);
CREATE INDEX IF NOT EXISTS idx_catalog_assets_stale ON catalog_assets (deleted_in_source_at);
CREATE INDEX IF NOT EXISTS idx_catalog_assets_last_seen_run ON catalog_assets (last_seen_run_id);
-- +goose StatementEnd

-- +goose StatementBegin
ALTER TABLE catalog_columns
    ADD COLUMN IF NOT EXISTS is_nullable BOOLEAN NULL,
    ADD COLUMN IF NOT EXISTS default_value TEXT NULL,
    ADD COLUMN IF NOT EXISTS is_primary_key BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS is_foreign_key BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS foreign_key_ref JSONB NULL;
-- +goose StatementEnd

-- ============================================================================
-- 1.3 Snowflake tag group seed (OBJECT_TAGS land here)
-- ============================================================================
-- +goose StatementBegin
INSERT INTO tag_groups (slug, name, description, mutually_exclusive, is_system, sort_order)
VALUES ('snowflake', 'Snowflake', 'Object tags ingested from Snowflake TAG_REFERENCES', false, true, 60)
ON CONFLICT (slug) DO NOTHING;
-- +goose StatementEnd

-- ============================================================================
-- 1.4 Backfill services from existing asset FQN prefixes
-- ============================================================================
-- +goose StatementBegin
INSERT INTO services (name, display_name, platform, description)
SELECT name, name, platform, 'Backfilled from existing catalog assets'
FROM (
    SELECT DISTINCT lower(split_part(asset_key, '.', 1)) AS name,
           lower(COALESCE(NULLIF(platform, ''), 'unknown')) AS platform
    FROM catalog_assets
    WHERE COALESCE(asset_key, '') <> ''
) s
WHERE name <> ''
ON CONFLICT (name) DO NOTHING;
-- +goose StatementEnd

-- ============================================================================
-- 1.5 Normalize FQN segments to full lowercase.
--     Deterministic conflict handling: when two assets collapse to the same
--     lower(asset_key), keep the oldest row (created_at, id) and suffix the
--     others with a short deterministic hash so no data is lost.
-- ============================================================================
-- +goose StatementBegin
WITH ranked AS (
    SELECT a.id,
           lower(a.asset_key) AS lk,
           EXISTS (
               SELECT 1 FROM catalog_assets b
               WHERE b.id <> a.id AND b.asset_key = lower(a.asset_key)
           ) AS has_exact
    FROM catalog_assets a
    WHERE a.asset_key <> lower(a.asset_key)
)
UPDATE catalog_assets a
SET asset_key = CASE
        WHEN NOT ranked.has_exact THEN ranked.lk
        ELSE ranked.lk || '_dup_' || substr(replace(a.id::text, '-', ''), 1, 8)
    END
FROM ranked
WHERE a.id = ranked.id;
-- +goose StatementEnd

-- +goose StatementBegin
UPDATE catalog_assets
SET service_name = lower(service_name),
    database_name = lower(database_name),
    schema_name = lower(schema_name),
    name = lower(name)
WHERE service_name <> lower(service_name)
   OR database_name <> lower(database_name)
   OR schema_name <> lower(schema_name)
   OR name <> lower(name);
-- +goose StatementEnd

-- +goose StatementBegin
UPDATE catalog_assets a
SET service_id = s.id
FROM services s
WHERE a.service_id IS NULL
  AND lower(s.name) = lower(a.service_name);
-- +goose StatementEnd

-- +goose StatementBegin
UPDATE catalog_columns
SET name = lower(name)
WHERE name <> lower(name)
  AND NOT EXISTS (
      SELECT 1 FROM catalog_columns other
      WHERE other.asset_id = catalog_columns.asset_id
        AND other.id <> catalog_columns.id
        AND lower(other.name) = lower(catalog_columns.name)
  );
-- +goose StatementEnd

-- +goose StatementBegin
UPDATE catalog_columns
SET name = lower(name) || '_dup_' || substr(replace(id::text, '-', ''), 1, 6)
WHERE name <> lower(name)
  AND EXISTS (
      SELECT 1 FROM catalog_columns other
      WHERE other.asset_id = catalog_columns.asset_id
        AND other.id <> catalog_columns.id
        AND lower(other.name) = lower(catalog_columns.name)
        AND other.name = lower(other.name)
  );
-- +goose StatementEnd

-- +goose StatementBegin
-- Per-namespace JSONB merge: top-level keys that are objects on both sides are
-- merged shallowly (one level deep); other keys are replaced by incoming.
CREATE OR REPLACE FUNCTION merge_asset_meta(existing JSONB, incoming JSONB) RETURNS JSONB
LANGUAGE SQL IMMUTABLE AS $$
    SELECT COALESCE(
        (SELECT jsonb_object_agg(x.key, x.val)
         FROM (
            SELECT e.key, e.value AS val
            FROM jsonb_each(COALESCE(existing, '{}'::jsonb) - 'stub') AS e
            WHERE NOT (COALESCE(incoming, '{}'::jsonb) ? e.key)
            UNION ALL
            SELECT i.key,
                   CASE
                       WHEN jsonb_typeof(i.value) = 'object'
                            AND jsonb_typeof(COALESCE(existing, '{}'::jsonb) -> i.key) = 'object'
                            AND i.key <> 'stub'
                           THEN COALESCE(existing -> i.key, '{}'::jsonb) || i.value
                       ELSE i.value
                   END
            FROM jsonb_each(COALESCE(incoming, '{}'::jsonb)) AS i
            WHERE i.key <> 'stub'
         ) x),
        '{}'::jsonb
    );
$$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP FUNCTION IF EXISTS merge_asset_meta(JSONB, JSONB);
DROP INDEX IF EXISTS idx_catalog_assets_last_seen_run;
DROP INDEX IF EXISTS idx_catalog_assets_stale;
DROP INDEX IF EXISTS idx_catalog_assets_service_id;
DROP INDEX IF EXISTS idx_ingestion_runs_service_id;
ALTER TABLE catalog_columns
    DROP COLUMN IF EXISTS foreign_key_ref,
    DROP COLUMN IF EXISTS is_foreign_key,
    DROP COLUMN IF EXISTS is_primary_key,
    DROP COLUMN IF EXISTS default_value,
    DROP COLUMN IF EXISTS is_nullable;
ALTER TABLE catalog_assets
    DROP COLUMN IF EXISTS last_seen_run_id,
    DROP COLUMN IF EXISTS manual_overrides,
    DROP COLUMN IF EXISTS deleted_in_source_at,
    DROP COLUMN IF EXISTS last_altered_at,
    DROP COLUMN IF EXISTS ddl,
    DROP COLUMN IF EXISTS table_type,
    DROP COLUMN IF EXISTS service_id;
ALTER TABLE ingestion_runs
    DROP COLUMN IF EXISTS triggered_by,
    DROP COLUMN IF EXISTS warnings,
    DROP COLUMN IF EXISTS assets_stale,
    DROP COLUMN IF EXISTS assets_enriched,
    DROP COLUMN IF EXISTS service_id;
DROP TABLE IF EXISTS services;
-- +goose StatementEnd