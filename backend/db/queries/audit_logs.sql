-- Comprehensive Audit Log queries: enriched insert, filterable search, facets, export, and asset history.

-- name: InsertEnrichedAuditLog :one
INSERT INTO audit_logs (
    actor_user_id,
    actor_email,
    actor_display_name,
    action,
    resource_type,
    resource_id,
    metadata,
    before_state,
    after_state,
    diff,
    request_id,
    ip_address,
    user_agent,
    status
)
VALUES (
    sqlc.narg(actor_user_id),
    sqlc.narg(actor_email),
    sqlc.narg(actor_display_name),
    sqlc.arg(action),
    sqlc.arg(resource_type),
    sqlc.narg(resource_id),
    sqlc.arg(metadata),
    sqlc.narg(before_state),
    sqlc.narg(after_state),
    sqlc.narg(diff),
    sqlc.narg(request_id),
    sqlc.narg(ip_address),
    sqlc.narg(user_agent),
    sqlc.arg(status)
)
RETURNING id, actor_user_id, actor_email, actor_display_name, action, resource_type, resource_id,
          metadata, before_state, after_state, diff, request_id, ip_address, user_agent, status, created_at;

-- name: ListAuditLogs :many
SELECT
    a.id, a.actor_user_id, a.actor_email, a.actor_display_name, a.action, a.resource_type, a.resource_id,
    a.metadata, a.before_state, a.after_state, a.diff, a.request_id, a.ip_address, a.user_agent, a.status, a.created_at,
    COUNT(*) OVER()::int AS total
FROM audit_logs a
WHERE (sqlc.narg(actor_user_id)::uuid IS NULL OR a.actor_user_id = sqlc.narg(actor_user_id)::uuid)
  AND (sqlc.narg(actor_email)::text IS NULL OR lower(COALESCE(a.actor_email, '')) LIKE '%' || lower(sqlc.narg(actor_email)::text) || '%')
  AND (sqlc.narg(action_prefix)::text IS NULL OR a.action LIKE sqlc.narg(action_prefix)::text || '%')
  AND (sqlc.narg(action_exact)::text IS NULL OR a.action = sqlc.narg(action_exact)::text)
  AND (sqlc.narg(resource_type)::text IS NULL OR a.resource_type = sqlc.narg(resource_type)::text)
  AND (sqlc.narg(resource_id)::text IS NULL OR a.resource_id = sqlc.narg(resource_id)::text)
  AND (sqlc.narg(status)::text IS NULL OR a.status = sqlc.narg(status)::text)
  AND (sqlc.narg(from_ts)::timestamptz IS NULL OR a.created_at >= sqlc.narg(from_ts)::timestamptz)
  AND (sqlc.narg(to_ts)::timestamptz IS NULL OR a.created_at <= sqlc.narg(to_ts)::timestamptz)
  AND (
      sqlc.narg(q)::text IS NULL
      OR a.action ILIKE '%' || sqlc.narg(q)::text || '%'
      OR a.resource_type ILIKE '%' || sqlc.narg(q)::text || '%'
      OR COALESCE(a.resource_id, '') ILIKE '%' || sqlc.narg(q)::text || '%'
      OR COALESCE(a.actor_email, '') ILIKE '%' || sqlc.narg(q)::text || '%'
      OR COALESCE(a.actor_display_name, '') ILIKE '%' || sqlc.narg(q)::text || '%'
      OR COALESCE(a.request_id, '') ILIKE '%' || sqlc.narg(q)::text || '%'
      OR a.metadata::text ILIKE '%' || sqlc.narg(q)::text || '%'
  )
ORDER BY a.created_at DESC, a.id DESC
LIMIT sqlc.arg(lim) OFFSET sqlc.arg(off);

-- name: ListAuditLogActions :many
SELECT DISTINCT action
FROM audit_logs
ORDER BY action ASC;

-- name: ListAuditLogResourceTypes :many
SELECT DISTINCT resource_type
FROM audit_logs
ORDER BY resource_type ASC;

-- name: ListAssetAuditHistory :many
SELECT
    a.id, a.actor_user_id, a.actor_email, a.actor_display_name, a.action, a.resource_type, a.resource_id,
    a.metadata, a.before_state, a.after_state, a.diff, a.request_id, a.ip_address, a.user_agent, a.status, a.created_at,
    COUNT(*) OVER()::int AS total
FROM audit_logs a
WHERE (a.resource_type = 'catalog_asset' AND a.resource_id = sqlc.arg(asset_id)::text)
   OR (a.metadata->>'asset_id' = sqlc.arg(asset_id)::text)
   OR (a.metadata->>'target_id' = sqlc.arg(asset_id)::text)
ORDER BY a.created_at DESC, a.id DESC
LIMIT sqlc.arg(lim) OFFSET sqlc.arg(off);
