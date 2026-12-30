-- Milestone 3: Snowflake Internal Marketplace (Data Products)

-- name: UpsertDataProduct :one
INSERT INTO data_products (
    service_id, source_system, global_name, listing_name, slug,
    title, subtitle, description, state, distribution,
    owner_name, approver_contact, support_contact, share_name,
    categories, business_needs, data_attributes, target_accounts, manifest,
    visibility, published_on, source_updated_at, last_seen_run_id, deleted_in_source_at
) VALUES (
    sqlc.narg(service_id)::uuid,
    @source_system::text,
    @global_name::text,
    @listing_name::text,
    @slug::text,
    @title::text,
    @subtitle::text,
    @description::text,
    @state::text,
    @distribution::text,
    sqlc.narg(owner_name)::text,
    sqlc.narg(approver_contact)::text,
    sqlc.narg(support_contact)::text,
    sqlc.narg(share_name)::text,
    @categories::text[],
    @business_needs::text[],
    @data_attributes::jsonb,
    @target_accounts::jsonb,
    @manifest::jsonb,
    @visibility::text,
    sqlc.narg(published_on)::timestamptz,
    sqlc.narg(source_updated_at)::timestamptz,
    @last_seen_run_id::text,
    NULL
)
ON CONFLICT (global_name) DO UPDATE SET
    service_id = COALESCE(EXCLUDED.service_id, data_products.service_id),
    source_system = EXCLUDED.source_system,
    listing_name = EXCLUDED.listing_name,
    title = EXCLUDED.title,
    subtitle = EXCLUDED.subtitle,
    description = EXCLUDED.description,
    state = EXCLUDED.state,
    distribution = EXCLUDED.distribution,
    owner_name = EXCLUDED.owner_name,
    approver_contact = EXCLUDED.approver_contact,
    support_contact = EXCLUDED.support_contact,
    share_name = EXCLUDED.share_name,
    categories = EXCLUDED.categories,
    business_needs = EXCLUDED.business_needs,
    data_attributes = EXCLUDED.data_attributes,
    target_accounts = EXCLUDED.target_accounts,
    manifest = EXCLUDED.manifest,
    visibility = EXCLUDED.visibility,
    published_on = COALESCE(EXCLUDED.published_on, data_products.published_on),
    source_updated_at = COALESCE(EXCLUDED.source_updated_at, data_products.source_updated_at),
    last_seen_run_id = EXCLUDED.last_seen_run_id,
    deleted_in_source_at = NULL,
    updated_at = now()
RETURNING id, slug, (xmax = 0) AS inserted;

-- name: UpdateDataProductDomainID :exec
UPDATE data_products
SET domain_id = sqlc.narg(domain_id)::uuid, updated_at = now()
WHERE id = @id::uuid;

-- name: MarkStaleDataProductsForService :execrows
UPDATE data_products
SET deleted_in_source_at = now(), updated_at = now()
WHERE service_id = @service_id::uuid
  AND deleted_in_source_at IS NULL
  AND COALESCE(last_seen_run_id, '') <> @run_id::text;

-- name: UpsertDataProductAsset :one
INSERT INTO data_product_assets (product_id, asset_id, asset_fqn, role, last_seen_run_id)
VALUES (@product_id::uuid, @asset_id::uuid, @asset_fqn::text, @role::text, @last_seen_run_id::text)
ON CONFLICT (product_id, asset_id) DO UPDATE SET
    asset_fqn = EXCLUDED.asset_fqn,
    role = EXCLUDED.role,
    last_seen_run_id = EXCLUDED.last_seen_run_id
RETURNING id;

-- name: DeleteStaleDataProductAssets :execrows
DELETE FROM data_product_assets
WHERE product_id = @product_id::uuid
  AND COALESCE(last_seen_run_id, '') <> @run_id::text;

-- name: DeriveDataProductDomain :one
SELECT ca.domain_id
FROM data_product_assets dpa
JOIN catalog_assets ca ON ca.id = dpa.asset_id
JOIN domains d ON d.id = ca.domain_id
WHERE dpa.product_id = @product_id::uuid
  AND ca.domain_id IS NOT NULL
GROUP BY ca.domain_id, d.slug
ORDER BY COUNT(*) DESC, d.slug ASC
LIMIT 1;

-- name: UpsertDataProductQuery :one
INSERT INTO data_product_queries (product_id, title, description, sql_text, source, sql_hash, display_order, last_seen_run_id)
VALUES (@product_id::uuid, @title::text, @description::text, @sql_text::text, @source::text, @sql_hash::text, @display_order::int, @last_seen_run_id::text)
ON CONFLICT (product_id, source, sql_hash) DO UPDATE SET
    title = EXCLUDED.title,
    description = EXCLUDED.description,
    sql_text = EXCLUDED.sql_text,
    display_order = EXCLUDED.display_order,
    last_seen_run_id = EXCLUDED.last_seen_run_id
RETURNING id;

-- name: DeleteStaleDataProductQueries :execrows
DELETE FROM data_product_queries
WHERE product_id = @product_id::uuid
  AND source = 'snowflake_listing'
  AND COALESCE(last_seen_run_id, '') <> @run_id::text;

-- name: ListMarketplaceProducts :many
WITH product_stats AS (
    SELECT
        dp.id AS product_id,
        GREATEST(
            COUNT(DISTINCT dpa.asset_id)::int,
            CASE
                WHEN jsonb_typeof(dp.manifest->'data_dictionary'->'featured'->'objects') = 'array'
                    THEN jsonb_array_length(dp.manifest->'data_dictionary'->'featured'->'objects')
                WHEN jsonb_typeof(dp.manifest->'data_dictionary'->'objects') = 'array'
                    THEN jsonb_array_length(dp.manifest->'data_dictionary'->'objects')
                ELSE 0
            END::int
        )::int AS asset_count,
        COALESCE(ROUND(AVG(best_dq.score_pct)::numeric, 2), 0)::float8 AS dq_overall_score_pct,
        (COUNT(best_dq.score_pct) > 0)::bool AS has_dq_score,
        CASE
            WHEN BOOL_OR(best_dq.status = 'error') THEN 'error'
            WHEN BOOL_OR(best_dq.status = 'fail') THEN 'fail'
            WHEN BOOL_OR(best_dq.status = 'warn') THEN 'warn'
            WHEN BOOL_OR(best_dq.status = 'pass') THEN 'pass'
            ELSE 'not_run'
        END::text AS dq_status
    FROM data_products dp
    LEFT JOIN data_product_assets dpa ON dpa.product_id = dp.id
    LEFT JOIN LATERAL (
        SELECT s.score_pct, s.status
        FROM dq_current_score s
        WHERE s.asset_id = dpa.asset_id
          AND lower(s.dimension) = 'overall'
        ORDER BY CASE s.source_system WHEN 'dbt' THEN 1 WHEN 'manual' THEN 2 ELSE 3 END
        LIMIT 1
    ) best_dq ON TRUE
    GROUP BY dp.id
)
SELECT
    dp.id, dp.service_id, dp.source_system, dp.global_name, dp.listing_name, dp.slug,
    dp.title, dp.subtitle, dp.state, dp.distribution, dp.owner_name,
    dp.domain_id, d.slug AS domain_slug, d.name AS domain_name,
    dp.categories, dp.visibility, dp.published_on, dp.source_updated_at,
    dp.deleted_in_source_at, dp.updated_at,
    ps.asset_count, ps.dq_overall_score_pct, ps.has_dq_score, ps.dq_status
FROM data_products dp
JOIN product_stats ps ON ps.product_id = dp.id
LEFT JOIN domains d ON d.id = dp.domain_id
WHERE (@include_stale::bool OR dp.deleted_in_source_at IS NULL)
  AND (
      (sqlc.narg(state)::text IS NOT NULL AND upper(dp.state) = upper(sqlc.narg(state)::text))
      OR (sqlc.narg(state)::text IS NULL AND (@include_non_published::bool OR upper(dp.state) = 'PUBLISHED'))
  )
  AND (
      dp.visibility IN ('public', 'internal')
      OR (@allow_all_domains::bool)
      OR (dp.domain_id IS NOT NULL AND dp.domain_id = ANY(@allowed_domain_ids::uuid[]))
  )
  AND (sqlc.narg(domain_slug)::text IS NULL OR lower(d.slug) = lower(sqlc.narg(domain_slug)::text))
  AND (sqlc.narg(visibility)::text IS NULL OR lower(dp.visibility) = lower(sqlc.narg(visibility)::text))
  AND (sqlc.narg(category)::text IS NULL OR sqlc.narg(category)::text = ANY(dp.categories))
  AND (sqlc.narg(dq_status)::text IS NULL OR ps.dq_status = lower(sqlc.narg(dq_status)::text))
  AND (sqlc.narg(source_system)::text IS NULL OR dp.source_system = lower(sqlc.narg(source_system)::text))
  AND (
      sqlc.narg(q)::text IS NULL
      OR dp.title ILIKE '%' || sqlc.narg(q)::text || '%'
      OR dp.subtitle ILIKE '%' || sqlc.narg(q)::text || '%'
      OR dp.description ILIKE '%' || sqlc.narg(q)::text || '%'
      OR dp.listing_name ILIKE '%' || sqlc.narg(q)::text || '%'
      OR dp.global_name ILIKE '%' || sqlc.narg(q)::text || '%'
  )
ORDER BY dp.published_on DESC NULLS LAST, dp.title ASC
LIMIT @lim::int OFFSET @off::int;

-- name: CountMarketplaceProducts :one
WITH product_stats AS (
    SELECT
        dp.id AS product_id,
        CASE
            WHEN BOOL_OR(best_dq.status = 'error') THEN 'error'
            WHEN BOOL_OR(best_dq.status = 'fail') THEN 'fail'
            WHEN BOOL_OR(best_dq.status = 'warn') THEN 'warn'
            WHEN BOOL_OR(best_dq.status = 'pass') THEN 'pass'
            ELSE 'not_run'
        END::text AS dq_status
    FROM data_products dp
    LEFT JOIN data_product_assets dpa ON dpa.product_id = dp.id
    LEFT JOIN LATERAL (
        SELECT s.status
        FROM dq_current_score s
        WHERE s.asset_id = dpa.asset_id
          AND lower(s.dimension) = 'overall'
        ORDER BY CASE s.source_system WHEN 'dbt' THEN 1 WHEN 'manual' THEN 2 ELSE 3 END
        LIMIT 1
    ) best_dq ON TRUE
    GROUP BY dp.id
)
SELECT COUNT(*)::bigint
FROM data_products dp
JOIN product_stats ps ON ps.product_id = dp.id
LEFT JOIN domains d ON d.id = dp.domain_id
WHERE (@include_stale::bool OR dp.deleted_in_source_at IS NULL)
  AND (
      (sqlc.narg(state)::text IS NOT NULL AND upper(dp.state) = upper(sqlc.narg(state)::text))
      OR (sqlc.narg(state)::text IS NULL AND (@include_non_published::bool OR upper(dp.state) = 'PUBLISHED'))
  )
  AND (
      dp.visibility IN ('public', 'internal')
      OR (@allow_all_domains::bool)
      OR (dp.domain_id IS NOT NULL AND dp.domain_id = ANY(@allowed_domain_ids::uuid[]))
  )
  AND (sqlc.narg(domain_slug)::text IS NULL OR lower(d.slug) = lower(sqlc.narg(domain_slug)::text))
  AND (sqlc.narg(visibility)::text IS NULL OR lower(dp.visibility) = lower(sqlc.narg(visibility)::text))
  AND (sqlc.narg(category)::text IS NULL OR sqlc.narg(category)::text = ANY(dp.categories))
  AND (sqlc.narg(dq_status)::text IS NULL OR ps.dq_status = lower(sqlc.narg(dq_status)::text))
  AND (sqlc.narg(source_system)::text IS NULL OR dp.source_system = lower(sqlc.narg(source_system)::text))
  AND (
      sqlc.narg(q)::text IS NULL
      OR dp.title ILIKE '%' || sqlc.narg(q)::text || '%'
      OR dp.subtitle ILIKE '%' || sqlc.narg(q)::text || '%'
      OR dp.description ILIKE '%' || sqlc.narg(q)::text || '%'
      OR dp.listing_name ILIKE '%' || sqlc.narg(q)::text || '%'
      OR dp.global_name ILIKE '%' || sqlc.narg(q)::text || '%'
  );

-- name: FindCatalogAssetIDByDbSchemaName :one
SELECT id, asset_key
FROM catalog_assets
WHERE lower(database_name) = lower(@database_name::text)
  AND lower(schema_name) = lower(@schema_name::text)
  AND lower(name) = lower(@name::text)
ORDER BY updated_at DESC
LIMIT 1;

-- name: GetMarketplaceProductBySlug :one
SELECT
    dp.id, dp.service_id, dp.source_system, dp.global_name, dp.listing_name, dp.slug,
    dp.title, dp.subtitle, dp.description, dp.state, dp.distribution,
    dp.owner_name, dp.approver_contact, dp.support_contact, dp.share_name,
    dp.domain_id, d.slug AS domain_slug, d.name AS domain_name,
    dp.categories, dp.business_needs, dp.data_attributes, dp.target_accounts, dp.manifest,
    dp.visibility, dp.published_on, dp.source_updated_at, dp.deleted_in_source_at,
    dp.created_at, dp.updated_at
FROM data_products dp
LEFT JOIN domains d ON d.id = dp.domain_id
WHERE lower(dp.slug) = lower(@slug::text)
LIMIT 1;

-- name: ListMarketplaceProductAssets :many
SELECT
    ca.id AS asset_id,
    ca.asset_key AS fqn,
    ca.name,
    ca.asset_type,
    ca.platform,
    ca.database_name,
    ca.schema_name,
    ca.domain_id,
    d.slug AS domain_slug,
    d.name AS domain_name,
    ca.description,
    dpa.role,
    ap.row_count,
    COALESCE(best_dq.score_pct, 0)::float8 AS dq_score_pct,
    (best_dq.score_pct IS NOT NULL)::bool AS has_dq_score,
    COALESCE(best_dq.status, 'not_run')::text AS dq_status
FROM data_product_assets dpa
JOIN catalog_assets ca ON ca.id = dpa.asset_id
LEFT JOIN domains d ON d.id = ca.domain_id
LEFT JOIN asset_profiles ap ON ap.asset_id = ca.id
LEFT JOIN LATERAL (
    SELECT s.score_pct, s.status
    FROM dq_current_score s
    WHERE s.asset_id = ca.id
      AND lower(s.dimension) = 'overall'
    ORDER BY CASE s.source_system WHEN 'dbt' THEN 1 WHEN 'manual' THEN 2 ELSE 3 END
    LIMIT 1
) best_dq ON TRUE
WHERE dpa.product_id = @product_id::uuid
ORDER BY CASE dpa.role WHEN 'primary' THEN 1 WHEN 'supporting' THEN 2 ELSE 3 END, ca.name ASC;

-- name: ListMarketplaceProductColumns :many
SELECT
    cc.asset_id,
    ca.asset_key AS asset_fqn,
    ca.name AS asset_name,
    cc.name AS column_name,
    cc.ordinal_position,
    cc.data_type,
    cc.description,
    cc.is_masked,
    (COALESCE(lower(cc.meta->>'is_primary_key'), 'false') = 'true')::bool AS is_primary_key
FROM data_product_assets dpa
JOIN catalog_assets ca ON ca.id = dpa.asset_id
JOIN catalog_columns cc ON cc.asset_id = ca.id
WHERE dpa.product_id = @product_id::uuid
ORDER BY ca.name ASC, cc.ordinal_position ASC NULLS LAST, cc.name ASC;

-- name: ListMarketplaceProductGlossaryLinks :many
SELECT
    l.asset_id,
    COALESCE(l.column_name, '') AS column_name,
    t.id AS term_id,
    t.slug AS term_slug,
    t.name AS term_name
FROM data_product_assets dpa
JOIN asset_glossary_links l ON l.asset_id = dpa.asset_id
JOIN business_glossary_terms t ON t.id = l.term_id
WHERE dpa.product_id = @product_id::uuid
  AND t.status = 'approved'
ORDER BY t.name ASC;

-- name: ListMarketplaceProductDqScores :many
SELECT
    s.asset_id,
    s.asset_fqn,
    ca.name AS asset_name,
    s.dimension,
    COALESCE(s.score_pct, 0)::float8 AS score_pct,
    (s.score_pct IS NOT NULL)::bool AS has_score,
    s.status,
    s.tests_total,
    s.tests_passed,
    s.tests_failed,
    s.tests_warned,
    s.tests_error,
    s.tests_skipped,
    s.tests_not_run,
    s.source_system,
    s.computed_at
FROM data_product_assets dpa
JOIN catalog_assets ca ON ca.id = dpa.asset_id
JOIN dq_current_score s ON s.asset_id = dpa.asset_id
WHERE dpa.product_id = @product_id::uuid
ORDER BY
    CASE WHEN lower(s.dimension) = 'overall' THEN 0 ELSE 1 END,
    lower(s.dimension) ASC,
    CASE s.source_system WHEN 'dbt' THEN 1 WHEN 'manual' THEN 2 ELSE 3 END,
    ca.name ASC;

-- name: ListMarketplaceProductQueries :many
SELECT
    q.id,
    NULL::uuid AS asset_id,
    ''::text AS asset_fqn,
    q.title,
    q.description,
    q.sql_text,
    q.source,
    0::int AS execution_count,
    q.display_order,
    q.created_at
FROM data_product_queries q
WHERE q.product_id = @product_id::uuid
UNION ALL
SELECT
    sq.id,
    sq.asset_id,
    ca.asset_key AS asset_fqn,
    sq.title,
    sq.description,
    sq.sql_text,
    sq.source,
    sq.execution_count,
    1000::int AS display_order,
    sq.created_at
FROM data_product_assets dpa
JOIN catalog_assets ca ON ca.id = dpa.asset_id
JOIN asset_sample_queries sq ON sq.asset_id = dpa.asset_id
WHERE dpa.product_id = @product_id::uuid
  AND sq.is_public = TRUE
ORDER BY display_order ASC, execution_count DESC, created_at DESC;
