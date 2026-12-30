-- Milestone 1 — Sample Data & Sample Queries.

-- name: UpsertAssetSampleData :execrows
INSERT INTO asset_sample_data (
    asset_id, columns, rows, row_limit, row_count_sampled, redacted_columns, warnings, run_id, sampled_at, updated_at
) VALUES (
    @asset_id, @columns::jsonb, @rows::jsonb, @row_limit::int, @row_count_sampled::int,
    COALESCE(@redacted_columns::text[], '{}'::text[]),
    COALESCE(@warnings::text[], '{}'::text[]),
    NULLIF(@run_id::text, ''), COALESCE(@sampled_at, now()), now()
)
ON CONFLICT (asset_id) DO UPDATE SET
    columns = EXCLUDED.columns,
    rows = EXCLUDED.rows,
    row_limit = EXCLUDED.row_limit,
    row_count_sampled = EXCLUDED.row_count_sampled,
    redacted_columns = EXCLUDED.redacted_columns,
    warnings = EXCLUDED.warnings,
    run_id = EXCLUDED.run_id,
    sampled_at = EXCLUDED.sampled_at,
    updated_at = now();

-- name: GetAssetSampleDataByAssetID :one
SELECT asset_id, columns, rows, row_limit, row_count_sampled, redacted_columns, warnings, run_id, sampled_at, updated_at
FROM asset_sample_data
WHERE asset_id = $1;

-- name: UpsertAutoSampleQuery :execrows
INSERT INTO asset_sample_queries (
    asset_id, title, description, sql_text, language, source,
    execution_count, avg_duration_ms, last_executed_at, is_public, sql_hash, last_seen_run_id
) VALUES (
    @asset_id, @title, @description, @sql_text, COALESCE(NULLIF(@language::text, ''), 'sql'), @source,
    @execution_count::int, @avg_duration_ms, @last_executed_at, false, @sql_hash, @last_seen_run_id
)
ON CONFLICT (asset_id, source, sql_hash) DO UPDATE SET
    title = EXCLUDED.title,
    description = COALESCE(NULLIF(EXCLUDED.description, ''), asset_sample_queries.description),
    sql_text = EXCLUDED.sql_text,
    execution_count = EXCLUDED.execution_count,
    avg_duration_ms = COALESCE(EXCLUDED.avg_duration_ms, asset_sample_queries.avg_duration_ms),
    last_executed_at = COALESCE(EXCLUDED.last_executed_at, asset_sample_queries.last_executed_at),
    last_seen_run_id = EXCLUDED.last_seen_run_id,
    updated_at = now();

-- name: DeleteStaleAutoSampleQueries :execrows
DELETE FROM asset_sample_queries
WHERE asset_id = @asset_id::uuid
  AND source IN ('query_history', 'auto_template')
  AND (last_seen_run_id IS NULL OR last_seen_run_id <> @run_id::text);

-- name: ListAssetSampleQueriesByAssetID :many
SELECT q.id, q.asset_id, q.title, q.description, q.sql_text, q.language, q.source,
       q.execution_count, q.avg_duration_ms, q.last_executed_at, q.is_public,
       q.created_by, u.display_name AS created_by_name, q.created_at, q.updated_at
FROM asset_sample_queries q
LEFT JOIN users u ON u.id = q.created_by
WHERE q.asset_id = $1
ORDER BY
    CASE q.source WHEN 'manual' THEN 0 WHEN 'query_history' THEN 1 ELSE 2 END ASC,
    q.execution_count DESC,
    q.updated_at DESC;

-- name: ListPublicSampleQueriesByAssetIDs :many
SELECT q.id, q.asset_id, a.asset_key, a.name AS asset_name,
       q.title, q.description, q.sql_text, q.language, q.source,
       q.execution_count, q.avg_duration_ms, q.last_executed_at, q.is_public,
       q.created_at, q.updated_at
FROM asset_sample_queries q
JOIN catalog_assets a ON a.id = q.asset_id
WHERE q.asset_id = ANY(sqlc.arg(asset_ids)::uuid[])
  AND q.is_public = true
ORDER BY
    CASE q.source WHEN 'manual' THEN 0 WHEN 'query_history' THEN 1 ELSE 2 END ASC,
    q.execution_count DESC,
    q.updated_at DESC;

-- name: GetSampleQueryByID :one
SELECT id, asset_id, title, description, sql_text, language, source,
       execution_count, avg_duration_ms, last_executed_at, is_public,
       sql_hash, created_by, created_at, updated_at
FROM asset_sample_queries
WHERE id = $1;

-- name: CreateManualSampleQuery :one
INSERT INTO asset_sample_queries (
    asset_id, title, description, sql_text, language, source, is_public, sql_hash, created_by
) VALUES (
    @asset_id, @title, @description, @sql_text, 'sql', 'manual', @is_public::bool, @sql_hash, @created_by
)
RETURNING id, asset_id, title, description, sql_text, language, source,
          execution_count, avg_duration_ms, last_executed_at, is_public, created_by, created_at, updated_at;

-- name: UpdateManualSampleQuery :one
UPDATE asset_sample_queries
SET title = @title,
    description = @description,
    sql_text = @sql_text,
    is_public = @is_public::bool,
    sql_hash = @sql_hash,
    updated_at = now()
WHERE id = @id AND asset_id = @asset_id
RETURNING id, asset_id, title, description, sql_text, language, source,
          execution_count, avg_duration_ms, last_executed_at, is_public, created_by, created_at, updated_at;

-- name: DeleteSampleQuery :execrows
DELETE FROM asset_sample_queries
WHERE id = @id AND asset_id = @asset_id;

-- name: GetAssetSensitiveColumnNames :many
-- Columns that MUST be redacted in sample data (defense in depth):
--   1) is_masked = true (Snowflake masking policy)
--   2) tag_assignments pii.sensitive or sensitivity.restricted (both manual and propagated)
--   3) asset_classifications pii or restricted (both manual and propagated)
SELECT DISTINCT lower(col_name)::text AS column_name
FROM (
    SELECT c.name AS col_name
    FROM catalog_columns c
    WHERE c.asset_id = @asset_id::uuid AND c.is_masked = true
    UNION
    SELECT ta.column_name AS col_name
    FROM tag_assignments ta
    JOIN tags t ON t.id = ta.tag_id
    JOIN tag_groups g ON g.id = t.group_id
    WHERE ta.asset_id = @asset_id::uuid
      AND ta.column_name IS NOT NULL AND ta.column_name <> ''
      AND (
          (g.slug = 'pii' AND t.slug = 'sensitive')
          OR (g.slug = 'sensitivity' AND t.slug = 'restricted')
      )
    UNION
    SELECT ac.column_name AS col_name
    FROM asset_classifications ac
    JOIN classifications cl ON cl.id = ac.classification_id
    WHERE ac.asset_id = @asset_id::uuid
      AND ac.column_name IS NOT NULL AND ac.column_name <> ''
      AND cl.code IN ('pii', 'restricted')
) s
WHERE col_name IS NOT NULL AND col_name <> ''
ORDER BY 1 ASC;
