-- name: GetUserByID :one
SELECT id, email, display_name, oidc_subject, is_active, created_at, updated_at
FROM users WHERE id = $1;

-- name: GetUserByEmail :one
SELECT id, email, display_name, oidc_subject, is_active, created_at, updated_at
FROM users WHERE email = $1;

-- name: ListActiveUsers :many
SELECT id, email, display_name, oidc_subject, is_active, created_at, updated_at
FROM users WHERE is_active = TRUE ORDER BY email;

-- name: ListUsersWithRoles :many
SELECT u.id, u.email, u.display_name, u.is_active,
       COALESCE(array_agg(DISTINCT r.name) FILTER (WHERE r.name IS NOT NULL), '{}')::text[] AS roles
FROM users u
LEFT JOIN user_role_bindings b ON b.user_id = u.id
LEFT JOIN roles r ON r.id = b.role_id
GROUP BY u.id
ORDER BY u.email;

-- name: ListRoleBindingsForUser :many
SELECT b.id, r.name AS role_name, b.domain_id, d.slug AS domain_slug, d.name AS domain_name
FROM user_role_bindings b
JOIN roles r ON r.id = b.role_id
LEFT JOIN domains d ON d.id = b.domain_id
WHERE b.user_id = $1
ORDER BY r.name, d.slug NULLS FIRST;

-- name: GetPermissionsForUser :many
-- Permission efektif global: semua permission dari binding global (domain_id IS NULL).
SELECT DISTINCT p.code
FROM user_role_bindings b
JOIN role_permissions rp ON rp.role_id = b.role_id
JOIN permissions p ON p.id = rp.permission_id
WHERE b.user_id = $1 AND b.domain_id IS NULL
ORDER BY p.code;

-- name: GetPermissionsForUserInDomain :many
-- Union permission dari binding global dan binding domain yang cocok.
SELECT DISTINCT p.code
FROM user_role_bindings b
JOIN role_permissions rp ON rp.role_id = b.role_id
JOIN permissions p ON p.id = rp.permission_id
WHERE b.user_id = $1 AND (b.domain_id IS NULL OR b.domain_id = $2)
ORDER BY p.code;

-- name: GetDomainPermissionsForUser :many
-- Effective permissions per domain (semua domain yang ada) untuk user.
SELECT d.id AS domain_id, d.slug, d.name, p.code
FROM domains d
CROSS JOIN user_role_bindings b
JOIN role_permissions rp ON rp.role_id = b.role_id
JOIN permissions p ON p.id = rp.permission_id
WHERE b.user_id = $1 AND (b.domain_id IS NULL OR b.domain_id = d.id)
ORDER BY d.slug, p.code;

-- name: ListRolesWithPermissions :many
SELECT r.id, r.name, r.description, COALESCE(array_agg(DISTINCT p.code) FILTER (WHERE p.code IS NOT NULL), '{}')::text[] AS permissions
FROM roles r
LEFT JOIN role_permissions rp ON rp.role_id = r.id
LEFT JOIN permissions p ON p.id = rp.permission_id
GROUP BY r.id
ORDER BY r.name;

-- name: ListPermissions :many
SELECT id, code, description FROM permissions ORDER BY code;

-- name: ListAllRoleBindings :many
SELECT b.id, b.user_id, r.name AS role_name, b.domain_id, d.slug AS domain_slug, d.name AS domain_name
FROM user_role_bindings b
JOIN roles r ON r.id = b.role_id
LEFT JOIN domains d ON d.id = b.domain_id
ORDER BY b.user_id, r.name, d.slug NULLS FIRST;

-- name: GetPermissionsForRole :many
SELECT p.code
FROM role_permissions rp
JOIN permissions p ON p.id = rp.permission_id
JOIN roles r ON r.id = rp.role_id
WHERE r.name = $1
ORDER BY p.code;

-- name: ListDomains :many
SELECT id, slug, name, description, created_at FROM domains ORDER BY slug;

-- name: CountUsers :one
SELECT count(*) FROM users;

-- name: CountRoles :one
SELECT count(*) FROM roles;

-- name: CountDomains :one
SELECT count(*) FROM domains;

-- name: CountPermissions :one
SELECT count(*) FROM permissions;

-- name: InsertAuditLog :one
INSERT INTO audit_logs (actor_user_id, action, resource_type, resource_id, metadata)
VALUES ($1, $2, $3, $4, $5)
RETURNING id, actor_user_id, action, resource_type, resource_id, metadata, created_at;

-- name: ListRecentAuditLogs :many
SELECT id, actor_user_id, action, resource_type, resource_id, metadata, created_at
FROM audit_logs
ORDER BY created_at DESC
LIMIT $1;
