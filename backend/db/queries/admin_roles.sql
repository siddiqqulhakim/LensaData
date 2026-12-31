-- name: ListRolesWithPermissionsAndCounts :many
SELECT r.id, r.name, r.description, r.is_default,
       COALESCE(array_agg(DISTINCT p.code) FILTER (WHERE p.code IS NOT NULL), '{}')::text[] AS permissions,
       (SELECT count(*) FROM user_role_bindings b WHERE b.role_id = r.id)::bigint AS binding_count
FROM roles r
LEFT JOIN role_permissions rp ON rp.role_id = r.id
LEFT JOIN permissions p ON p.id = rp.permission_id
GROUP BY r.id
ORDER BY r.name;

-- name: GetRoleByID :one
SELECT id, name, description, is_default FROM roles WHERE id = sqlc.arg(id);

-- name: GetDefaultRole :one
SELECT id, name, description, is_default FROM roles WHERE is_default = TRUE LIMIT 1;

-- name: ClearDefaultRoles :exec
UPDATE roles SET is_default = FALSE WHERE is_default = TRUE;

-- name: SetRoleDefault :one
UPDATE roles
SET is_default = sqlc.arg(is_default)
WHERE id = sqlc.arg(id)
RETURNING id, name, description, is_default;

-- name: AssignGlobalUserRoleBinding :exec
INSERT INTO user_role_bindings (user_id, role_id, domain_id)
VALUES (sqlc.arg(user_id), sqlc.arg(role_id), NULL)
ON CONFLICT DO NOTHING;

-- name: CreateRole :one
INSERT INTO roles (name, description)
VALUES (sqlc.arg(name), sqlc.arg(description))
RETURNING id, name, description, is_default;

-- name: UpdateRole :one
UPDATE roles
SET name = sqlc.arg(name),
    description = sqlc.arg(description)
WHERE id = sqlc.arg(id)
RETURNING id, name, description, is_default;

-- name: DeleteRole :exec
DELETE FROM roles WHERE id = sqlc.arg(id);

-- name: CountBindingsForRole :one
SELECT count(*)::bigint FROM user_role_bindings WHERE role_id = sqlc.arg(role_id);

-- name: ClearRolePermissions :exec
DELETE FROM role_permissions WHERE role_id = sqlc.arg(role_id);

-- name: InsertRolePermissionsByCodes :execrows
INSERT INTO role_permissions (role_id, permission_id)
SELECT sqlc.arg(role_id)::uuid, p.id
FROM permissions p
WHERE p.code = ANY(sqlc.arg(codes)::text[])
ON CONFLICT DO NOTHING;

-- name: ListPermissionCodesByList :many
SELECT code FROM permissions WHERE code = ANY(sqlc.arg(codes)::text[]);
