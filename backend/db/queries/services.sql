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
       (SELECT count(*) FROM ingestion_schedules sch WHERE sch.service_id = s.id AND sch.is_enabled = true)::int AS active_schedule_count,
       (SELECT min(sch.next_run_at) FROM ingestion_schedules sch WHERE sch.service_id = s.id AND sch.is_enabled = true AND sch.next_run_at IS NOT NULL)::timestamptz AS next_scheduled_run_at,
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
       (SELECT count(*) FROM catalog_assets a WHERE a.service_id = s.id)::int AS asset_count,
       (SELECT count(*) FROM ingestion_schedules sch WHERE sch.service_id = s.id AND sch.is_enabled = true)::int AS active_schedule_count,
       (SELECT min(sch.next_run_at) FROM ingestion_schedules sch WHERE sch.service_id = s.id AND sch.is_enabled = true AND sch.next_run_at IS NOT NULL)::timestamptz AS next_scheduled_run_at
FROM services s
LEFT JOIN services ts ON ts.id = s.target_service_id
WHERE s.id = $1;

-- name: GetServiceByName :one
SELECT id, name, display_name, platform, description, target_service_id, connection_config,
       is_enabled, last_tested_at, last_test_status, last_test_message, last_run_at,
       last_run_status, created_by, created_at, updated_at
FROM services WHERE name = lower(@name::text);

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
       r.schedule_id, sch.name AS schedule_name,
       r.uploaded_by, u.display_name AS uploaded_by_name,
       r.triggered_by, tu.display_name AS triggered_by_name,
       r.error_message, r.column_edges_upserted, count(*) OVER()::int AS total
FROM ingestion_runs r
LEFT JOIN services s ON s.id = r.service_id
LEFT JOIN ingestion_schedules sch ON sch.id = r.schedule_id
LEFT JOIN users u ON u.id = r.uploaded_by
LEFT JOIN users tu ON tu.id = r.triggered_by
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
-- When @security_only is true (follow-up policy/grant chunk), existing metadata
-- columns are left untouched and only last_seen_run_id/updated_at refresh.
INSERT INTO catalog_assets (
    asset_key, platform, service_name, service_id, database_name, schema_name, name,
    asset_type, table_type, domain_id, description, source_origin, meta,
    ddl, last_altered_at, deleted_in_source_at, last_seen_run_id,
    is_secure, snowflake_owner_role
) VALUES (
    @asset_key, @platform, @service_name, @service_id, @database_name, @schema_name, @name,
    @asset_type, @table_type, @domain_id,
    CASE WHEN 'description' = ANY(COALESCE(@manual_overrides::text[], '{}')) THEN '' ELSE @description::text END,
    ARRAY['snowflake']::text[], @meta::jsonb,
    NULLIF(@ddl::text, ''), @last_altered_at, NULL, @run_id,
    @is_secure::bool, NULLIF(@snowflake_owner_role::text, '')
)
ON CONFLICT (asset_key) DO UPDATE SET
    platform = COALESCE(NULLIF(catalog_assets.platform, ''), EXCLUDED.platform),
    service_name = CASE WHEN catalog_assets.service_name = '' THEN EXCLUDED.service_name ELSE catalog_assets.service_name END,
    service_id = COALESCE(EXCLUDED.service_id, catalog_assets.service_id),
    database_name = CASE WHEN @security_only::bool THEN catalog_assets.database_name ELSE EXCLUDED.database_name END,
    schema_name = CASE WHEN @security_only::bool THEN catalog_assets.schema_name ELSE EXCLUDED.schema_name END,
    name = CASE WHEN @security_only::bool THEN catalog_assets.name ELSE EXCLUDED.name END,
    table_type = CASE WHEN @security_only::bool THEN catalog_assets.table_type ELSE COALESCE(EXCLUDED.table_type, catalog_assets.table_type) END,
    asset_type = CASE
        WHEN @security_only::bool THEN catalog_assets.asset_type
        WHEN catalog_assets.meta->>'stub' = 'true' THEN EXCLUDED.asset_type
        WHEN EXCLUDED.asset_type = 'semantic_view' THEN 'semantic_view'
        ELSE catalog_assets.asset_type
    END,
    domain_id = COALESCE(catalog_assets.domain_id, EXCLUDED.domain_id),
    description = CASE
        WHEN @security_only::bool THEN catalog_assets.description
        WHEN 'description' = ANY(catalog_assets.manual_overrides) THEN catalog_assets.description
        WHEN COALESCE(catalog_assets.description, '') = '' THEN EXCLUDED.description
        ELSE catalog_assets.description
    END,
    source_origin = (
        SELECT COALESCE(array_agg(DISTINCT x ORDER BY x), '{}'::text[])
        FROM unnest(catalog_assets.source_origin || EXCLUDED.source_origin) AS x
    ),
    meta = CASE WHEN @security_only::bool THEN catalog_assets.meta ELSE merge_asset_meta(catalog_assets.meta, EXCLUDED.meta) END,
    ddl = CASE WHEN @security_only::bool THEN catalog_assets.ddl ELSE COALESCE(NULLIF(EXCLUDED.ddl, ''), catalog_assets.ddl) END,
    last_altered_at = CASE WHEN @security_only::bool THEN catalog_assets.last_altered_at ELSE COALESCE(EXCLUDED.last_altered_at, catalog_assets.last_altered_at) END,
    is_secure = CASE WHEN @security_only::bool THEN catalog_assets.is_secure ELSE EXCLUDED.is_secure END,
    snowflake_owner_role = COALESCE(NULLIF(EXCLUDED.snowflake_owner_role, ''), catalog_assets.snowflake_owner_role),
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

-- ============================================================
-- Snowflake object tags
-- ============================================================

-- name: EnsureSystemTagGroups :exec
INSERT INTO tag_groups (slug, name, description, mutually_exclusive, is_system, sort_order) VALUES
    ('sensitivity', 'Sensitivity', 'Data sensitivity classification (public, internal, confidential, restricted)', true, true, 10),
    ('pii', 'PII', 'Personally identifiable information markers', true, true, 20),
    ('dbt', 'dbt', 'Tags originating from dbt manifests', false, true, 30),
    ('general', 'General', 'Free-form and general purpose tags', false, true, 40),
    ('snowflake', 'Snowflake', 'Object tags ingested from Snowflake TAG_REFERENCES', false, true, 60),
    ('powerbi', 'Power BI', 'Endorsement and metadata tags ingested from Microsoft Power BI', false, true, 65)
ON CONFLICT (slug) DO NOTHING;

-- name: UpsertSnowflakeTag :one
INSERT INTO tags (group_id, slug, fqn, name, description, color_key, source)
SELECT g.id, @slug, 'snowflake.' || @slug, @name, @description, 'sky', 'snowflake'
FROM tag_groups g WHERE g.slug = 'snowflake'
ON CONFLICT (fqn) DO UPDATE SET name = EXCLUDED.name, description = EXCLUDED.description
RETURNING id, group_id, slug, fqn, name, description, color_key, source;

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
       s.connection_config, s.name AS service_name, s.platform, s.is_enabled, s.secrets_enc,
       ts.name AS target_service_name
FROM ingestion_runs r
JOIN services s ON s.id = r.service_id
LEFT JOIN services ts ON ts.id = s.target_service_id
WHERE r.run_id = $1;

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

-- ============================================================
-- Milestone 0 — Policies Applied, Grants & Masked Column Flags
-- ============================================================

-- name: UpsertAssetPolicy :execrows
INSERT INTO asset_policies (
    asset_id, policy_name, policy_db, policy_schema, policy_fqn, policy_kind,
    ref_column_name, ref_arg_column_names, tag_db, tag_schema, tag_name, tag_value,
    policy_status, body_excerpt, source, last_seen_run_id
) VALUES (
    @asset_id, @policy_name, @policy_db, @policy_schema, lower(@policy_fqn::text), upper(@policy_kind::text),
    NULLIF(lower(COALESCE(@ref_column_name::text, '')), ''),
    COALESCE(@ref_arg_column_names::text[], '{}'::text[]),
    NULLIF(@tag_db::text, ''), NULLIF(@tag_schema::text, ''), NULLIF(@tag_name::text, ''), NULLIF(@tag_value::text, ''),
    COALESCE(NULLIF(@policy_status::text, ''), 'ACTIVE'),
    NULLIF(@body_excerpt::text, ''),
    COALESCE(NULLIF(@source::text, ''), 'snowflake'),
    @last_seen_run_id
)
ON CONFLICT (asset_id, lower(policy_fqn), upper(policy_kind), COALESCE(lower(ref_column_name), '')) DO UPDATE SET
    policy_name = EXCLUDED.policy_name,
    policy_db = EXCLUDED.policy_db,
    policy_schema = EXCLUDED.policy_schema,
    ref_arg_column_names = EXCLUDED.ref_arg_column_names,
    tag_db = EXCLUDED.tag_db,
    tag_schema = EXCLUDED.tag_schema,
    tag_name = EXCLUDED.tag_name,
    tag_value = EXCLUDED.tag_value,
    policy_status = EXCLUDED.policy_status,
    body_excerpt = COALESCE(EXCLUDED.body_excerpt, asset_policies.body_excerpt),
    last_seen_run_id = EXCLUDED.last_seen_run_id,
    updated_at = now();

-- name: DeleteStaleAssetPolicies :execrows
DELETE FROM asset_policies
WHERE asset_id = @asset_id::uuid
  AND (last_seen_run_id IS NULL OR last_seen_run_id <> @run_id::text);

-- name: ListAssetPoliciesByAssetID :many
SELECT id, asset_id, policy_name, policy_db, policy_schema, policy_fqn, policy_kind,
       ref_column_name, ref_arg_column_names, tag_db, tag_schema, tag_name, tag_value,
       policy_status, body_excerpt, source, last_seen_run_id, created_at, updated_at
FROM asset_policies
WHERE asset_id = $1
ORDER BY policy_kind ASC, ref_column_name ASC NULLS FIRST, policy_fqn ASC;

-- name: ResetColumnMaskedFlagsForAsset :execrows
UPDATE catalog_columns
SET is_masked = false
WHERE asset_id = @asset_id::uuid AND is_masked = true;

-- name: MarkMaskedColumnsForAsset :execrows
UPDATE catalog_columns
SET is_masked = true
WHERE asset_id = @asset_id::uuid
  AND lower(name) IN (
      SELECT lower(ref_column_name)
      FROM asset_policies
      WHERE asset_id = @asset_id::uuid
        AND upper(policy_kind) = 'MASKING_POLICY'
        AND ref_column_name IS NOT NULL
  );

-- name: UpsertAssetGrant :execrows
INSERT INTO asset_grants (
    asset_id, grantee_name, grantee_type, privilege, grant_option, granted_by, last_seen_run_id
) VALUES (
    @asset_id, upper(@grantee_name::text), COALESCE(NULLIF(upper(@grantee_type::text), ''), 'ROLE'),
    upper(@privilege::text), @grant_option::bool, NULLIF(@granted_by::text, ''), @last_seen_run_id
)
ON CONFLICT (asset_id, upper(grantee_name), upper(grantee_type), upper(privilege)) DO UPDATE SET
    grant_option = EXCLUDED.grant_option,
    granted_by = COALESCE(EXCLUDED.granted_by, asset_grants.granted_by),
    last_seen_run_id = EXCLUDED.last_seen_run_id,
    updated_at = now();

-- name: DeleteStaleAssetGrants :execrows
DELETE FROM asset_grants
WHERE asset_id = @asset_id::uuid
  AND (last_seen_run_id IS NULL OR last_seen_run_id <> @run_id::text);

-- name: ListAssetGrantsByAssetID :many
SELECT id, asset_id, grantee_name, grantee_type, privilege, grant_option, granted_by,
       last_seen_run_id, created_at, updated_at
FROM asset_grants
WHERE asset_id = $1
ORDER BY grantee_name ASC, privilege ASC;

-- name: CountAssetGrantsByAssetID :one
SELECT count(*)::int AS total FROM asset_grants WHERE asset_id = $1;

-- name: ListSeenAssetIDsForServiceRun :many
SELECT id
FROM catalog_assets
WHERE service_id = @service_id::uuid
  AND last_seen_run_id = @run_id::text;

-- ============================================================
-- Power BI asset upsert, stub & tags
-- ============================================================

-- name: UpsertPowerbiAsset :one
INSERT INTO catalog_assets (
    asset_key, platform, service_name, service_id, database_name, schema_name, name,
    asset_type, table_type, domain_id, description, source_origin, meta,
    ddl, last_altered_at, deleted_in_source_at, last_seen_run_id
) VALUES (
    @asset_key, 'powerbi', @service_name, @service_id, @database_name, @schema_name, @name,
    @asset_type, @table_type, @domain_id,
    CASE WHEN 'description' = ANY(COALESCE(@manual_overrides::text[], '{}')) THEN '' ELSE @description::text END,
    ARRAY['powerbi']::text[], @meta::jsonb,
    NULLIF(@ddl::text, ''), @last_altered_at, NULL, @run_id
)
ON CONFLICT (asset_key) DO UPDATE SET
    platform = 'powerbi',
    service_name = CASE WHEN catalog_assets.service_name = '' THEN EXCLUDED.service_name ELSE catalog_assets.service_name END,
    service_id = COALESCE(EXCLUDED.service_id, catalog_assets.service_id),
    database_name = EXCLUDED.database_name,
    schema_name = EXCLUDED.schema_name,
    name = EXCLUDED.name,
    table_type = COALESCE(EXCLUDED.table_type, catalog_assets.table_type),
    asset_type = EXCLUDED.asset_type,
    domain_id = COALESCE(catalog_assets.domain_id, EXCLUDED.domain_id),
    description = CASE
        WHEN 'description' = ANY(catalog_assets.manual_overrides) THEN catalog_assets.description
        WHEN COALESCE(EXCLUDED.description, '') <> '' THEN EXCLUDED.description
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

-- name: UpsertPowerbiStubAsset :one
INSERT INTO catalog_assets (
    asset_key, platform, service_name, service_id, database_name, schema_name, name,
    asset_type, domain_id, description, source_origin, meta, last_seen_run_id
) VALUES (
    @asset_key, @platform, @service_name, @service_id, @database_name, @schema_name, @name,
    @asset_type, @domain_id, '', ARRAY['powerbi']::text[], @meta::jsonb, @run_id
)
ON CONFLICT (asset_key) DO UPDATE SET
    source_origin = (
        SELECT COALESCE(array_agg(DISTINCT x ORDER BY x), '{}'::text[])
        FROM unnest(catalog_assets.source_origin || EXCLUDED.source_origin) AS x
    ),
    meta = merge_asset_meta(catalog_assets.meta, EXCLUDED.meta),
    updated_at = now()
RETURNING id;

-- name: UpsertPowerbiTag :one
INSERT INTO tags (group_id, slug, fqn, name, description, color_key, source)
SELECT g.id, @slug, 'powerbi.' || @slug, @name, @description, 'amber', 'powerbi'
FROM tag_groups g WHERE g.slug = 'powerbi'
ON CONFLICT (fqn) DO UPDATE SET name = EXCLUDED.name, description = EXCLUDED.description
RETURNING id, group_id, slug, fqn, name, description, color_key, source;

-- name: DeletePowerbiTagAssignmentsForAsset :execrows
DELETE FROM tag_assignments ta
USING tags t, tag_groups g
WHERE ta.tag_id = t.id
  AND t.group_id = g.id
  AND g.slug = 'powerbi'
  AND ta.asset_id = @asset_id
  AND ta.source = 'powerbi';
