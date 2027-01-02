-- PII Masking Policy Gap queries.

-- name: ListPiiPolicyGaps :many
SELECT
    g.id,
    g.asset_id,
    a.asset_key AS asset_fqn,
    a.name AS asset_name,
    a.platform,
    a.service_id,
    a.domain_id,
    d.slug AS domain_slug,
    d.name AS domain_name,
    g.column_name,
    g.classification_id,
    c.code AS classification_code,
    c.name AS classification_name,
    c.color_key AS classification_color,
    g.classification_source,
    g.source_asset_id,
    sa.asset_key AS source_asset_fqn,
    g.severity,
    g.gap_type,
    g.status,
    g.waiver_reason,
    g.waived_by,
    wu.email AS waived_by_email,
    g.waived_until,
    g.detected_at,
    g.resolved_at,
    g.last_checked_at,
    COUNT(*) OVER()::int AS total
FROM pii_policy_gaps g
JOIN catalog_assets a ON a.id = g.asset_id
JOIN domains d ON d.id = a.domain_id
JOIN classifications c ON c.id = g.classification_id
LEFT JOIN catalog_assets sa ON sa.id = g.source_asset_id
LEFT JOIN users wu ON wu.id = g.waived_by
WHERE (sqlc.arg(include_all)::bool OR a.domain_id = ANY(sqlc.arg(domain_ids)::uuid[]))
  AND (sqlc.narg(status)::text IS NULL OR g.status = sqlc.narg(status)::text)
  AND (sqlc.narg(domain_id)::uuid IS NULL OR a.domain_id = sqlc.narg(domain_id)::uuid)
  AND (sqlc.narg(service_id)::uuid IS NULL OR a.service_id = sqlc.narg(service_id)::uuid)
  AND (sqlc.narg(classification_source)::text IS NULL OR g.classification_source = sqlc.narg(classification_source)::text)
  AND (sqlc.narg(min_severity)::smallint IS NULL OR g.severity >= sqlc.narg(min_severity)::smallint)
  AND (
      sqlc.narg(q)::text IS NULL
      OR a.asset_key ILIKE '%' || sqlc.narg(q)::text || '%'
      OR a.name ILIKE '%' || sqlc.narg(q)::text || '%'
      OR g.column_name ILIKE '%' || sqlc.narg(q)::text || '%'
      OR c.code ILIKE '%' || sqlc.narg(q)::text || '%'
      OR c.name ILIKE '%' || sqlc.narg(q)::text || '%'
  )
ORDER BY
    CASE g.status WHEN 'open' THEN 0 WHEN 'acknowledged' THEN 1 WHEN 'waived' THEN 2 ELSE 3 END ASC,
    g.severity DESC,
    g.detected_at DESC
LIMIT sqlc.arg(lim) OFFSET sqlc.arg(off);

-- name: GetPiiPolicyGapByID :one
SELECT
    g.id, g.asset_id, a.asset_key AS asset_fqn, a.domain_id, g.column_name,
    g.classification_id, c.code AS classification_code, g.classification_source,
    g.source_asset_id, g.severity, g.gap_type, g.status,
    g.waiver_reason, g.waived_by, g.waived_until, g.detected_at, g.resolved_at, g.last_checked_at
FROM pii_policy_gaps g
JOIN catalog_assets a ON a.id = g.asset_id
JOIN classifications c ON c.id = g.classification_id
WHERE g.id = sqlc.arg(id);

-- name: UpdatePiiPolicyGapAction :one
UPDATE pii_policy_gaps
SET status = sqlc.arg(status),
    waiver_reason = sqlc.narg(waiver_reason),
    waived_by = sqlc.narg(waived_by),
    waived_until = sqlc.narg(waived_until),
    resolved_at = CASE WHEN sqlc.arg(status)::text = 'resolved' THEN now() ELSE NULL END,
    last_checked_at = now()
WHERE id = sqlc.arg(id)
RETURNING id, asset_id, column_name, classification_id, classification_source, source_asset_id,
          severity, gap_type, status, waiver_reason, waived_by, waived_until,
          detected_at, resolved_at, last_checked_at;

-- name: ListOpenPiiPolicyGapsForAsset :many
SELECT
    g.id, g.column_name, c.code AS classification_code, c.name AS classification_name,
    g.classification_source, g.source_asset_id, sa.asset_key AS source_asset_fqn,
    g.severity, g.gap_type, g.status, g.detected_at
FROM pii_policy_gaps g
JOIN classifications c ON c.id = g.classification_id
LEFT JOIN catalog_assets sa ON sa.id = g.source_asset_id
WHERE g.asset_id = sqlc.arg(asset_id)
  AND g.status IN ('open', 'acknowledged')
ORDER BY g.severity DESC, g.column_name ASC;

-- name: CountOpenPiiGapsInScope :one
SELECT COUNT(*)::int AS open_count
FROM pii_policy_gaps g
JOIN catalog_assets a ON a.id = g.asset_id
WHERE g.status = 'open'
  AND (sqlc.arg(include_all)::bool OR a.domain_id = ANY(sqlc.arg(domain_ids)::uuid[]))
  AND (sqlc.narg(domain_id)::uuid IS NULL OR a.domain_id = sqlc.narg(domain_id)::uuid);
