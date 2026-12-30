-- Fase 4A — Service registry and Snowflake ingestion queries.

-- ============================================================
-- Services CRUD
-- ============================================================

-- name: ListServices :many
SELECT s.id, s.name, s.display_name, s.platform, s.description,
       s.target_service_id, ts.name AS target_service_name,
       s.connection_config, s.is_enabled,
       s.last_tested_at, s.last_test_status, s.last_test_message, s.last_test_result,
       s.last_run_at, s.last_run_status,
       s.created_by, s.created_at, s.updated_at,
       (SELECT count(*) FROM catalog_assets a WHERE a.service_id = s.id)::int AS asset_count,
       count(*) OVER()::int AS total
FROM services s
LEFT JOIN services ts ON ts.id = s.target_service_id
WHERE (sqlc.narg(platform)::text IS NULL OR s.platform = sqlc.narg(platform)::text)
  AND (sqlc.narg(q)::text IS NULL OR s.name ILIKE '%' || sqlc.narg(q)::text || '%'
       OR s.display_name ILIKE '%' || sqlc.narg(q)::text || '%'
       OR s.description ILIKE '%' || sqlc.narg(q)::text || '%')
ORDER BY s.platform ASC, s.name ASC
LIMIT sqlc.arg(lim)::int OFFSET sqlc.arg(off)::int;

-- name: GetServiceByID :one
SELECT s.id, s.name, s.display_name, s.platform, s.description,
       s.target_service_id, ts.name AS target_service_name,
       s.connection_config, s.is_enabled,
       s.last_tested_at, s.last_test_status, s.last_test_message, s.last_test_result,
       s.last_run_at, s.last_run_status,
       s.created_by, s.created_at, s.updated_at,
       (SELECT count(*) FROM catalog_assets a WHERE a.service_id = s.id)::int AS asset_count
FROM services s
LEFT JOIN services ts ON ts.id = s.target_service_id
WHERE s.id = $1;

-- name: GetServiceByName :one
SELECT id, name, display_name, platform, description, target_service_id, connection_config,
       is_enabled, last_tested_at, last_test_status, last_test_message, last_run_at,
       last_run_status, created_by, created_at, updated_at
FROM services WHERE name = lower(@name::text);

-- name: GetServiceIDByName :one
SELECT id, name, platform, target_service_id FROM services WHERE name = lower(@name::text);

-- name: GetServiceTarget :one
SELECT s.id, s.name, s.platform, s.target_service_id, ts.name AS target_service_name, ts.platform AS target_platform
FROM services s
LEFT JOIN services ts ON ts.id = s.target_service_id
WHERE s.id = @id::uuid;

-- name: CreateService :one
INSERT INTO services (name, display_name, platform, description, target_service_id, connection_config, is_enabled, created_by, secrets_enc)
VALUES (@name, @display_name, @platform, @description, @target_service_id, @connection_config, @is_enabled, @created_by, @secrets_enc)
RETURNING id;

-- name: UpdateService :one
UPDATE services
SET display_name = @display_name,
    platform = @platform,
    description = @description,
    target_service_id = @target_service_id,
    connection_config = @connection_config,
    is_enabled = @is_enabled,
    secrets_enc = @secrets_enc,
    updated_at = now()
WHERE id = @id
RETURNING id;

-- name: GetServiceSecretsByID :one
SELECT secrets_enc FROM services WHERE id = @id::uuid;

-- name: DeleteService :execrows
DELETE FROM services WHERE id = $1;

-- name: CountServiceDependents :one
SELECT count(*)::int AS count FROM services WHERE target_service_id = $1;

-- name: UpdateServiceTestResult :execrows
UPDATE services
SET last_tested_at = now(),
    last_test_status = @status,
    last_test_message = @message,
    last_test_result = @last_test_result,
    updated_at = now()
WHERE id = @id;

-- name: UpdateServiceLastRun :execrows
UPDATE services
SET last_run_at = now(),
    last_run_status = @status,
    updated_at = now()
WHERE id = @id;

-- ============================================================
-- Service-scoped ingestion run helpers
-- ============================================================

-- name: CreateServiceIngestionRun :one
INSERT INTO ingestion_runs (source_type, run_id, producer, status, service_id, triggered_by, summary, started_at)
VALUES (@source_type, @run_id, @producer, @status, @service_id, @triggered_by, @summary, now())
RETURNING id, run_id;

-- name: ListIngestionRunsByService :many
SELECT r.id, r.source_type, r.run_id, r.producer, r.status, r.assets_upserted, r.edges_upserted,
       r.assets_enriched, r.assets_stale, r.warnings, r.summary, r.progress, r.started_at, r.finished_at,
       r.service_id, s.name AS service_name, s.platform AS service_platform,
       r.uploaded_by, u.display_name AS uploaded_by_name,
       r.error_message, r.column_edges_upserted, count(*) OVER()::int AS total
FROM ingestion_runs r
LEFT JOIN services s ON s.id = r.service_id
LEFT JOIN users u ON u.id = r.uploaded_by
WHERE (sqlc.narg(service_id)::uuid IS NULL OR r.service_id = sqlc.narg(service_id)::uuid)
  AND (sqlc.narg(platform)::text IS NULL OR s.platform = sqlc.narg(platform)::text)
  AND (sqlc.narg(source_type)::text IS NULL OR r.source_type = sqlc.narg(source_type)::text)
  AND (sqlc.narg(status)::text IS NULL OR r.status = sqlc.narg(status)::text)
ORDER BY r.started_at DESC
LIMIT sqlc.arg(lim)::int OFFSET sqlc.arg(off)::int;

-- name: CountIngestionRunsByService :one
SELECT count(*)::int AS total
FROM ingestion_runs r
LEFT JOIN services s ON s.id = r.service_id
WHERE (sqlc.narg(service_id)::uuid IS NULL OR r.service_id = sqlc.narg(service_id)::uuid)
  AND (sqlc.narg(platform)::text IS NULL OR s.platform = sqlc.narg(platform)::text)
  AND (sqlc.narg(source_type)::text IS NULL OR r.source_type = sqlc.narg(source_type)::text)
  AND (sqlc.narg(status)::text IS NULL OR r.status = sqlc.narg(status)::text);

-- name: UpdateSnowflakeRunProgress :one
UPDATE ingestion_runs
SET status = @status,
    assets_upserted = @assets_upserted,
    assets_enriched = @assets_enriched,
    assets_stale = @assets_stale,
    edges_upserted = @edges_upserted,
    column_edges_upserted = @column_edges_upserted,
    warnings = @warnings,
    summary = @summary,
    error_message = COALESCE(@error_message, error_message),
    finished_at = COALESCE(@finished_at, finished_at)
WHERE run_id = @run_id
RETURNING id, status;

-- ============================================================
-- Snowflake asset upsert (zero data loss merge contract)
-- ============================================================

-- name: UpsertSnowflakeAsset :one
-- Snowflake-owned fields are merged non-destructively; dbt/governance fields are
-- left untouched. manual_overrides protects description from being overwritten.
INSERT INTO catalog_assets (
    asset_key, platform, service_name, service_id, database_name, schema_name, name,
    asset_type, table_type, domain_id, description, source_origin, meta,
    ddl, last_altered_at, deleted_in_source_at, last_seen_run_id
) VALUES (
    @asset_key, @platform, @service_name, @service_id, @database_name, @schema_name, @name,
    @asset_type, @table_type, @domain_id,
    CASE WHEN 'description' = ANY(COALESCE(@manual_overrides::text[], '{}')) THEN '' ELSE @description::text END,
    ARRAY['snowflake']::text[], @meta::jsonb,
    NULLIF(@ddl::text, ''), @last_altered_at, NULL, @run_id
)
ON CONFLICT (asset_key) DO UPDATE SET
    platform = COALESCE(NULLIF(catalog_assets.platform, ''), EXCLUDED.platform),
    service_name = CASE WHEN catalog_assets.service_name = '' THEN EXCLUDED.service_name ELSE catalog_assets.service_name END,
    service_id = COALESCE(EXCLUDED.service_id, catalog_assets.service_id),
    database_name = EXCLUDED.database_name,
    schema_name = EXCLUDED.schema_name,
    name = EXCLUDED.name,
    table_type = COALESCE(EXCLUDED.table_type, catalog_assets.table_type),
    asset_type = CASE
        WHEN catalog_assets.meta->>'stub' = 'true' THEN EXCLUDED.asset_type
        ELSE catalog_assets.asset_type
    END,
    domain_id = COALESCE(catalog_assets.domain_id, EXCLUDED.domain_id),
    description = CASE
        WHEN 'description' = ANY(catalog_assets.manual_overrides) THEN catalog_assets.description
        WHEN COALESCE(catalog_assets.description, '') = '' THEN EXCLUDED.description
        ELSE catalog_assets.description
    END,
    source_origin = (
        SELECT COALESCE(array_agg(DISTINCT x ORDER BY x), '{}'::text[])
        FROM unnest(catalog_assets.source_origin || EXCLUDED.source_origin) AS x
    ),
    meta = merge_asset_meta(catalog_assets.meta, EXCLUDED.meta),
    ddl = COALESCE(NULLIF(EXCLUDED.ddl, ''), catalog_assets.ddl),
    last_altered_at = COALESCE(EXCLUDED.last_altered_at, catalog_assets.last_altered_at),
    deleted_in_source_at = NULL,
    last_seen_run_id = EXCLUDED.last_seen_run_id,
    updated_at = now()
RETURNING id, (xmax = 0) AS inserted, source_origin;

-- name: UpsertSnowflakeStubAsset :one
INSERT INTO catalog_assets (
    asset_key, platform, service_name, service_id, database_name, schema_name, name,
    asset_type, domain_id, description, source_origin, meta, last_seen_run_id
) VALUES (
    @asset_key, @platform, @service_name, @service_id, @database_name, @schema_name, @name,
    'table', @domain_id, '', ARRAY['snowflake']::text[], @meta::jsonb, @run_id
)
ON CONFLICT (asset_key) DO UPDATE SET
    source_origin = (
        SELECT COALESCE(array_agg(DISTINCT x ORDER BY x), '{}'::text[])
        FROM unnest(catalog_assets.source_origin || EXCLUDED.source_origin) AS x
    ),
    meta = merge_asset_meta(catalog_assets.meta, EXCLUDED.meta),
    updated_at = now()
RETURNING id;

-- name: ListCatalogAssetsByServiceForStale :many
SELECT id, asset_key
FROM catalog_assets
WHERE service_id = @service_id::uuid
  AND deleted_in_source_at IS NULL
  AND (sqlc.narg(run_id)::text IS NULL OR last_seen_run_id IS DISTINCT FROM sqlc.narg(run_id)::text)
  AND (sqlc.narg(databases)::text[] IS NULL OR database_name = ANY(sqlc.narg(databases)::text[]))
  AND (sqlc.narg(schemas)::text[] IS NULL OR schema_name = ANY(sqlc.narg(schemas)::text[]));

-- name: MarkCatalogAssetsStale :execrows
UPDATE catalog_assets
SET deleted_in_source_at = now(), updated_at = now()
WHERE id = ANY(@ids::uuid[]) AND deleted_in_source_at IS NULL;

-- name: ResetStaleForSeenRun :execrows
UPDATE catalog_assets
SET deleted_in_source_at = NULL
WHERE service_id = @service_id::uuid
  AND last_seen_run_id = @run_id::text
  AND deleted_in_source_at IS NOT NULL;

-- ============================================================
-- Snowflake column upsert (case-insensitive name)
-- ============================================================

-- name: GetCatalogColumnByLowerName :one
SELECT id, name, description, meta, data_type, ordinal_position, tags,
       is_nullable, default_value, is_primary_key, is_foreign_key, foreign_key_ref
FROM catalog_columns
WHERE asset_id = @asset_id AND lower(name) = lower(@name::text);

-- name: UpdateSnowflakeColumn :one
UPDATE catalog_columns
SET data_type = COALESCE(NULLIF(@data_type::text, ''), data_type),
    ordinal_position = COALESCE(@ordinal_position, ordinal_position),
    description = CASE
        WHEN lower(name) = ANY(COALESCE(@locked_columns::text[], '{}')) THEN description
        WHEN @overwrite_description::bool THEN @description::text
        WHEN COALESCE(description, '') <> '' THEN description
        ELSE COALESCE(NULLIF(@description::text, ''), description)
    END,
    meta = merge_asset_meta(meta, @meta::jsonb),
    is_nullable = COALESCE(@is_nullable, is_nullable),
    default_value = COALESCE(NULLIF(@default_value::text, ''), default_value),
    is_primary_key = is_primary_key OR @is_primary_key,
    is_foreign_key = is_foreign_key OR @is_foreign_key,
    foreign_key_ref = COALESCE(@foreign_key_ref::jsonb, foreign_key_ref),
    updated_at = now()
WHERE id = @id
RETURNING id, name;

-- name: InsertSnowflakeColumn :one
INSERT INTO catalog_columns (
    asset_id, name, ordinal_position, data_type, description, meta,
    is_nullable, default_value, is_primary_key, is_foreign_key, foreign_key_ref
) VALUES (
    @asset_id, lower(@name), @ordinal_position, @data_type,
    CASE WHEN lower(@name) = ANY(COALESCE(@locked_columns::text[], '{}')) THEN '' ELSE @description::text END,
    @meta::jsonb, @is_nullable, @default_value, @is_primary_key, @is_foreign_key, @foreign_key_ref::jsonb
)
ON CONFLICT (asset_id, name) DO UPDATE SET
    ordinal_position = COALESCE(EXCLUDED.ordinal_position, catalog_columns.ordinal_position),
    data_type = COALESCE(NULLIF(EXCLUDED.data_type, ''), catalog_columns.data_type),
    description = CASE
        WHEN lower(catalog_columns.name) = ANY(COALESCE(@locked_columns::text[], '{}')) THEN catalog_columns.description
        WHEN COALESCE(catalog_columns.description, '') <> '' THEN catalog_columns.description
        ELSE COALESCE(NULLIF(EXCLUDED.description, ''), catalog_columns.description)
    END,
    meta = merge_asset_meta(catalog_columns.meta, EXCLUDED.meta),
    is_nullable = COALESCE(EXCLUDED.is_nullable, catalog_columns.is_nullable),
    default_value = COALESCE(NULLIF(EXCLUDED.default_value, ''), catalog_columns.default_value),
    is_primary_key = catalog_columns.is_primary_key OR EXCLUDED.is_primary_key,
    is_foreign_key = catalog_columns.is_foreign_key OR EXCLUDED.is_foreign_key,
    foreign_key_ref = COALESCE(EXCLUDED.foreign_key_ref, catalog_columns.foreign_key_ref),
    updated_at = now()
RETURNING id, name;

-- name: UpdateDbtColumn :one
UPDATE catalog_columns
SET ordinal_position = COALESCE(COALESCE(@ordinal_position::int, ordinal_position), ordinal_position),
    data_type = COALESCE(NULLIF(@data_type, ''), data_type)
WHERE id = @id
RETURNING id;

-- name: GetCatalogColumnIDByLowerName :one
SELECT id, name FROM catalog_columns WHERE asset_id = @asset_id AND lower(name) = lower(@name::text);

-- name: ClearSnowflakeColumnFlagsForAsset :execrows
-- Reset structural flags before applying a fresh Snowflake snapshot for the asset.
UPDATE catalog_columns
SET is_primary_key = false, is_foreign_key = false, foreign_key_ref = NULL
WHERE asset_id = $1;

-- name: ListCatalogColumnNamesForAsset :many
SELECT lower(name) AS name FROM catalog_columns WHERE asset_id = $1;

-- ============================================================
-- Snowflake object tags
-- ============================================================

-- name: UpsertSnowflakeTag :one
INSERT INTO tags (group_id, slug, fqn, name, description, color_key, source)
SELECT g.id, @slug, 'snowflake.' || @slug, @name, @description, 'sky', 'snowflake'
FROM tag_groups g WHERE g.slug = 'snowflake'
ON CONFLICT (fqn) DO UPDATE SET name = EXCLUDED.name, description = EXCLUDED.description
RETURNING id, group_id, slug, fqn, name, description, color_key, source;

-- name: GetTagByFqnAny :one
SELECT id, fqn, name, slug FROM tags WHERE lower(fqn) = lower(@fqn::text);

-- name: DeleteSnowflakeTagAssignmentsForAsset :execrows
DELETE FROM tag_assignments ta
USING tags t, tag_groups g
WHERE ta.tag_id = t.id
  AND t.group_id = g.id
  AND g.slug = 'snowflake'
  AND ta.asset_id = @asset_id
  AND ta.source = 'snowflake';

-- ============================================================
-- Account / catalog asset lookups for services
-- ============================================================

-- name: GetCatalogAssetServiceInfo :one
SELECT a.id, a.asset_key, a.service_id, a.service_name, a.platform,
       a.domain_id, a.domain_source, a.owner_user_id,
       a.description, a.deleted_in_source_at, a.last_seen_run_id,
       a.manual_overrides
FROM catalog_assets a WHERE a.id = $1;

-- name: GetCatalogAssetIDByKeyLower :one
SELECT id FROM catalog_assets WHERE lower(asset_key) = lower($1);
-- name: UpdateIngestionRunServiceAndTime :execrows
UPDATE ingestion_runs
SET service_id = COALESCE(@service_id, service_id)
WHERE run_id = @run_id;

-- name: GetCatalogAssetOriginsByID :one
SELECT source_origin FROM catalog_assets WHERE id = $1;

-- name: ListManualColumnLocks :many
SELECT substr(x, length('column_description:') + 1)::text AS col
FROM catalog_assets, unnest(manual_overrides) AS x
WHERE id = @asset_id::uuid AND x LIKE 'column_description:%';

-- name: UpsertSnowflakeAssetProfile :one
INSERT INTO asset_profiles (asset_id, row_count, size_bytes, column_stats, profiled_at)
VALUES (@asset_id, @row_count, @size_bytes, '{}'::jsonb, now())
ON CONFLICT (asset_id) DO UPDATE SET
    row_count = COALESCE(EXCLUDED.row_count, asset_profiles.row_count),
    size_bytes = COALESCE(EXCLUDED.size_bytes, asset_profiles.size_bytes),
    profiled_at = now()
RETURNING id;

-- name: UpdateServiceLastRunStatus :execrows
UPDATE services
SET last_run_at = now(),
    last_run_status = @status,
    updated_at = now()
WHERE id = @id::uuid;

-- name: IsStubAsset :one
SELECT COALESCE((meta->>'stub')::bool, false)::bool AS is_stub FROM catalog_assets WHERE id = $1;

-- name: SetIngestionRunServiceID :execrows
UPDATE ingestion_runs SET service_id = COALESCE(@service_id, service_id) WHERE run_id = @run_id;

-- name: UpdateIngestionRunProgress :execrows
UPDATE ingestion_runs
SET progress = @progress::jsonb,
    checkpoint_path = COALESCE(sqlc.narg(checkpoint_path)::text, checkpoint_path),
    status = COALESCE(sqlc.narg(status)::text, status)
WHERE run_id = @run_id;

-- name: ResetIngestionRunForResume :execrows
UPDATE ingestion_runs
SET status = 'running',
    error_message = NULL,
    finished_at = NULL
WHERE run_id = @run_id;

-- name: RequeueRunForResume :execrows
UPDATE ingestion_runs
SET status = 'running',
    error_message = NULL,
    finished_at = NULL,
    progress = '{}'::jsonb,
    checkpoint_path = NULL
WHERE run_id = @run_id;

-- name: GetIngestionRunProgress :one
SELECT run_id, status, service_id, progress, checkpoint_path, error_message, finished_at
FROM ingestion_runs WHERE run_id = @run_id;

-- name: HasActiveServiceIngestionRun :one
SELECT EXISTS (
    SELECT 1 FROM ingestion_runs
    WHERE service_id = @service_id::uuid
      AND status IN ('queued', 'running')
)::bool AS active;

-- name: GetResumableServiceRun :one
SELECT run_id, status, service_id, checkpoint_path
FROM ingestion_runs
WHERE service_id = @service_id::uuid
  AND status IN ('failed', 'partial')
ORDER BY started_at DESC
LIMIT 1;

-- name: GetIngestionRunWithService :one
SELECT r.run_id, r.status, r.service_id,
       s.connection_config, s.name AS service_name, s.platform, s.is_enabled, s.secrets_enc
FROM ingestion_runs r
JOIN services s ON s.id = r.service_id
WHERE r.run_id = $1;

-- name: MarkOrphanSnowflakeRunsFailed :execrows
UPDATE ingestion_runs
SET status = 'failed',
    error_message = @error_message,
    finished_at = now()
WHERE source_type = 'snowflake'
  AND status = 'running'
  AND started_at < now() - interval '6 hours';

-- name: GetServiceLineageWatermarks :one
SELECT query_history_watermark, access_history_watermark
FROM services WHERE id = @id::uuid;

-- name: UpdateServiceQueryHistoryWatermark :execrows
UPDATE services
SET query_history_watermark = @watermark, updated_at = now()
WHERE id = @id::uuid;

-- name: UpdateServiceAccessHistoryWatermark :execrows
UPDATE services
SET access_history_watermark = @watermark, updated_at = now()
WHERE id = @id::uuid;
