-- Milestone 2 — Materialized DQ_CURRENT_SCORE queries.

-- name: UpsertDqCurrentScore :execrows
INSERT INTO dq_current_score (
    asset_id, asset_fqn, data_product_code, dimension, score_pct, status,
    tests_total, tests_passed, tests_failed, tests_warned, tests_error, tests_skipped, tests_not_run,
    run_id, source_system, computed_at, synced_at
) VALUES (
    @asset_id, lower(@asset_fqn::text), NULLIF(@data_product_code::text, ''), lower(@dimension::text),
    @score_pct, @status,
    @tests_total::int, @tests_passed::int, @tests_failed::int, @tests_warned::int,
    @tests_error::int, @tests_skipped::int, @tests_not_run::int,
    NULLIF(@run_id::text, ''), @source_system, COALESCE(sqlc.narg(computed_at)::timestamptz, now()), now()
)
ON CONFLICT (asset_id, lower(dimension), source_system) DO UPDATE SET
    asset_fqn = EXCLUDED.asset_fqn,
    data_product_code = COALESCE(EXCLUDED.data_product_code, dq_current_score.data_product_code),
    score_pct = EXCLUDED.score_pct,
    status = EXCLUDED.status,
    tests_total = EXCLUDED.tests_total,
    tests_passed = EXCLUDED.tests_passed,
    tests_failed = EXCLUDED.tests_failed,
    tests_warned = EXCLUDED.tests_warned,
    tests_error = EXCLUDED.tests_error,
    tests_skipped = EXCLUDED.tests_skipped,
    tests_not_run = EXCLUDED.tests_not_run,
    run_id = COALESCE(EXCLUDED.run_id, dq_current_score.run_id),
    computed_at = EXCLUDED.computed_at,
    synced_at = now();

-- name: DeleteStaleDqCurrentScoreDimensions :execrows
DELETE FROM dq_current_score
WHERE asset_id = @asset_id::uuid
  AND source_system = @source_system::text
  AND NOT (lower(dimension) = ANY(@active_dims::text[]));

-- name: DeleteAllDqCurrentScoresForAssetSource :execrows
DELETE FROM dq_current_score
WHERE asset_id = @asset_id::uuid
  AND source_system = @source_system::text;

-- name: ListQualityAssertionAggregatesForAssets :many
SELECT
    qa.asset_id,
    lower(a.asset_key)::text AS asset_fqn,
    COALESCE(NULLIF(trim(COALESCE(a.meta->>'data_product', a.meta->'dbt'->'meta'->>'data_product', '')), ''), '')::text AS data_product_code,
    lower(COALESCE(NULLIF(trim(qa.dimension), ''), 'general'))::text AS dimension,
    COUNT(*)::int AS tests_total,
    COUNT(*) FILTER (WHERE lower(qa.status) = 'pass')::int AS tests_passed,
    COUNT(*) FILTER (WHERE lower(qa.status) = 'fail')::int AS tests_failed,
    COUNT(*) FILTER (WHERE lower(qa.status) = 'warn')::int AS tests_warned,
    COUNT(*) FILTER (WHERE lower(qa.status) = 'error')::int AS tests_error,
    COUNT(*) FILTER (WHERE lower(qa.status) = 'skipped')::int AS tests_skipped,
    COUNT(*) FILTER (WHERE lower(qa.status) IN ('not_run', 'unknown') OR lower(qa.status) NOT IN ('pass','fail','warn','error','skipped'))::int AS tests_not_run,
    COALESCE(MAX(qa.last_run_at), MAX(qa.updated_at), now())::timestamptz AS computed_at
FROM quality_assertions qa
JOIN catalog_assets a ON a.id = qa.asset_id
WHERE qa.asset_id = ANY(sqlc.arg(asset_ids)::uuid[])
  AND (
      CASE WHEN COALESCE(NULLIF(lower(qa.source), ''), 'dbt') = 'manual' THEN 'manual' ELSE 'dbt' END
  ) = sqlc.arg(source_system)::text
GROUP BY qa.asset_id, a.asset_key, a.meta, lower(COALESCE(NULLIF(trim(qa.dimension), ''), 'general'))
ORDER BY qa.asset_id, dimension ASC;

-- name: ListDqCurrentScores :many
SELECT
    s.id, s.asset_id, s.asset_fqn, a.name AS asset_name, a.service_name,
    a.domain_id, d.slug AS domain_slug, d.name AS domain_name,
    s.data_product_code, s.dimension,
    s.score_pct::float8 AS score_pct, (s.score_pct IS NOT NULL)::bool AS has_score,
    s.status, s.tests_total, s.tests_passed, s.tests_failed, s.tests_warned,
    s.tests_error, s.tests_skipped, s.tests_not_run,
    s.run_id, s.source_system, s.computed_at, s.synced_at
FROM dq_current_score s
JOIN catalog_assets a ON a.id = s.asset_id
LEFT JOIN domains d ON d.id = a.domain_id
WHERE (sqlc.arg(include_all)::bool OR a.domain_id = ANY(sqlc.arg(domain_ids)::uuid[]))
  AND (sqlc.narg(domain_slug)::text IS NULL OR d.slug = sqlc.narg(domain_slug)::text)
  AND (sqlc.narg(service)::text IS NULL OR a.service_name = sqlc.narg(service)::text)
  AND (sqlc.narg(asset_id)::uuid IS NULL OR s.asset_id = sqlc.narg(asset_id)::uuid)
  AND (sqlc.narg(fqn)::text IS NULL OR lower(s.asset_fqn) = lower(sqlc.narg(fqn)::text))
  AND (sqlc.narg(data_product_code)::text IS NULL OR lower(s.data_product_code) = lower(sqlc.narg(data_product_code)::text))
  AND (sqlc.narg(dimension)::text IS NULL OR lower(s.dimension) = lower(sqlc.narg(dimension)::text))
  AND (sqlc.narg(status)::text IS NULL OR s.status = sqlc.narg(status)::text)
  AND (sqlc.narg(source_system)::text IS NULL OR s.source_system = sqlc.narg(source_system)::text)
  AND (sqlc.narg(q)::text IS NULL OR a.name ILIKE '%' || sqlc.narg(q)::text || '%'
       OR s.asset_fqn ILIKE '%' || sqlc.narg(q)::text || '%'
       OR COALESCE(s.data_product_code, '') ILIKE '%' || sqlc.narg(q)::text || '%')
ORDER BY
    CASE WHEN lower(s.dimension) = 'overall' THEN 0 ELSE 1 END ASC,
    CASE s.status WHEN 'error' THEN 0 WHEN 'fail' THEN 1 WHEN 'warn' THEN 2 WHEN 'not_run' THEN 3 ELSE 4 END ASC,
    s.asset_fqn ASC,
    s.dimension ASC
LIMIT sqlc.arg(lim)::int OFFSET sqlc.arg(off)::int;

-- name: CountDqCurrentScores :one
SELECT count(*)::int AS total
FROM dq_current_score s
JOIN catalog_assets a ON a.id = s.asset_id
LEFT JOIN domains d ON d.id = a.domain_id
WHERE (sqlc.arg(include_all)::bool OR a.domain_id = ANY(sqlc.arg(domain_ids)::uuid[]))
  AND (sqlc.narg(domain_slug)::text IS NULL OR d.slug = sqlc.narg(domain_slug)::text)
  AND (sqlc.narg(service)::text IS NULL OR a.service_name = sqlc.narg(service)::text)
  AND (sqlc.narg(asset_id)::uuid IS NULL OR s.asset_id = sqlc.narg(asset_id)::uuid)
  AND (sqlc.narg(fqn)::text IS NULL OR lower(s.asset_fqn) = lower(sqlc.narg(fqn)::text))
  AND (sqlc.narg(data_product_code)::text IS NULL OR lower(s.data_product_code) = lower(sqlc.narg(data_product_code)::text))
  AND (sqlc.narg(dimension)::text IS NULL OR lower(s.dimension) = lower(sqlc.narg(dimension)::text))
  AND (sqlc.narg(status)::text IS NULL OR s.status = sqlc.narg(status)::text)
  AND (sqlc.narg(source_system)::text IS NULL OR s.source_system = sqlc.narg(source_system)::text)
  AND (sqlc.narg(q)::text IS NULL OR a.name ILIKE '%' || sqlc.narg(q)::text || '%'
       OR s.asset_fqn ILIKE '%' || sqlc.narg(q)::text || '%'
       OR COALESCE(s.data_product_code, '') ILIKE '%' || sqlc.narg(q)::text || '%');

-- name: ListDqCurrentScoresForAsset :many
SELECT
    s.id, s.asset_id, s.asset_fqn, s.data_product_code, s.dimension,
    s.score_pct::float8 AS score_pct, (s.score_pct IS NOT NULL)::bool AS has_score,
    s.status, s.tests_total, s.tests_passed, s.tests_failed, s.tests_warned,
    s.tests_error, s.tests_skipped, s.tests_not_run,
    s.run_id, s.source_system, s.computed_at, s.synced_at
FROM dq_current_score s
WHERE s.asset_id = $1
ORDER BY
    CASE WHEN lower(s.dimension) = 'overall' THEN 0 ELSE 1 END ASC,
    CASE s.source_system WHEN 'dbt' THEN 0 WHEN 'manual' THEN 1 ELSE 2 END ASC,
    lower(s.dimension) ASC;

-- name: GetDqScoreAverageSummary :one
SELECT
    COALESCE(ROUND(AVG(s.score_pct), 2), 0)::float8 AS avg_score_pct,
    (COUNT(*) FILTER (WHERE s.score_pct IS NOT NULL) > 0)::bool AS has_avg,
    COUNT(*)::int AS scored_assets_total,
    COUNT(*) FILTER (WHERE s.status = 'pass')::int AS pass_assets,
    COUNT(*) FILTER (WHERE s.status = 'warn')::int AS warn_assets,
    COUNT(*) FILTER (WHERE s.status = 'fail')::int AS fail_assets,
    COUNT(*) FILTER (WHERE s.status = 'error')::int AS error_assets,
    COUNT(*) FILTER (WHERE s.status = 'not_run')::int AS not_run_assets
FROM dq_current_score s
JOIN catalog_assets a ON a.id = s.asset_id
LEFT JOIN domains d ON d.id = a.domain_id
WHERE lower(s.dimension) = 'overall'
  AND (sqlc.arg(include_all)::bool OR a.domain_id = ANY(sqlc.arg(domain_ids)::uuid[]))
  AND (sqlc.narg(domain_slug)::text IS NULL OR d.slug = sqlc.narg(domain_slug)::text)
  AND (sqlc.narg(service)::text IS NULL OR a.service_name = sqlc.narg(service)::text)
  AND (sqlc.narg(asset_id)::uuid IS NULL OR s.asset_id = sqlc.narg(asset_id)::uuid);

-- name: ListDqCurrentScoresForAssets :many
-- Used by Milestone 3 Marketplace to aggregate DQ metrics across a Data Product's assets.
SELECT
    s.id, s.asset_id, s.asset_fqn, s.data_product_code, s.dimension,
    s.score_pct::float8 AS score_pct, (s.score_pct IS NOT NULL)::bool AS has_score,
    s.status, s.tests_total, s.tests_passed, s.tests_failed, s.tests_warned,
    s.tests_error, s.tests_skipped, s.tests_not_run,
    s.run_id, s.source_system, s.computed_at, s.synced_at
FROM dq_current_score s
WHERE s.asset_id = ANY(sqlc.arg(asset_ids)::uuid[])
ORDER BY s.asset_fqn ASC,
    CASE WHEN lower(s.dimension) = 'overall' THEN 0 ELSE 1 END ASC,
    CASE s.source_system WHEN 'dbt' THEN 0 WHEN 'manual' THEN 1 ELSE 2 END ASC,
    lower(s.dimension) ASC;
