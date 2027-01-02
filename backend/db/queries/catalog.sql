-- Fase 1A — Catalog ingestion + read queries.

-- name: GetDomainBySlug :one
SELECT id, slug, name, description, created_at FROM domains WHERE slug = $1;

-- name: GetActiveDomainBySlug :one
SELECT id, slug, name, description, created_at FROM domains WHERE slug = $1 AND is_active = TRUE;

-- name: InsertIngestionRun :one
INSERT INTO ingestion_runs (source_type, run_id, producer, status, summary, started_at)
VALUES (@source_type, @run_id, @producer, @status, @summary, now())
RETURNING id, source_type, run_id, producer, status, assets_upserted, edges_upserted, summary, started_at, finished_at;

-- name: GetIngestionRunForUpdate :one
SELECT id, source_type, run_id, producer, status, assets_upserted, edges_upserted, summary, started_at, finished_at,
       service_id, assets_enriched, assets_stale, warnings, error_message, column_edges_upserted
FROM ingestion_runs WHERE run_id = $1 FOR UPDATE;

-- name: UpdateIngestionRun :one
UPDATE ingestion_runs
SET status = @status,
    assets_upserted = @assets_upserted,
    edges_upserted = @edges_upserted,
    summary = @summary,
    finished_at = @finished_at
WHERE id = @id
RETURNING id, source_type, run_id, producer, status, assets_upserted, edges_upserted, summary, started_at, finished_at;

-- name: UpsertCatalogAsset :one
-- Non-destructive merge for dbt-owned attributes:
--   - description: EXCLUDED only wins when non-empty
--   - source_origin / tags: union
--   - meta: merged (and stub flag removed once a real asset arrives)
--   - domain_id: set once; a stub's default domain is overridden by the real asset
--   - owner_hint: existing wins unless empty
--   - latest_run_*: EXCLUDED wins when provided
INSERT INTO catalog_assets (
    asset_key, platform, service_name, service_id, database_name, schema_name, name, asset_type, domain_id, domain_source,
    description, source_origin, dbt_unique_id, materialization, package_name, tags, meta,
    owner_hint, latest_run_status, latest_run_duration_ms, latest_run_at
) VALUES (
    @asset_key, @platform, @service_name, @service_id, @database_name, @schema_name, @name, @asset_type, @domain_id, @domain_source,
    CASE WHEN 'description' = ANY(COALESCE(@manual_overrides::text[], '{}')) THEN '' ELSE @description::text END,
    @source_origin, @dbt_unique_id, @materialization, @package_name, @tags, @meta::jsonb,
    @owner_hint, @latest_run_status, @latest_run_duration_ms, @latest_run_at
)
ON CONFLICT (asset_key) DO UPDATE SET
    platform = COALESCE(NULLIF(catalog_assets.platform, ''), EXCLUDED.platform),
    service_name = CASE WHEN catalog_assets.service_name = '' OR catalog_assets.meta->>'stub' = 'true' THEN EXCLUDED.service_name ELSE catalog_assets.service_name END,
    service_id = COALESCE(EXCLUDED.service_id, catalog_assets.service_id),
    database_name = EXCLUDED.database_name,
    schema_name = EXCLUDED.schema_name,
    name = EXCLUDED.name,
    asset_type = CASE
        WHEN catalog_assets.meta->>'stub' = 'true' OR catalog_assets.asset_type = 'source' THEN EXCLUDED.asset_type
        ELSE catalog_assets.asset_type
    END,
    domain_id = CASE
        WHEN catalog_assets.domain_source = 'manual' THEN catalog_assets.domain_id
        WHEN catalog_assets.meta->>'stub' = 'true' AND EXCLUDED.domain_id IS NOT NULL THEN EXCLUDED.domain_id
        ELSE COALESCE(EXCLUDED.domain_id, catalog_assets.domain_id)
    END,
    domain_source = CASE
        WHEN catalog_assets.domain_source = 'manual' THEN catalog_assets.domain_source
        WHEN EXCLUDED.domain_id IS NOT NULL THEN EXCLUDED.domain_source
        ELSE catalog_assets.domain_source
    END,
    description = CASE
        WHEN 'description' = ANY(catalog_assets.manual_overrides) THEN catalog_assets.description
        ELSE COALESCE(NULLIF(EXCLUDED.description, ''), catalog_assets.description)
    END,
    source_origin = (
        SELECT COALESCE(array_agg(DISTINCT x ORDER BY x), '{}'::text[])
        FROM unnest(catalog_assets.source_origin || EXCLUDED.source_origin) AS x
    ),
    dbt_unique_id = COALESCE(NULLIF(EXCLUDED.dbt_unique_id, ''), catalog_assets.dbt_unique_id),
    materialization = COALESCE(NULLIF(EXCLUDED.materialization, ''), catalog_assets.materialization),
    package_name = COALESCE(NULLIF(EXCLUDED.package_name, ''), catalog_assets.package_name),
    tags = (
        SELECT COALESCE(array_agg(DISTINCT x ORDER BY x), '{}'::text[])
        FROM unnest(catalog_assets.tags || EXCLUDED.tags) AS x
    ),
    meta = merge_asset_meta(catalog_assets.meta, EXCLUDED.meta),
    owner_hint = COALESCE(catalog_assets.owner_hint, EXCLUDED.owner_hint),
    latest_run_status = COALESCE(EXCLUDED.latest_run_status, catalog_assets.latest_run_status),
    latest_run_duration_ms = COALESCE(EXCLUDED.latest_run_duration_ms, catalog_assets.latest_run_duration_ms),
    latest_run_at = COALESCE(EXCLUDED.latest_run_at, catalog_assets.latest_run_at),
    updated_at = now()
RETURNING id, (xmax = 0) AS inserted;

-- name: UpsertStubAsset :one
-- Placeholder for an upstream asset referenced by an edge before it is ingested.
INSERT INTO catalog_assets (
    asset_key, platform, service_name, database_name, schema_name, name, asset_type, domain_id,
    description, source_origin, meta
) VALUES (
    @asset_key, @platform, @service_name, @database_name, @schema_name, @name, 'source', @domain_id,
    '', @source_origin::text[], '{"stub": true}'::jsonb
)
ON CONFLICT (asset_key) DO UPDATE SET
    source_origin = (
        SELECT COALESCE(array_agg(DISTINCT x ORDER BY x), '{}'::text[])
        FROM unnest(catalog_assets.source_origin || EXCLUDED.source_origin) AS x
    ),
    meta = merge_asset_meta(catalog_assets.meta, EXCLUDED.meta),
    updated_at = now()
RETURNING id;

-- name: GetCatalogAssetIDByKey :one
SELECT id FROM catalog_assets WHERE lower(asset_key) = lower($1);

-- name: UpsertCatalogColumn :one
INSERT INTO catalog_columns (asset_id, name, ordinal_position, data_type, description, tags, meta)
VALUES (@asset_id, lower(@name), @ordinal_position, @data_type,
        CASE WHEN lower(@name) = ANY(COALESCE(@locked_columns::text[], '{}')) THEN '' ELSE @description::text END,
        @tags, @meta::jsonb)
ON CONFLICT (asset_id, name) DO UPDATE SET
    ordinal_position = COALESCE(EXCLUDED.ordinal_position, catalog_columns.ordinal_position),
    data_type = COALESCE(NULLIF(EXCLUDED.data_type, ''), catalog_columns.data_type),
    description = CASE
        WHEN lower(catalog_columns.name) = ANY(COALESCE(@locked_columns::text[], '{}')) THEN catalog_columns.description
        ELSE COALESCE(NULLIF(EXCLUDED.description, ''), catalog_columns.description)
    END,
    tags = (
        SELECT COALESCE(array_agg(DISTINCT x ORDER BY x), '{}'::text[])
        FROM unnest(catalog_columns.tags || EXCLUDED.tags) AS x
    ),
    meta = merge_asset_meta(catalog_columns.meta, EXCLUDED.meta),
    updated_at = now()
RETURNING id;

-- name: InsertLineageEdge :execrows
INSERT INTO lineage_edges (source_asset_id, target_asset_id, edge_source)
VALUES (@source_asset_id, @target_asset_id, @edge_source)
ON CONFLICT (source_asset_id, target_asset_id, edge_source) DO NOTHING;

-- ============================================================
-- Read queries — every query is scoped by readable domains:
--   include_all = true  -> global reader, sees all domains + domain_id NULL
--   include_all = false -> only assets whose domain_id = ANY(domain_ids)
-- ============================================================

-- name: ListCatalogAssets :many
SELECT a.id, a.asset_key, a.name, a.platform, a.service_name, a.database_name, a.schema_name, a.asset_type,
       a.domain_id, d.slug AS domain_slug, d.name AS domain_name, a.description, a.source_origin, a.tags,
       a.materialization, a.latest_run_status, a.latest_run_duration_ms, a.latest_run_at,
       (SELECT count(*) FROM catalog_columns c WHERE c.asset_id = a.id)::int AS column_count,
       a.certification_status, a.tier,
       (EXISTS(SELECT 1 FROM asset_classifications ac JOIN classifications cl ON cl.id = ac.classification_id WHERE ac.asset_id = a.id AND cl.code = 'pii') OR EXISTS(SELECT 1 FROM tag_assignments ta JOIN tags tg ON tg.id = ta.tag_id JOIN tag_groups gp ON gp.id = tg.group_id WHERE ta.asset_id = a.id AND gp.slug = 'pii'))::bool AS has_pii,
       COALESCE(a.owner_user_id, d.default_owner_user_id) AS owner_user_id,
       ou.display_name AS owner_name,
       CASE WHEN a.owner_user_id IS NOT NULL THEN 'asset' WHEN d.default_owner_user_id IS NOT NULL THEN 'domain' ELSE 'none' END AS owner_source,
       COALESCE(a.steward_user_id, d.default_steward_user_id) AS steward_user_id,
       su.display_name AS steward_name,
       CASE WHEN a.steward_user_id IS NOT NULL THEN 'asset' WHEN d.default_steward_user_id IS NOT NULL THEN 'domain' ELSE 'none' END AS steward_source,
       a.is_secure,
       (SELECT count(*) FROM asset_policies p WHERE p.asset_id = a.id)::int AS policy_count
FROM catalog_assets a
LEFT JOIN domains d ON d.id = a.domain_id
LEFT JOIN users ou ON ou.id = COALESCE(a.owner_user_id, d.default_owner_user_id)
LEFT JOIN users su ON su.id = COALESCE(a.steward_user_id, d.default_steward_user_id)
WHERE (sqlc.arg(include_all)::bool OR a.domain_id = ANY(sqlc.arg(domain_ids)::uuid[]))
  AND (sqlc.narg(q)::text IS NULL
       OR a.id IN (SELECT bm.id FROM catalog_assets bm WHERE bm.name ||| sqlc.narg(q)::text OR bm.description ||| sqlc.narg(q)::text OR bm.asset_key ||| sqlc.narg(q)::text)
       OR a.name ILIKE '%' || replace(sqlc.narg(q)::text, ' ', '%') || '%' OR a.asset_key ILIKE '%' || replace(sqlc.narg(q)::text, ' ', '%') || '%'
       OR a.description ILIKE '%' || replace(sqlc.narg(q)::text, ' ', '%') || '%'
       OR EXISTS (SELECT 1 FROM catalog_columns c WHERE c.asset_id = a.id AND (c.name ILIKE '%' || replace(sqlc.narg(q)::text, ' ', '%') || '%' OR c.description ILIKE '%' || replace(sqlc.narg(q)::text, ' ', '%') || '%'))
       OR EXISTS (SELECT 1 FROM unnest(a.tags) AS t WHERE t ILIKE '%' || replace(sqlc.narg(q)::text, ' ', '%') || '%'))
  AND (cardinality(sqlc.arg(domain_slugs)::text[]) = 0 OR lower(COALESCE(d.slug, '')) = ANY(sqlc.arg(domain_slugs)::text[]))
  AND (cardinality(sqlc.arg(asset_types)::text[]) = 0 OR lower(a.asset_type) = ANY(sqlc.arg(asset_types)::text[]))
  AND (cardinality(sqlc.arg(platforms)::text[]) = 0
       OR (cardinality(a.source_origin) > 0 AND EXISTS (SELECT 1 FROM unnest(a.source_origin) AS so WHERE lower(so) = ANY(sqlc.arg(platforms)::text[])))
       OR (cardinality(a.source_origin) = 0 AND lower(a.platform) = ANY(sqlc.arg(platforms)::text[])))
  AND (cardinality(sqlc.arg(services)::text[]) = 0 OR lower(a.service_name) = ANY(sqlc.arg(services)::text[]))
  AND (cardinality(sqlc.arg(database_names)::text[]) = 0 OR lower(a.database_name) = ANY(sqlc.arg(database_names)::text[]))
  AND (cardinality(sqlc.arg(schema_names)::text[]) = 0 OR lower(a.schema_name) = ANY(sqlc.arg(schema_names)::text[]))
  AND (cardinality(sqlc.arg(data_products)::text[]) = 0
       OR lower(COALESCE(a.meta->>'data_product', '')) = ANY(sqlc.arg(data_products)::text[])
       OR EXISTS (SELECT 1 FROM data_product_assets dpa JOIN data_products dp ON dp.id = dpa.product_id
                  WHERE dpa.asset_id = a.id AND (lower(dp.slug) = ANY(sqlc.arg(data_products)::text[]) OR lower(dp.title) = ANY(sqlc.arg(data_products)::text[]))))
  AND (cardinality(sqlc.arg(run_statuses)::text[]) = 0 OR lower(COALESCE(a.latest_run_status, '')) = ANY(sqlc.arg(run_statuses)::text[]))
  AND (cardinality(sqlc.arg(tags)::text[]) = 0
       OR EXISTS (SELECT 1 FROM unnest(a.tags) AS lt WHERE lower(lt) = ANY(sqlc.arg(tags)::text[]))
       OR EXISTS (SELECT 1 FROM tag_assignments ta JOIN tags t ON t.id = ta.tag_id
                  WHERE ta.asset_id = a.id AND (lower(t.fqn) = ANY(sqlc.arg(tags)::text[]) OR lower(t.slug) = ANY(sqlc.arg(tags)::text[]))))
  AND (cardinality(sqlc.arg(certifications)::text[]) = 0 OR lower(a.certification_status) = ANY(sqlc.arg(certifications)::text[]))
  AND (cardinality(sqlc.arg(tiers)::text[]) = 0 OR lower(COALESCE(a.tier, '')) = ANY(sqlc.arg(tiers)::text[]))
  AND (cardinality(sqlc.arg(owners)::text[]) = 0
       OR (COALESCE(a.owner_user_id, d.default_owner_user_id)::text = ANY(sqlc.arg(owners)::text[]))
       OR ('unassigned' = ANY(sqlc.arg(owners)::text[]) AND COALESCE(a.owner_user_id, d.default_owner_user_id) IS NULL))
  AND (cardinality(sqlc.arg(glossary_terms)::text[]) = 0
       OR EXISTS (SELECT 1 FROM asset_glossary_links agl JOIN business_glossary_terms gt ON gt.id = agl.term_id
                  WHERE agl.asset_id = a.id AND (lower(gt.slug) = ANY(sqlc.arg(glossary_terms)::text[]) OR gt.id::text = ANY(sqlc.arg(glossary_terms)::text[]))))
  AND (sqlc.narg(pii)::bool IS NULL OR (EXISTS (SELECT 1 FROM asset_classifications ac JOIN classifications cl ON cl.id = ac.classification_id WHERE ac.asset_id = a.id AND cl.code = 'pii') OR EXISTS (SELECT 1 FROM tag_assignments ta JOIN tags tg ON tg.id = ta.tag_id JOIN tag_groups gp ON gp.id = tg.group_id WHERE ta.asset_id = a.id AND gp.slug = 'pii')) = sqlc.narg(pii)::bool)
  AND (sqlc.narg(has_policy)::bool IS NULL OR (EXISTS (SELECT 1 FROM asset_policies p WHERE p.asset_id = a.id)) = sqlc.narg(has_policy)::bool)
  AND (cardinality(sqlc.arg(policy_kinds)::text[]) = 0 OR EXISTS (SELECT 1 FROM asset_policies p WHERE p.asset_id = a.id AND upper(p.policy_kind) = ANY(sqlc.arg(policy_kinds)::text[])))
  AND (sqlc.narg(is_secure)::bool IS NULL OR a.is_secure = sqlc.narg(is_secure)::bool)
ORDER BY
  CASE WHEN sqlc.arg(sort)::text = 'name' THEN a.name END ASC NULLS LAST,
  CASE WHEN sqlc.arg(sort)::text = 'updated_at' THEN a.updated_at END DESC NULLS LAST,
  CASE WHEN sqlc.arg(sort)::text = 'columns_desc' THEN (SELECT count(*) FROM catalog_columns c WHERE c.asset_id = a.id) END DESC NULLS LAST,
  a.asset_key ASC
LIMIT sqlc.arg(lim)::int OFFSET sqlc.arg(off)::int;

-- name: CountCatalogAssets :one
SELECT count(*)::int AS total
FROM catalog_assets a
LEFT JOIN domains d ON d.id = a.domain_id
WHERE (sqlc.arg(include_all)::bool OR a.domain_id = ANY(sqlc.arg(domain_ids)::uuid[]))
  AND (sqlc.narg(q)::text IS NULL
       OR a.id IN (SELECT bm.id FROM catalog_assets bm WHERE bm.name ||| sqlc.narg(q)::text OR bm.description ||| sqlc.narg(q)::text OR bm.asset_key ||| sqlc.narg(q)::text)
       OR a.name ILIKE '%' || replace(sqlc.narg(q)::text, ' ', '%') || '%' OR a.asset_key ILIKE '%' || replace(sqlc.narg(q)::text, ' ', '%') || '%'
       OR a.description ILIKE '%' || replace(sqlc.narg(q)::text, ' ', '%') || '%'
       OR EXISTS (SELECT 1 FROM catalog_columns c WHERE c.asset_id = a.id AND (c.name ILIKE '%' || replace(sqlc.narg(q)::text, ' ', '%') || '%' OR c.description ILIKE '%' || replace(sqlc.narg(q)::text, ' ', '%') || '%'))
       OR EXISTS (SELECT 1 FROM unnest(a.tags) AS t WHERE t ILIKE '%' || replace(sqlc.narg(q)::text, ' ', '%') || '%'))
  AND (cardinality(sqlc.arg(domain_slugs)::text[]) = 0 OR lower(COALESCE(d.slug, '')) = ANY(sqlc.arg(domain_slugs)::text[]))
  AND (cardinality(sqlc.arg(asset_types)::text[]) = 0 OR lower(a.asset_type) = ANY(sqlc.arg(asset_types)::text[]))
  AND (cardinality(sqlc.arg(platforms)::text[]) = 0
       OR (cardinality(a.source_origin) > 0 AND EXISTS (SELECT 1 FROM unnest(a.source_origin) AS so WHERE lower(so) = ANY(sqlc.arg(platforms)::text[])))
       OR (cardinality(a.source_origin) = 0 AND lower(a.platform) = ANY(sqlc.arg(platforms)::text[])))
  AND (cardinality(sqlc.arg(services)::text[]) = 0 OR lower(a.service_name) = ANY(sqlc.arg(services)::text[]))
  AND (cardinality(sqlc.arg(database_names)::text[]) = 0 OR lower(a.database_name) = ANY(sqlc.arg(database_names)::text[]))
  AND (cardinality(sqlc.arg(schema_names)::text[]) = 0 OR lower(a.schema_name) = ANY(sqlc.arg(schema_names)::text[]))
  AND (cardinality(sqlc.arg(data_products)::text[]) = 0
       OR lower(COALESCE(a.meta->>'data_product', '')) = ANY(sqlc.arg(data_products)::text[])
       OR EXISTS (SELECT 1 FROM data_product_assets dpa JOIN data_products dp ON dp.id = dpa.product_id
                  WHERE dpa.asset_id = a.id AND (lower(dp.slug) = ANY(sqlc.arg(data_products)::text[]) OR lower(dp.title) = ANY(sqlc.arg(data_products)::text[]))))
  AND (cardinality(sqlc.arg(run_statuses)::text[]) = 0 OR lower(COALESCE(a.latest_run_status, '')) = ANY(sqlc.arg(run_statuses)::text[]))
  AND (cardinality(sqlc.arg(tags)::text[]) = 0
       OR EXISTS (SELECT 1 FROM unnest(a.tags) AS lt WHERE lower(lt) = ANY(sqlc.arg(tags)::text[]))
       OR EXISTS (SELECT 1 FROM tag_assignments ta JOIN tags t ON t.id = ta.tag_id
                  WHERE ta.asset_id = a.id AND (lower(t.fqn) = ANY(sqlc.arg(tags)::text[]) OR lower(t.slug) = ANY(sqlc.arg(tags)::text[]))))
  AND (cardinality(sqlc.arg(certifications)::text[]) = 0 OR lower(a.certification_status) = ANY(sqlc.arg(certifications)::text[]))
  AND (cardinality(sqlc.arg(tiers)::text[]) = 0 OR lower(COALESCE(a.tier, '')) = ANY(sqlc.arg(tiers)::text[]))
  AND (cardinality(sqlc.arg(owners)::text[]) = 0
       OR (COALESCE(a.owner_user_id, d.default_owner_user_id)::text = ANY(sqlc.arg(owners)::text[]))
       OR ('unassigned' = ANY(sqlc.arg(owners)::text[]) AND COALESCE(a.owner_user_id, d.default_owner_user_id) IS NULL))
  AND (cardinality(sqlc.arg(glossary_terms)::text[]) = 0
       OR EXISTS (SELECT 1 FROM asset_glossary_links agl JOIN business_glossary_terms gt ON gt.id = agl.term_id
                  WHERE agl.asset_id = a.id AND (lower(gt.slug) = ANY(sqlc.arg(glossary_terms)::text[]) OR gt.id::text = ANY(sqlc.arg(glossary_terms)::text[]))))
  AND (sqlc.narg(pii)::bool IS NULL OR (EXISTS (SELECT 1 FROM asset_classifications ac JOIN classifications cl ON cl.id = ac.classification_id WHERE ac.asset_id = a.id AND cl.code = 'pii') OR EXISTS (SELECT 1 FROM tag_assignments ta JOIN tags tg ON tg.id = ta.tag_id JOIN tag_groups gp ON gp.id = tg.group_id WHERE ta.asset_id = a.id AND gp.slug = 'pii')) = sqlc.narg(pii)::bool)
  AND (sqlc.narg(has_policy)::bool IS NULL OR (EXISTS (SELECT 1 FROM asset_policies p WHERE p.asset_id = a.id)) = sqlc.narg(has_policy)::bool)
  AND (cardinality(sqlc.arg(policy_kinds)::text[]) = 0 OR EXISTS (SELECT 1 FROM asset_policies p WHERE p.asset_id = a.id AND upper(p.policy_kind) = ANY(sqlc.arg(policy_kinds)::text[])))
  AND (sqlc.narg(is_secure)::bool IS NULL OR a.is_secure = sqlc.narg(is_secure)::bool);

-- name: ListCatalogAssetsILike :many
-- Fallback when the ParadeDB BM25 index is unavailable.
SELECT a.id, a.asset_key, a.name, a.platform, a.service_name, a.database_name, a.schema_name, a.asset_type,
       a.domain_id, d.slug AS domain_slug, d.name AS domain_name, a.description, a.source_origin, a.tags,
       a.materialization, a.latest_run_status, a.latest_run_duration_ms, a.latest_run_at,
       (SELECT count(*) FROM catalog_columns c WHERE c.asset_id = a.id)::int AS column_count,
       a.certification_status, a.tier,
       (EXISTS(SELECT 1 FROM asset_classifications ac JOIN classifications cl ON cl.id = ac.classification_id WHERE ac.asset_id = a.id AND cl.code = 'pii') OR EXISTS(SELECT 1 FROM tag_assignments ta JOIN tags tg ON tg.id = ta.tag_id JOIN tag_groups gp ON gp.id = tg.group_id WHERE ta.asset_id = a.id AND gp.slug = 'pii'))::bool AS has_pii,
       COALESCE(a.owner_user_id, d.default_owner_user_id) AS owner_user_id,
       ou.display_name AS owner_name,
       CASE WHEN a.owner_user_id IS NOT NULL THEN 'asset' WHEN d.default_owner_user_id IS NOT NULL THEN 'domain' ELSE 'none' END AS owner_source,
       COALESCE(a.steward_user_id, d.default_steward_user_id) AS steward_user_id,
       su.display_name AS steward_name,
       CASE WHEN a.steward_user_id IS NOT NULL THEN 'asset' WHEN d.default_steward_user_id IS NOT NULL THEN 'domain' ELSE 'none' END AS steward_source,
       a.is_secure,
       (SELECT count(*) FROM asset_policies p WHERE p.asset_id = a.id)::int AS policy_count
FROM catalog_assets a
LEFT JOIN domains d ON d.id = a.domain_id
LEFT JOIN users ou ON ou.id = COALESCE(a.owner_user_id, d.default_owner_user_id)
LEFT JOIN users su ON su.id = COALESCE(a.steward_user_id, d.default_steward_user_id)
WHERE (sqlc.arg(include_all)::bool OR a.domain_id = ANY(sqlc.arg(domain_ids)::uuid[]))
  AND (sqlc.narg(q)::text IS NULL OR a.name ILIKE '%' || replace(sqlc.narg(q)::text, ' ', '%') || '%' OR a.description ILIKE '%' || replace(sqlc.narg(q)::text, ' ', '%') || '%' OR a.asset_key ILIKE '%' || replace(sqlc.narg(q)::text, ' ', '%') || '%'
       OR EXISTS (SELECT 1 FROM catalog_columns c WHERE c.asset_id = a.id AND (c.name ILIKE '%' || replace(sqlc.narg(q)::text, ' ', '%') || '%' OR c.description ILIKE '%' || replace(sqlc.narg(q)::text, ' ', '%') || '%'))
       OR EXISTS (SELECT 1 FROM unnest(a.tags) AS t WHERE t ILIKE '%' || replace(sqlc.narg(q)::text, ' ', '%') || '%'))
  AND (cardinality(sqlc.arg(domain_slugs)::text[]) = 0 OR lower(COALESCE(d.slug, '')) = ANY(sqlc.arg(domain_slugs)::text[]))
  AND (cardinality(sqlc.arg(asset_types)::text[]) = 0 OR lower(a.asset_type) = ANY(sqlc.arg(asset_types)::text[]))
  AND (cardinality(sqlc.arg(platforms)::text[]) = 0
       OR (cardinality(a.source_origin) > 0 AND EXISTS (SELECT 1 FROM unnest(a.source_origin) AS so WHERE lower(so) = ANY(sqlc.arg(platforms)::text[])))
       OR (cardinality(a.source_origin) = 0 AND lower(a.platform) = ANY(sqlc.arg(platforms)::text[])))
  AND (cardinality(sqlc.arg(services)::text[]) = 0 OR lower(a.service_name) = ANY(sqlc.arg(services)::text[]))
  AND (cardinality(sqlc.arg(database_names)::text[]) = 0 OR lower(a.database_name) = ANY(sqlc.arg(database_names)::text[]))
  AND (cardinality(sqlc.arg(schema_names)::text[]) = 0 OR lower(a.schema_name) = ANY(sqlc.arg(schema_names)::text[]))
  AND (cardinality(sqlc.arg(data_products)::text[]) = 0
       OR lower(COALESCE(a.meta->>'data_product', '')) = ANY(sqlc.arg(data_products)::text[])
       OR EXISTS (SELECT 1 FROM data_product_assets dpa JOIN data_products dp ON dp.id = dpa.product_id
                  WHERE dpa.asset_id = a.id AND (lower(dp.slug) = ANY(sqlc.arg(data_products)::text[]) OR lower(dp.title) = ANY(sqlc.arg(data_products)::text[]))))
  AND (cardinality(sqlc.arg(run_statuses)::text[]) = 0 OR lower(COALESCE(a.latest_run_status, '')) = ANY(sqlc.arg(run_statuses)::text[]))
  AND (cardinality(sqlc.arg(tags)::text[]) = 0
       OR EXISTS (SELECT 1 FROM unnest(a.tags) AS lt WHERE lower(lt) = ANY(sqlc.arg(tags)::text[]))
       OR EXISTS (SELECT 1 FROM tag_assignments ta JOIN tags t ON t.id = ta.tag_id
                  WHERE ta.asset_id = a.id AND (lower(t.fqn) = ANY(sqlc.arg(tags)::text[]) OR lower(t.slug) = ANY(sqlc.arg(tags)::text[]))))
  AND (cardinality(sqlc.arg(certifications)::text[]) = 0 OR lower(a.certification_status) = ANY(sqlc.arg(certifications)::text[]))
  AND (cardinality(sqlc.arg(tiers)::text[]) = 0 OR lower(COALESCE(a.tier, '')) = ANY(sqlc.arg(tiers)::text[]))
  AND (cardinality(sqlc.arg(owners)::text[]) = 0
       OR (COALESCE(a.owner_user_id, d.default_owner_user_id)::text = ANY(sqlc.arg(owners)::text[]))
       OR ('unassigned' = ANY(sqlc.arg(owners)::text[]) AND COALESCE(a.owner_user_id, d.default_owner_user_id) IS NULL))
  AND (cardinality(sqlc.arg(glossary_terms)::text[]) = 0
       OR EXISTS (SELECT 1 FROM asset_glossary_links agl JOIN business_glossary_terms gt ON gt.id = agl.term_id
                  WHERE agl.asset_id = a.id AND (lower(gt.slug) = ANY(sqlc.arg(glossary_terms)::text[]) OR gt.id::text = ANY(sqlc.arg(glossary_terms)::text[]))))
  AND (sqlc.narg(pii)::bool IS NULL OR (EXISTS (SELECT 1 FROM asset_classifications ac JOIN classifications cl ON cl.id = ac.classification_id WHERE ac.asset_id = a.id AND cl.code = 'pii') OR EXISTS (SELECT 1 FROM tag_assignments ta JOIN tags tg ON tg.id = ta.tag_id JOIN tag_groups gp ON gp.id = tg.group_id WHERE ta.asset_id = a.id AND gp.slug = 'pii')) = sqlc.narg(pii)::bool)
  AND (sqlc.narg(has_policy)::bool IS NULL OR (EXISTS (SELECT 1 FROM asset_policies p WHERE p.asset_id = a.id)) = sqlc.narg(has_policy)::bool)
  AND (cardinality(sqlc.arg(policy_kinds)::text[]) = 0 OR EXISTS (SELECT 1 FROM asset_policies p WHERE p.asset_id = a.id AND upper(p.policy_kind) = ANY(sqlc.arg(policy_kinds)::text[])))
  AND (sqlc.narg(is_secure)::bool IS NULL OR a.is_secure = sqlc.narg(is_secure)::bool)
ORDER BY
  CASE WHEN sqlc.arg(sort)::text = 'name' THEN a.name END ASC NULLS LAST,
  CASE WHEN sqlc.arg(sort)::text = 'updated_at' THEN a.updated_at END DESC NULLS LAST,
  CASE WHEN sqlc.arg(sort)::text = 'columns_desc' THEN (SELECT count(*) FROM catalog_columns c WHERE c.asset_id = a.id) END DESC NULLS LAST,
  a.asset_key ASC
LIMIT sqlc.arg(lim)::int OFFSET sqlc.arg(off)::int;

-- name: CountCatalogAssetsILike :one
SELECT count(*)::int AS total
FROM catalog_assets a
LEFT JOIN domains d ON d.id = a.domain_id
WHERE (sqlc.arg(include_all)::bool OR a.domain_id = ANY(sqlc.arg(domain_ids)::uuid[]))
  AND (sqlc.narg(q)::text IS NULL OR a.name ILIKE '%' || replace(sqlc.narg(q)::text, ' ', '%') || '%' OR a.description ILIKE '%' || replace(sqlc.narg(q)::text, ' ', '%') || '%' OR a.asset_key ILIKE '%' || replace(sqlc.narg(q)::text, ' ', '%') || '%'
       OR EXISTS (SELECT 1 FROM catalog_columns c WHERE c.asset_id = a.id AND (c.name ILIKE '%' || replace(sqlc.narg(q)::text, ' ', '%') || '%' OR c.description ILIKE '%' || replace(sqlc.narg(q)::text, ' ', '%') || '%'))
       OR EXISTS (SELECT 1 FROM unnest(a.tags) AS t WHERE t ILIKE '%' || replace(sqlc.narg(q)::text, ' ', '%') || '%'))
  AND (cardinality(sqlc.arg(domain_slugs)::text[]) = 0 OR lower(COALESCE(d.slug, '')) = ANY(sqlc.arg(domain_slugs)::text[]))
  AND (cardinality(sqlc.arg(asset_types)::text[]) = 0 OR lower(a.asset_type) = ANY(sqlc.arg(asset_types)::text[]))
  AND (cardinality(sqlc.arg(platforms)::text[]) = 0
       OR (cardinality(a.source_origin) > 0 AND EXISTS (SELECT 1 FROM unnest(a.source_origin) AS so WHERE lower(so) = ANY(sqlc.arg(platforms)::text[])))
       OR (cardinality(a.source_origin) = 0 AND lower(a.platform) = ANY(sqlc.arg(platforms)::text[])))
  AND (cardinality(sqlc.arg(services)::text[]) = 0 OR lower(a.service_name) = ANY(sqlc.arg(services)::text[]))
  AND (cardinality(sqlc.arg(database_names)::text[]) = 0 OR lower(a.database_name) = ANY(sqlc.arg(database_names)::text[]))
  AND (cardinality(sqlc.arg(schema_names)::text[]) = 0 OR lower(a.schema_name) = ANY(sqlc.arg(schema_names)::text[]))
  AND (cardinality(sqlc.arg(data_products)::text[]) = 0
       OR lower(COALESCE(a.meta->>'data_product', '')) = ANY(sqlc.arg(data_products)::text[])
       OR EXISTS (SELECT 1 FROM data_product_assets dpa JOIN data_products dp ON dp.id = dpa.product_id
                  WHERE dpa.asset_id = a.id AND (lower(dp.slug) = ANY(sqlc.arg(data_products)::text[]) OR lower(dp.title) = ANY(sqlc.arg(data_products)::text[]))))
  AND (cardinality(sqlc.arg(run_statuses)::text[]) = 0 OR lower(COALESCE(a.latest_run_status, '')) = ANY(sqlc.arg(run_statuses)::text[]))
  AND (cardinality(sqlc.arg(tags)::text[]) = 0
       OR EXISTS (SELECT 1 FROM unnest(a.tags) AS lt WHERE lower(lt) = ANY(sqlc.arg(tags)::text[]))
       OR EXISTS (SELECT 1 FROM tag_assignments ta JOIN tags t ON t.id = ta.tag_id
                  WHERE ta.asset_id = a.id AND (lower(t.fqn) = ANY(sqlc.arg(tags)::text[]) OR lower(t.slug) = ANY(sqlc.arg(tags)::text[]))))
  AND (cardinality(sqlc.arg(certifications)::text[]) = 0 OR lower(a.certification_status) = ANY(sqlc.arg(certifications)::text[]))
  AND (cardinality(sqlc.arg(tiers)::text[]) = 0 OR lower(COALESCE(a.tier, '')) = ANY(sqlc.arg(tiers)::text[]))
  AND (cardinality(sqlc.arg(owners)::text[]) = 0
       OR (COALESCE(a.owner_user_id, d.default_owner_user_id)::text = ANY(sqlc.arg(owners)::text[]))
       OR ('unassigned' = ANY(sqlc.arg(owners)::text[]) AND COALESCE(a.owner_user_id, d.default_owner_user_id) IS NULL))
  AND (cardinality(sqlc.arg(glossary_terms)::text[]) = 0
       OR EXISTS (SELECT 1 FROM asset_glossary_links agl JOIN business_glossary_terms gt ON gt.id = agl.term_id
                  WHERE agl.asset_id = a.id AND (lower(gt.slug) = ANY(sqlc.arg(glossary_terms)::text[]) OR gt.id::text = ANY(sqlc.arg(glossary_terms)::text[]))))
  AND (sqlc.narg(pii)::bool IS NULL OR (EXISTS (SELECT 1 FROM asset_classifications ac JOIN classifications cl ON cl.id = ac.classification_id WHERE ac.asset_id = a.id AND cl.code = 'pii') OR EXISTS (SELECT 1 FROM tag_assignments ta JOIN tags tg ON tg.id = ta.tag_id JOIN tag_groups gp ON gp.id = tg.group_id WHERE ta.asset_id = a.id AND gp.slug = 'pii')) = sqlc.narg(pii)::bool)
  AND (sqlc.narg(has_policy)::bool IS NULL OR (EXISTS (SELECT 1 FROM asset_policies p WHERE p.asset_id = a.id)) = sqlc.narg(has_policy)::bool)
  AND (cardinality(sqlc.arg(policy_kinds)::text[]) = 0 OR EXISTS (SELECT 1 FROM asset_policies p WHERE p.asset_id = a.id AND upper(p.policy_kind) = ANY(sqlc.arg(policy_kinds)::text[])))
  AND (sqlc.narg(is_secure)::bool IS NULL OR a.is_secure = sqlc.narg(is_secure)::bool);

-- name: GetCatalogAsset :one
SELECT a.id, a.asset_key, a.platform, a.service_name, a.database_name, a.schema_name, a.name, a.asset_type,
       a.domain_id, d.slug AS domain_slug, d.name AS domain_name, a.description, a.source_origin,
       a.dbt_unique_id, a.materialization, a.package_name, a.tags, a.meta, a.owner_hint,
       a.latest_run_status, a.latest_run_duration_ms, a.latest_run_at, a.created_at, a.updated_at,
       a.edit_version,
       a.owner_user_id AS explicit_owner_user_id,
       COALESCE(a.owner_user_id, d.default_owner_user_id) AS owner_user_id,
       ou.display_name AS owner_name,
       CASE WHEN a.owner_user_id IS NOT NULL THEN 'asset' WHEN d.default_owner_user_id IS NOT NULL THEN 'domain' ELSE 'none' END AS owner_source,
       a.steward_user_id AS explicit_steward_user_id,
       COALESCE(a.steward_user_id, d.default_steward_user_id) AS steward_user_id,
       su.display_name AS steward_name,
       CASE WHEN a.steward_user_id IS NOT NULL THEN 'asset' WHEN d.default_steward_user_id IS NOT NULL THEN 'domain' ELSE 'none' END AS steward_source,
       a.table_type, a.ddl, a.last_altered_at, a.deleted_in_source_at, a.manual_overrides, a.service_id,
       a.is_secure, a.snowflake_owner_role
FROM catalog_assets a
LEFT JOIN domains d ON d.id = a.domain_id
LEFT JOIN users ou ON ou.id = COALESCE(a.owner_user_id, d.default_owner_user_id)
LEFT JOIN users su ON su.id = COALESCE(a.steward_user_id, d.default_steward_user_id)
WHERE a.id = $1;

-- name: GetCatalogAssetByFQN :one
SELECT a.id, a.asset_key, a.platform, a.service_name, a.database_name, a.schema_name, a.name, a.asset_type,
       a.domain_id, d.slug AS domain_slug, d.name AS domain_name, a.description, a.source_origin,
       a.dbt_unique_id, a.materialization, a.package_name, a.tags, a.meta, a.owner_hint,
       a.latest_run_status, a.latest_run_duration_ms, a.latest_run_at, a.created_at, a.updated_at,
       a.edit_version,
       a.owner_user_id AS explicit_owner_user_id,
       COALESCE(a.owner_user_id, d.default_owner_user_id) AS owner_user_id,
       ou.display_name AS owner_name,
       CASE WHEN a.owner_user_id IS NOT NULL THEN 'asset' WHEN d.default_owner_user_id IS NOT NULL THEN 'domain' ELSE 'none' END AS owner_source,
       a.steward_user_id AS explicit_steward_user_id,
       COALESCE(a.steward_user_id, d.default_steward_user_id) AS steward_user_id,
       su.display_name AS steward_name,
       CASE WHEN a.steward_user_id IS NOT NULL THEN 'asset' WHEN d.default_steward_user_id IS NOT NULL THEN 'domain' ELSE 'none' END AS steward_source,
       a.table_type, a.ddl, a.last_altered_at, a.deleted_in_source_at, a.manual_overrides, a.service_id,
       a.is_secure, a.snowflake_owner_role
FROM catalog_assets a
LEFT JOIN domains d ON d.id = a.domain_id
LEFT JOIN users ou ON ou.id = COALESCE(a.owner_user_id, d.default_owner_user_id)
LEFT JOIN users su ON su.id = COALESCE(a.steward_user_id, d.default_steward_user_id)
WHERE lower(a.asset_key) = lower($1);

-- name: ListCatalogColumns :many
SELECT id, asset_id, name, ordinal_position, data_type, description, tags, meta,
       is_nullable, default_value, is_primary_key, is_foreign_key, foreign_key_ref, is_masked
FROM catalog_columns
WHERE asset_id = $1
ORDER BY ordinal_position ASC NULLS LAST, name ASC;

-- name: UpstreamLineage :many
WITH RECURSIVE up AS (
    SELECT e.source_asset_id AS asset_id, 1 AS level
    FROM lineage_edges e
    WHERE e.target_asset_id = sqlc.arg(asset_id)::uuid
    UNION
    SELECT e.source_asset_id, up.level + 1
    FROM lineage_edges e
    JOIN up ON e.target_asset_id = up.asset_id
    WHERE up.level < sqlc.arg(max_depth)::int
)
SELECT a.id, a.asset_key, a.name, a.asset_type, a.domain_id, d.slug AS domain_slug, d.name AS domain_name,
       MIN(up.level)::int AS level
FROM up
JOIN catalog_assets a ON a.id = up.asset_id
LEFT JOIN domains d ON d.id = a.domain_id
GROUP BY a.id, a.asset_key, a.name, a.asset_type, a.domain_id, d.slug, d.name
ORDER BY level ASC, a.asset_key ASC;

-- name: DownstreamLineage :many
WITH RECURSIVE down AS (
    SELECT e.target_asset_id AS asset_id, 1 AS level
    FROM lineage_edges e
    WHERE e.source_asset_id = sqlc.arg(asset_id)::uuid
    UNION
    SELECT e.target_asset_id, down.level + 1
    FROM lineage_edges e
    JOIN down ON e.source_asset_id = down.asset_id
    WHERE down.level < sqlc.arg(max_depth)::int
)
SELECT a.id, a.asset_key, a.name, a.asset_type, a.domain_id, d.slug AS domain_slug, d.name AS domain_name,
       MIN(down.level)::int AS level
FROM down
JOIN catalog_assets a ON a.id = down.asset_id
LEFT JOIN domains d ON d.id = a.domain_id
GROUP BY a.id, a.asset_key, a.name, a.asset_type, a.domain_id, d.slug, d.name
ORDER BY level ASC, a.asset_key ASC;

-- name: CatalogSummaryByType :many
SELECT a.asset_type, count(*)::int AS count
FROM catalog_assets a
WHERE (sqlc.arg(include_all)::bool OR a.domain_id = ANY(sqlc.arg(domain_ids)::uuid[]))
GROUP BY a.asset_type
ORDER BY a.asset_type ASC;

-- name: CatalogSummaryByDomain :many
SELECT d.id AS domain_id, d.slug, d.name, count(a.id)::int AS count
FROM domains d
LEFT JOIN catalog_assets a ON a.domain_id = d.id
WHERE (sqlc.arg(include_all)::bool OR d.id = ANY(sqlc.arg(domain_ids)::uuid[]))
GROUP BY d.id, d.slug, d.name
ORDER BY d.slug ASC;

-- name: GetLastIngestionRun :one
SELECT id, source_type, run_id, producer, status, assets_upserted, edges_upserted, summary, started_at, finished_at
FROM ingestion_runs
WHERE status IN ('completed', 'failed')
ORDER BY COALESCE(finished_at, started_at) DESC
LIMIT 1;

-- name: InsertLineageColumnEdge :execrows
INSERT INTO lineage_column_edges (from_asset_id, from_column, to_asset_id, to_column, edge_source, transform)
VALUES (@from_asset_id, @from_column, @to_asset_id, @to_column, @edge_source, @transform)
ON CONFLICT (from_asset_id, from_column, to_asset_id, to_column, edge_source) DO NOTHING;

-- name: ListLineageColumnEdgesInGraph :many
-- All column edges between the given asset ids (for the lineage explorer).
SELECT e.from_asset_id, e.from_column, e.to_asset_id, e.to_column, e.transform, e.edge_source
FROM lineage_column_edges e
WHERE e.from_asset_id = ANY(sqlc.arg(asset_ids)::uuid[])
  AND e.to_asset_id = ANY(sqlc.arg(asset_ids)::uuid[])
ORDER BY e.from_asset_id, e.from_column, e.to_asset_id, e.to_column;

-- name: ListLineageEdgesAmongAssets :many
SELECT e.source_asset_id, e.target_asset_id, e.edge_source
FROM lineage_edges e
WHERE e.source_asset_id = ANY(sqlc.arg(asset_ids)::uuid[])
  AND e.target_asset_id = ANY(sqlc.arg(asset_ids)::uuid[])
ORDER BY e.source_asset_id, e.target_asset_id;

-- name: ListCatalogColumnsForAssets :many
SELECT asset_id, name, ordinal_position, data_type
FROM catalog_columns
WHERE asset_id = ANY(sqlc.arg(asset_ids)::uuid[])
ORDER BY asset_id, ordinal_position ASC NULLS LAST, name ASC;

-- name: GetCatalogAssetEditVersion :one
SELECT id, asset_key, name, asset_type, domain_id, description, tags, tier, certification_status,
       owner_user_id, steward_user_id, edit_version
FROM catalog_assets WHERE id = $1 FOR UPDATE;

-- name: ImpactDownstreamAssets :many
WITH RECURSIVE down AS (
    SELECT e.target_asset_id AS asset_id, 1 AS level
    FROM lineage_edges e
    WHERE e.source_asset_id = sqlc.arg(asset_id)::uuid
    UNION
    SELECT e.target_asset_id, down.level + 1
    FROM lineage_edges e
    JOIN down ON e.source_asset_id = down.asset_id
    WHERE down.level < sqlc.arg(max_depth)::int
)
SELECT a.id, a.asset_key, a.name, a.asset_type, a.domain_id, d.slug AS domain_slug, d.name AS domain_name,
       MIN(down.level)::int AS level, a.certification_status,
       (EXISTS(SELECT 1 FROM asset_classifications ac JOIN classifications cl ON cl.id = ac.classification_id WHERE ac.asset_id = a.id AND cl.code = 'pii') OR EXISTS(SELECT 1 FROM tag_assignments ta JOIN tags tg ON tg.id = ta.tag_id JOIN tag_groups gp ON gp.id = tg.group_id WHERE ta.asset_id = a.id AND gp.slug = 'pii'))::bool AS has_pii
FROM down
JOIN catalog_assets a ON a.id = down.asset_id
LEFT JOIN domains d ON d.id = a.domain_id
GROUP BY a.id, a.asset_key, a.name, a.asset_type, a.domain_id, d.slug, d.name, a.certification_status
ORDER BY level ASC, a.asset_key ASC;

-- name: ImpactDownstreamColumnAssets :many
WITH RECURSIVE down AS (
    SELECT e.to_asset_id AS asset_id, e.to_column AS column_name, 1 AS level
    FROM lineage_column_edges e
    WHERE e.from_asset_id = sqlc.arg(asset_id)::uuid AND e.from_column = sqlc.arg(column_name)::text
    UNION
    SELECT e.to_asset_id, e.to_column, down.level + 1
    FROM lineage_column_edges e
    JOIN down ON e.from_asset_id = down.asset_id AND e.from_column = down.column_name
    WHERE down.level < sqlc.arg(max_depth)::int
)
SELECT a.id, a.asset_key, a.name, a.asset_type, a.domain_id, d.slug AS domain_slug,
       down.column_name, MIN(down.level)::int AS level, a.certification_status,
       EXISTS(SELECT 1 FROM asset_classifications ac JOIN classifications cl ON cl.id = ac.classification_id WHERE ac.asset_id = a.id AND ac.column_name = down.column_name AND cl.code = 'pii')::bool AS has_pii
FROM down
JOIN catalog_assets a ON a.id = down.asset_id
LEFT JOIN domains d ON d.id = a.domain_id
GROUP BY a.id, a.asset_key, a.name, a.asset_type, a.domain_id, d.slug, down.column_name, a.certification_status
ORDER BY level ASC, a.asset_key ASC;

-- name: UpstreamAssetIDs :many
WITH RECURSIVE up AS (
    SELECT e.source_asset_id AS asset_id
    FROM lineage_edges e
    WHERE e.target_asset_id = sqlc.arg(asset_id)::uuid
    UNION
    SELECT e.source_asset_id
    FROM lineage_edges e
    JOIN up ON e.target_asset_id = up.asset_id
)
SELECT DISTINCT asset_id FROM up;

-- name: UpstreamColumnPairs :many
WITH RECURSIVE up AS (
    SELECT e.from_asset_id AS asset_id, e.from_column AS column_name
    FROM lineage_column_edges e
    WHERE e.to_asset_id = sqlc.arg(asset_id)::uuid AND e.to_column = sqlc.arg(column_name)::text
    UNION
    SELECT e.from_asset_id, e.from_column
    FROM lineage_column_edges e
    JOIN up ON e.to_asset_id = up.asset_id AND e.to_column = up.column_name
)
SELECT DISTINCT asset_id, column_name FROM up;

-- name: ListManualClassificationsByAssets :many
SELECT c.asset_id, c.column_name, c.classification_id, cl.code, cl.severity
FROM asset_classifications c
JOIN classifications cl ON cl.id = c.classification_id
WHERE c.source = 'manual' AND cl.severity >= 2
  AND c.asset_id = ANY(sqlc.arg(asset_ids)::uuid[]);

-- name: UpsertAssetProfile :one
INSERT INTO asset_profiles (asset_id, row_count, size_bytes, column_stats, profiled_at)
VALUES (@asset_id, @row_count, @size_bytes, @column_stats, now())
ON CONFLICT (asset_id) DO UPDATE SET
    row_count = EXCLUDED.row_count,
    size_bytes = EXCLUDED.size_bytes,
    column_stats = EXCLUDED.column_stats,
    profiled_at = now()
RETURNING id, asset_id, row_count, size_bytes, column_stats, profiled_at;

-- name: UpsertQualityAssertion :one
INSERT INTO quality_assertions (
    asset_id, column_name, assertion_type, name, config, status, last_result, last_run_at, created_by,
    dimension, severity, blocking, threshold_pct, level, dbt_unique_id, attached_node, alias,
    original_file_path, fail_calc, warn_if, error_if, where_clause, raw_code, compiled_code, tags,
    failures, execution_time, message, source, kwargs, test_metadata, meta, timing
) VALUES (
    @asset_id, @column_name, @assertion_type, @name, @config, @status, @last_result, @last_run_at, @created_by,
    @dimension, @severity, @blocking, @threshold_pct, @level, @dbt_unique_id, @attached_node, @alias,
    @original_file_path, @fail_calc, @warn_if, @error_if, @where_clause, @raw_code, @compiled_code, @tags,
    @failures, @execution_time, @message, @source, @kwargs, @test_metadata, @meta, @timing
)
ON CONFLICT (asset_id, COALESCE(column_name, ''), assertion_type, name) DO UPDATE SET
    status = EXCLUDED.status,
    last_result = EXCLUDED.last_result,
    last_run_at = COALESCE(EXCLUDED.last_run_at, quality_assertions.last_run_at),
    config = CASE WHEN EXCLUDED.config <> '{}'::jsonb THEN quality_assertions.config || EXCLUDED.config ELSE quality_assertions.config END,
    dimension = COALESCE(NULLIF(EXCLUDED.dimension, ''), quality_assertions.dimension),
    severity = COALESCE(NULLIF(EXCLUDED.severity, ''), quality_assertions.severity),
    blocking = COALESCE(EXCLUDED.blocking, quality_assertions.blocking),
    threshold_pct = COALESCE(EXCLUDED.threshold_pct, quality_assertions.threshold_pct),
    level = COALESCE(NULLIF(EXCLUDED.level, ''), quality_assertions.level),
    dbt_unique_id = COALESCE(NULLIF(EXCLUDED.dbt_unique_id, ''), quality_assertions.dbt_unique_id),
    attached_node = COALESCE(NULLIF(EXCLUDED.attached_node, ''), quality_assertions.attached_node),
    alias = COALESCE(NULLIF(EXCLUDED.alias, ''), quality_assertions.alias),
    original_file_path = COALESCE(NULLIF(EXCLUDED.original_file_path, ''), quality_assertions.original_file_path),
    fail_calc = COALESCE(NULLIF(EXCLUDED.fail_calc, ''), quality_assertions.fail_calc),
    warn_if = COALESCE(NULLIF(EXCLUDED.warn_if, ''), quality_assertions.warn_if),
    error_if = COALESCE(NULLIF(EXCLUDED.error_if, ''), quality_assertions.error_if),
    where_clause = COALESCE(NULLIF(EXCLUDED.where_clause, ''), quality_assertions.where_clause),
    raw_code = COALESCE(NULLIF(EXCLUDED.raw_code, ''), quality_assertions.raw_code),
    compiled_code = COALESCE(NULLIF(EXCLUDED.compiled_code, ''), quality_assertions.compiled_code),
    tags = (
        SELECT COALESCE(array_agg(DISTINCT x ORDER BY x), '{}'::text[])
        FROM unnest(quality_assertions.tags || EXCLUDED.tags) AS x
    ),
    failures = COALESCE(EXCLUDED.failures, quality_assertions.failures),
    execution_time = COALESCE(EXCLUDED.execution_time, quality_assertions.execution_time),
    message = COALESCE(NULLIF(EXCLUDED.message, ''), quality_assertions.message),
    source = CASE WHEN EXCLUDED.source <> '' THEN EXCLUDED.source ELSE quality_assertions.source END,
    kwargs = CASE WHEN EXCLUDED.kwargs <> '{}'::jsonb THEN quality_assertions.kwargs || EXCLUDED.kwargs ELSE quality_assertions.kwargs END,
    test_metadata = CASE WHEN EXCLUDED.test_metadata <> '{}'::jsonb THEN excluded.test_metadata ELSE quality_assertions.test_metadata END,
    meta = CASE WHEN EXCLUDED.meta <> '{}'::jsonb THEN quality_assertions.meta || EXCLUDED.meta ELSE quality_assertions.meta END,
    timing = CASE WHEN EXCLUDED.timing <> '[]'::jsonb THEN EXCLUDED.timing ELSE quality_assertions.timing END,
    updated_at = now()
RETURNING id, asset_id, column_name, assertion_type, name, status, last_run_at;

-- name: ListQualityAssertions :many
SELECT q.id, q.asset_id, a.asset_key, a.name AS asset_name, a.domain_id, d.slug AS domain_slug,
       q.column_name, q.assertion_type, q.name, q.config, q.status, q.last_result, q.last_run_at, q.created_at,
       q.dimension, q.severity, q.blocking, q.threshold_pct, q.level, q.dbt_unique_id, q.attached_node, q.alias,
       q.original_file_path, q.fail_calc, q.warn_if, q.error_if, q.where_clause, q.raw_code, q.compiled_code,
       q.tags, q.failures, q.execution_time, q.message, q.source, q.kwargs, q.test_metadata, q.meta, q.timing
FROM quality_assertions q
JOIN catalog_assets a ON a.id = q.asset_id
LEFT JOIN domains d ON d.id = a.domain_id
WHERE (sqlc.arg(include_all)::bool OR a.domain_id = ANY(sqlc.arg(domain_ids)::uuid[]))
  AND (sqlc.narg(domain_slug)::text IS NULL OR d.slug = sqlc.narg(domain_slug)::text)
  AND (sqlc.narg(service)::text IS NULL OR a.service_name = sqlc.narg(service)::text)
  AND (sqlc.narg(status)::text IS NULL OR q.status = sqlc.narg(status)::text)
  AND (sqlc.narg(asset_id)::uuid IS NULL OR q.asset_id = sqlc.narg(asset_id)::uuid)
  AND (sqlc.narg(dimension)::text IS NULL OR q.dimension = sqlc.narg(dimension)::text)
  AND (sqlc.narg(severity)::text IS NULL OR q.severity = sqlc.narg(severity)::text)
  AND (sqlc.narg(blocking)::bool IS NULL OR q.blocking = sqlc.narg(blocking)::bool)
  AND (sqlc.narg(level)::text IS NULL OR q.level = sqlc.narg(level)::text)
  AND (sqlc.narg(q)::text IS NULL OR q.name ILIKE '%' || sqlc.narg(q)::text || '%' OR q.column_name ILIKE '%' || sqlc.narg(q)::text || '%' OR q.alias ILIKE '%' || sqlc.narg(q)::text || '%')
ORDER BY q.name ASC
LIMIT sqlc.arg(lim)::int OFFSET sqlc.arg(off)::int;

-- name: CountQualityAssertions :one
SELECT count(*)::int AS total
FROM quality_assertions q
JOIN catalog_assets a ON a.id = q.asset_id
LEFT JOIN domains d ON d.id = a.domain_id
WHERE (sqlc.arg(include_all)::bool OR a.domain_id = ANY(sqlc.arg(domain_ids)::uuid[]))
  AND (sqlc.narg(domain_slug)::text IS NULL OR d.slug = sqlc.narg(domain_slug)::text)
  AND (sqlc.narg(service)::text IS NULL OR a.service_name = sqlc.narg(service)::text)
  AND (sqlc.narg(status)::text IS NULL OR q.status = sqlc.narg(status)::text)
  AND (sqlc.narg(asset_id)::uuid IS NULL OR q.asset_id = sqlc.narg(asset_id)::uuid)
  AND (sqlc.narg(dimension)::text IS NULL OR q.dimension = sqlc.narg(dimension)::text)
  AND (sqlc.narg(severity)::text IS NULL OR q.severity = sqlc.narg(severity)::text)
  AND (sqlc.narg(blocking)::bool IS NULL OR q.blocking = sqlc.narg(blocking)::bool)
  AND (sqlc.narg(level)::text IS NULL OR q.level = sqlc.narg(level)::text)
  AND (sqlc.narg(q)::text IS NULL OR q.name ILIKE '%' || sqlc.narg(q)::text || '%' OR q.column_name ILIKE '%' || sqlc.narg(q)::text || '%' OR q.alias ILIKE '%' || sqlc.narg(q)::text || '%');

-- name: QualitySummary :many
-- All filters (except status) apply so score cards stay consistent with filters.
SELECT q.status, count(*)::int AS count
FROM quality_assertions q
JOIN catalog_assets a ON a.id = q.asset_id
LEFT JOIN domains d ON d.id = a.domain_id
WHERE (sqlc.arg(include_all)::bool OR a.domain_id = ANY(sqlc.arg(domain_ids)::uuid[]))
  AND (sqlc.narg(domain_slug)::text IS NULL OR d.slug = sqlc.narg(domain_slug)::text)
  AND (sqlc.narg(service)::text IS NULL OR a.service_name = sqlc.narg(service)::text)
  AND (sqlc.narg(status)::text IS NULL OR q.status = sqlc.narg(status)::text)
  AND (sqlc.narg(asset_id)::uuid IS NULL OR q.asset_id = sqlc.narg(asset_id)::uuid)
  AND (sqlc.narg(dimension)::text IS NULL OR q.dimension = sqlc.narg(dimension)::text)
  AND (sqlc.narg(severity)::text IS NULL OR q.severity = sqlc.narg(severity)::text)
  AND (sqlc.narg(blocking)::bool IS NULL OR q.blocking = sqlc.narg(blocking)::bool)
  AND (sqlc.narg(level)::text IS NULL OR q.level = sqlc.narg(level)::text)
  AND (sqlc.narg(q)::text IS NULL OR q.name ILIKE '%' || sqlc.narg(q)::text || '%' OR q.column_name ILIKE '%' || sqlc.narg(q)::text || '%' OR q.alias ILIKE '%' || sqlc.narg(q)::text || '%')
GROUP BY q.status;

-- name: QualitySummaryByDimension :many
SELECT COALESCE(q.dimension, 'unknown') AS dimension, count(*)::int AS count
FROM quality_assertions q
JOIN catalog_assets a ON a.id = q.asset_id
LEFT JOIN domains d ON d.id = a.domain_id
WHERE (sqlc.arg(include_all)::bool OR a.domain_id = ANY(sqlc.arg(domain_ids)::uuid[]))
  AND (sqlc.narg(domain_slug)::text IS NULL OR d.slug = sqlc.narg(domain_slug)::text)
  AND (sqlc.narg(service)::text IS NULL OR a.service_name = sqlc.narg(service)::text)
  AND (sqlc.narg(status)::text IS NULL OR q.status = sqlc.narg(status)::text)
  AND (sqlc.narg(asset_id)::uuid IS NULL OR q.asset_id = sqlc.narg(asset_id)::uuid)
  AND (sqlc.narg(dimension)::text IS NULL OR q.dimension = sqlc.narg(dimension)::text)
  AND (sqlc.narg(severity)::text IS NULL OR q.severity = sqlc.narg(severity)::text)
  AND (sqlc.narg(blocking)::bool IS NULL OR q.blocking = sqlc.narg(blocking)::bool)
  AND (sqlc.narg(level)::text IS NULL OR q.level = sqlc.narg(level)::text)
  AND (sqlc.narg(q)::text IS NULL OR q.name ILIKE '%' || sqlc.narg(q)::text || '%' OR q.column_name ILIKE '%' || sqlc.narg(q)::text || '%' OR q.alias ILIKE '%' || sqlc.narg(q)::text || '%')
GROUP BY 1
ORDER BY count DESC, dimension ASC;

-- name: QualityBlockingCount :one
SELECT count(*)::int AS total
FROM quality_assertions q
JOIN catalog_assets a ON a.id = q.asset_id
LEFT JOIN domains d ON d.id = a.domain_id
WHERE (sqlc.arg(include_all)::bool OR a.domain_id = ANY(sqlc.arg(domain_ids)::uuid[]))
  AND (sqlc.narg(domain_slug)::text IS NULL OR d.slug = sqlc.narg(domain_slug)::text)
  AND (sqlc.narg(service)::text IS NULL OR a.service_name = sqlc.narg(service)::text)
  AND (sqlc.narg(status)::text IS NULL OR q.status = sqlc.narg(status)::text)
  AND (sqlc.narg(asset_id)::uuid IS NULL OR q.asset_id = sqlc.narg(asset_id)::uuid)
  AND (sqlc.narg(dimension)::text IS NULL OR q.dimension = sqlc.narg(dimension)::text)
  AND (sqlc.narg(severity)::text IS NULL OR q.severity = sqlc.narg(severity)::text)
  AND (sqlc.narg(level)::text IS NULL OR q.level = sqlc.narg(level)::text)
  AND (sqlc.narg(q)::text IS NULL OR q.name ILIKE '%' || sqlc.narg(q)::text || '%' OR q.column_name ILIKE '%' || sqlc.narg(q)::text || '%' OR q.alias ILIKE '%' || sqlc.narg(q)::text || '%')
  AND q.blocking = TRUE;

-- name: ApplyAssetMetadataEdit :one
UPDATE catalog_assets
SET description = @description,
    tags = @tags,
    tier = @tier,
    certification_status = @certification_status,
    owner_user_id = @owner_user_id,
    steward_user_id = @steward_user_id,
    edit_version = edit_version + 1,
    updated_at = now()
WHERE id = @id
RETURNING id, edit_version;

-- name: UpdateColumnDescriptionTags :execrows
UPDATE catalog_columns
SET description = CASE WHEN @description::text <> '' THEN @description::text ELSE description END,
    tags = COALESCE(@tags::text[], tags),
    updated_at = now()
WHERE asset_id = @asset_id AND lower(name) = lower(@name);

-- name: DeletePropagatedClassification :execrows
DELETE FROM asset_classifications
WHERE asset_id = @asset_id AND COALESCE(column_name, '') = COALESCE(@column_name::text, '')
  AND classification_id = @classification_id AND source = 'propagated';

-- name: ListAssetFlagsForGraph :many
SELECT a.id, a.certification_status, a.tier,
       a.platform, a.source_origin, a.service_name, a.database_name, a.schema_name,
       (COALESCE((a.meta->>'stub')::boolean, false))::bool AS is_stub,
       (EXISTS(SELECT 1 FROM asset_classifications ac JOIN classifications cl ON cl.id = ac.classification_id WHERE ac.asset_id = a.id AND cl.code = 'pii') OR EXISTS(SELECT 1 FROM tag_assignments ta JOIN tags tg ON tg.id = ta.tag_id JOIN tag_groups gp ON gp.id = tg.group_id WHERE ta.asset_id = a.id AND gp.slug = 'pii'))::bool AS has_pii
FROM catalog_assets a
WHERE a.id = ANY(sqlc.arg(asset_ids)::uuid[]);

-- name: GetAssetProfile :one
SELECT p.id, p.asset_id, p.row_count, p.size_bytes, p.column_stats, p.profiled_at
FROM asset_profiles p
WHERE p.asset_id = $1;

-- name: MarkOwnerManual :execrows
UPDATE catalog_assets
SET meta = COALESCE(meta, '{}'::jsonb) || '{"governance":{"owner_manual":true,"owner_source":"manual"}}'::jsonb,
    updated_at = now()
WHERE id = @id::uuid;

-- name: ClearOwnerManual :execrows
UPDATE catalog_assets
SET meta = COALESCE(meta, '{}'::jsonb) - 'governance',
    updated_at = now()
WHERE id = @id::uuid;

-- ============================================================
-- Fase 4A — manual override locks & zero-data-loss helpers
-- ============================================================

-- name: AddManualOverride :execrows
UPDATE catalog_assets
SET manual_overrides = (
    SELECT array_agg(DISTINCT x ORDER BY x) FROM unnest(manual_overrides || @keys::text[]) AS x
), updated_at = now()
WHERE id = @id;

-- name: RemoveManualOverride :execrows
UPDATE catalog_assets
SET manual_overrides = array_remove(manual_overrides, @key::text), updated_at = now()
WHERE id = @id;

-- name: SyncDbtOwnerGuarded :execrows
UPDATE catalog_assets
SET owner_user_id = @owner_user_id::uuid,
    meta = COALESCE(meta, '{}'::jsonb) || '{"governance":{"owner_source":"dbt"}}'::jsonb,
    updated_at = now()
WHERE id = @asset_id::uuid
  AND COALESCE((meta->'governance'->>'owner_manual')::bool, FALSE) = FALSE
  AND NOT ('owner_user_id' = ANY(manual_overrides))
  AND COALESCE(meta->'governance'->>'owner_source', '') <> 'manual';

-- name: SyncDbtDomainGuarded :execrows
UPDATE catalog_assets
SET domain_id = @domain_id::uuid,
    domain_source = 'dbt',
    updated_at = now()
WHERE id = @asset_id::uuid
  AND domain_source <> 'manual'
  AND NOT ('domain_id' = ANY(manual_overrides));

-- Fase 4E — Fold query-history batches into the parent run without touching its status.
-- name: AddQueryHistoryRunCounters :execrows
UPDATE ingestion_runs
SET edges_upserted = edges_upserted + @edges_inc::int,
    column_edges_upserted = column_edges_upserted + @column_edges_inc::int,
    summary = jsonb_set(COALESCE(summary, '{}'::jsonb), '{query_history}', @query_history::jsonb, true)
WHERE run_id = @run_id;

-- ============================================================
-- Explore: Column-level search across RBAC-scoped catalog assets
-- ============================================================

-- name: SearchCatalogColumns :many
SELECT c.id, c.name AS column_name, c.data_type, c.description AS column_description,
       c.is_primary_key, c.is_foreign_key, c.is_masked,
       a.id AS asset_id, a.asset_key, a.name AS asset_name, a.asset_type, a.platform,
       a.service_name, a.database_name, a.schema_name,
       d.slug AS domain_slug, d.name AS domain_name,
       a.certification_status,
       ou.display_name AS owner_name
FROM catalog_columns c
JOIN catalog_assets a ON a.id = c.asset_id
LEFT JOIN domains d ON d.id = a.domain_id
LEFT JOIN users ou ON ou.id = COALESCE(a.owner_user_id, d.default_owner_user_id)
WHERE (sqlc.arg(include_all)::bool OR a.domain_id = ANY(sqlc.arg(domain_ids)::uuid[]))
  AND (sqlc.narg(q)::text IS NULL OR c.name ILIKE '%' || replace(sqlc.narg(q)::text, ' ', '%') || '%'
       OR c.description ILIKE '%' || replace(sqlc.narg(q)::text, ' ', '%') || '%'
       OR a.name ILIKE '%' || replace(sqlc.narg(q)::text, ' ', '%') || '%'
       OR a.asset_key ILIKE '%' || replace(sqlc.narg(q)::text, ' ', '%') || '%')
  AND (cardinality(sqlc.arg(domain_slugs)::text[]) = 0 OR lower(COALESCE(d.slug, '')) = ANY(sqlc.arg(domain_slugs)::text[]))
  AND (cardinality(sqlc.arg(platforms)::text[]) = 0
       OR (cardinality(a.source_origin) > 0 AND EXISTS (SELECT 1 FROM unnest(a.source_origin) AS so WHERE lower(so) = ANY(sqlc.arg(platforms)::text[])))
       OR (cardinality(a.source_origin) = 0 AND lower(a.platform) = ANY(sqlc.arg(platforms)::text[])))
  AND (cardinality(sqlc.arg(data_products)::text[]) = 0
       OR lower(COALESCE(a.meta->>'data_product', '')) = ANY(sqlc.arg(data_products)::text[])
       OR EXISTS (SELECT 1 FROM data_product_assets dpa JOIN data_products dp ON dp.id = dpa.product_id
                  WHERE dpa.asset_id = a.id AND (lower(dp.slug) = ANY(sqlc.arg(data_products)::text[]) OR lower(dp.title) = ANY(sqlc.arg(data_products)::text[]))))
  AND (cardinality(sqlc.arg(owners)::text[]) = 0
       OR COALESCE(a.owner_user_id, d.default_owner_user_id)::text = ANY(sqlc.arg(owners)::text[])
       OR ('unassigned' = ANY(sqlc.arg(owners)::text[]) AND COALESCE(a.owner_user_id, d.default_owner_user_id) IS NULL))
  AND (cardinality(sqlc.arg(certifications)::text[]) = 0 OR lower(a.certification_status) = ANY(sqlc.arg(certifications)::text[]))
  AND (cardinality(sqlc.arg(tags)::text[]) = 0
       OR EXISTS (SELECT 1 FROM tag_assignments ta JOIN tags t ON t.id = ta.tag_id
                  WHERE ta.asset_id = a.id AND (ta.column_name IS NULL OR lower(ta.column_name) = lower(c.name))
                    AND (lower(t.fqn) = ANY(sqlc.arg(tags)::text[]) OR lower(t.slug) = ANY(sqlc.arg(tags)::text[]))))
ORDER BY c.name ASC, a.asset_key ASC
LIMIT sqlc.arg(lim)::int OFFSET sqlc.arg(off)::int;

-- name: CountCatalogColumns :one
SELECT count(*)::int AS total
FROM catalog_columns c
JOIN catalog_assets a ON a.id = c.asset_id
LEFT JOIN domains d ON d.id = a.domain_id
WHERE (sqlc.arg(include_all)::bool OR a.domain_id = ANY(sqlc.arg(domain_ids)::uuid[]))
  AND (sqlc.narg(q)::text IS NULL OR c.name ILIKE '%' || replace(sqlc.narg(q)::text, ' ', '%') || '%'
       OR c.description ILIKE '%' || replace(sqlc.narg(q)::text, ' ', '%') || '%'
       OR a.name ILIKE '%' || replace(sqlc.narg(q)::text, ' ', '%') || '%'
       OR a.asset_key ILIKE '%' || replace(sqlc.narg(q)::text, ' ', '%') || '%')
  AND (cardinality(sqlc.arg(domain_slugs)::text[]) = 0 OR lower(COALESCE(d.slug, '')) = ANY(sqlc.arg(domain_slugs)::text[]))
  AND (cardinality(sqlc.arg(platforms)::text[]) = 0
       OR (cardinality(a.source_origin) > 0 AND EXISTS (SELECT 1 FROM unnest(a.source_origin) AS so WHERE lower(so) = ANY(sqlc.arg(platforms)::text[])))
       OR (cardinality(a.source_origin) = 0 AND lower(a.platform) = ANY(sqlc.arg(platforms)::text[])))
  AND (cardinality(sqlc.arg(data_products)::text[]) = 0
       OR lower(COALESCE(a.meta->>'data_product', '')) = ANY(sqlc.arg(data_products)::text[])
       OR EXISTS (SELECT 1 FROM data_product_assets dpa JOIN data_products dp ON dp.id = dpa.product_id
                  WHERE dpa.asset_id = a.id AND (lower(dp.slug) = ANY(sqlc.arg(data_products)::text[]) OR lower(dp.title) = ANY(sqlc.arg(data_products)::text[]))))
  AND (cardinality(sqlc.arg(owners)::text[]) = 0
       OR COALESCE(a.owner_user_id, d.default_owner_user_id)::text = ANY(sqlc.arg(owners)::text[])
       OR ('unassigned' = ANY(sqlc.arg(owners)::text[]) AND COALESCE(a.owner_user_id, d.default_owner_user_id) IS NULL))
  AND (cardinality(sqlc.arg(certifications)::text[]) = 0 OR lower(a.certification_status) = ANY(sqlc.arg(certifications)::text[]))
  AND (cardinality(sqlc.arg(tags)::text[]) = 0
       OR EXISTS (SELECT 1 FROM tag_assignments ta JOIN tags t ON t.id = ta.tag_id
                  WHERE ta.asset_id = a.id AND (ta.column_name IS NULL OR lower(ta.column_name) = lower(c.name))
                    AND (lower(t.fqn) = ANY(sqlc.arg(tags)::text[]) OR lower(t.slug) = ANY(sqlc.arg(tags)::text[]))));
