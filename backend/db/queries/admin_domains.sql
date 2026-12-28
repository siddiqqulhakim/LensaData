-- Fase 3.6 — Dynamic domains, role binding management, upload-driven ingestion runs.

-- ============================================================
-- Domains CRUD (admin)
-- ============================================================

-- name: ListDomainsAdmin :many
SELECT d.id, d.slug, d.name, d.description, d.is_active,
       d.default_owner_user_id, ou.display_name AS default_owner_name,
       d.default_steward_user_id, su.display_name AS default_steward_name,
       d.created_at, d.updated_at,
       (SELECT count(*) FROM catalog_assets a WHERE a.domain_id = d.id)::int AS assets_count,
       (SELECT count(*) FROM user_role_bindings b WHERE b.domain_id = d.id)::int AS bindings_count
FROM domains d
LEFT JOIN users ou ON ou.id = d.default_owner_user_id
LEFT JOIN users su ON su.id = d.default_steward_user_id
ORDER BY d.slug ASC;

-- name: GetDomainAdmin :one
SELECT d.id, d.slug, d.name, d.description, d.is_active,
       d.default_owner_user_id, ou.display_name AS default_owner_name,
       d.default_steward_user_id, su.display_name AS default_steward_name,
       d.created_at, d.updated_at,
       (SELECT count(*) FROM catalog_assets a WHERE a.domain_id = d.id)::int AS assets_count,
       (SELECT count(*) FROM user_role_bindings b WHERE b.domain_id = d.id)::int AS bindings_count
FROM domains d
LEFT JOIN users ou ON ou.id = d.default_owner_user_id
LEFT JOIN users su ON su.id = d.default_steward_user_id
WHERE d.id = $1;

-- name: GetDomainBySlugForUpdate :one
SELECT id, slug, name, description, is_active FROM domains WHERE slug = $1 FOR UPDATE;

-- name: CreateDomain :one
INSERT INTO domains (slug, name, description, default_owner_user_id, default_steward_user_id)
VALUES (@slug, @name, @description, @default_owner_user_id, @default_steward_user_id)
RETURNING id;

-- name: UpdateDomain :one
UPDATE domains
SET name = @name,
    description = @description,
    default_owner_user_id = @default_owner_user_id,
    default_steward_user_id = @default_steward_user_id,
    is_active = @is_active,
    updated_at = now()
WHERE id = @id
RETURNING id;

-- name: DeleteDomain :execrows
DELETE FROM domains WHERE id = $1;

-- name: CountDomainReferences :one
SELECT
    (SELECT count(*) FROM catalog_assets ca WHERE ca.domain_id = @domain_id::uuid)::int AS assets_count,
    (SELECT count(*) FROM business_glossary_terms gt WHERE gt.domain_id = @domain_id::uuid)::int AS terms_count,
    (SELECT count(*) FROM approval_requests ar WHERE ar.domain_id = @domain_id::uuid)::int AS approvals_count,
    (SELECT count(*) FROM user_role_bindings urb WHERE urb.domain_id = @domain_id::uuid)::int AS bindings_count;

-- name: DomainExistsActive :one
SELECT EXISTS (SELECT 1 FROM domains WHERE id = $1 AND is_active = TRUE)::bool AS active;

-- name: UserExists :one
SELECT EXISTS (SELECT 1 FROM users WHERE id = $1)::bool AS exists;

-- ============================================================
-- Role bindings (admin)
-- ============================================================

-- name: GetRoleByName :one
SELECT id, name, description FROM roles WHERE name = $1;

-- name: BindingExists :one
SELECT EXISTS (
    SELECT 1 FROM user_role_bindings
    WHERE user_id = @user_id AND role_id = @role_id
      AND ((@domain_id::uuid IS NULL AND domain_id IS NULL) OR domain_id = @domain_id::uuid)
)::bool AS exists;

-- name: InsertRoleBinding :one
INSERT INTO user_role_bindings (user_id, role_id, domain_id)
VALUES (@user_id, @role_id, @domain_id)
RETURNING id, user_id, role_id, domain_id, created_at;

-- name: GetRoleBinding :one
SELECT b.id, b.user_id, b.role_id, r.name AS role_name, b.domain_id, d.slug AS domain_slug
FROM user_role_bindings b
JOIN roles r ON r.id = b.role_id
LEFT JOIN domains d ON d.id = b.domain_id
WHERE b.id = $1;

-- name: DeleteRoleBinding :execrows
DELETE FROM user_role_bindings WHERE id = $1;

-- name: CountGlobalAdminBindings :one
SELECT count(*)::int AS count
FROM user_role_bindings b
JOIN roles r ON r.id = b.role_id
WHERE r.name = 'admin' AND b.domain_id IS NULL;

-- name: IsGlobalAdminBinding :one
SELECT EXISTS (
    SELECT 1 FROM user_role_bindings b JOIN roles r ON r.id = b.role_id
    WHERE b.id = @binding_id AND r.name = 'admin' AND b.domain_id IS NULL
)::bool AS is_admin;

-- ============================================================
-- Ingestion runs (upload UI)
-- ============================================================

-- name: CreateUploadIngestionRun :one
INSERT INTO ingestion_runs (source_type, run_id, producer, status, uploaded_by, summary, started_at)
VALUES (@source_type, @run_id, @producer, @status, @uploaded_by, @summary, now())
RETURNING id, source_type, run_id, producer, status, assets_upserted, edges_upserted, summary, started_at, finished_at, uploaded_by, error_message;

-- name: GetIngestionRunByRunID :one
SELECT id, source_type, run_id, producer, status, assets_upserted, edges_upserted, summary, started_at, finished_at, uploaded_by, error_message
FROM ingestion_runs WHERE run_id = $1;

-- name: UpdateIngestionRunState :one
UPDATE ingestion_runs
SET status = @status,
    error_message = @error_message,
    finished_at = COALESCE(@finished_at, finished_at)
WHERE run_id = @run_id
RETURNING id, status;

-- name: ListIngestionRunsAdmin :many
SELECT r.id, r.source_type, r.run_id, r.producer, r.status, r.assets_upserted, r.edges_upserted,
       r.summary, r.started_at, r.finished_at, r.uploaded_by, u.display_name AS uploaded_by_name,
       r.error_message, count(*) OVER()::int AS total
FROM ingestion_runs r
LEFT JOIN users u ON u.id = r.uploaded_by
WHERE (sqlc.narg(source_type)::text IS NULL OR r.source_type = sqlc.narg(source_type)::text)
  AND (sqlc.narg(status)::text IS NULL OR r.status = sqlc.narg(status)::text)
ORDER BY r.started_at DESC
LIMIT sqlc.arg(lim)::int OFFSET sqlc.arg(off)::int;

-- name: CountIngestionRuns :one
SELECT count(*)::int AS total
FROM ingestion_runs r
WHERE (sqlc.narg(source_type)::text IS NULL OR r.source_type = sqlc.narg(source_type)::text)
  AND (sqlc.narg(status)::text IS NULL OR r.status = sqlc.narg(status)::text);
-- ============================================================
-- User management (admin CRUD)
-- ============================================================

-- name: GetUserAdmin :one
SELECT u.id, u.email, u.display_name, u.is_active, u.created_at, u.updated_at,
       (SELECT count(*) FROM user_role_bindings b WHERE b.user_id = u.id)::int AS bindings_count
FROM users u WHERE u.id = $1;

-- name: ListUsersAdmin :many
SELECT u.id, u.email, u.display_name, u.is_active, u.created_at, u.updated_at,
       (SELECT count(*) FROM user_role_bindings b WHERE b.user_id = u.id)::int AS bindings_count,
       count(*) OVER()::int AS total
FROM users u
WHERE (sqlc.narg(q)::text IS NULL OR u.email ILIKE '%' || sqlc.narg(q)::text || '%' OR u.display_name ILIKE '%' || sqlc.narg(q)::text || '%')
  AND (sqlc.narg(role_name)::text IS NULL OR EXISTS (
      SELECT 1 FROM user_role_bindings b JOIN roles r ON r.id = b.role_id
      WHERE b.user_id = u.id AND r.name = sqlc.narg(role_name)::text))
  AND (sqlc.narg(status)::text IS NULL
      OR (sqlc.narg(status)::text = 'active' AND u.is_active = TRUE)
      OR (sqlc.narg(status)::text = 'inactive' AND u.is_active = FALSE))
ORDER BY u.email ASC
LIMIT sqlc.arg(lim)::int OFFSET sqlc.arg(off)::int;

-- name: CountUsersAdmin :one
SELECT count(*)::int AS total
FROM users u
WHERE (sqlc.narg(q)::text IS NULL OR u.email ILIKE '%' || sqlc.narg(q)::text || '%' OR u.display_name ILIKE '%' || sqlc.narg(q)::text || '%')
  AND (sqlc.narg(role_name)::text IS NULL OR EXISTS (
      SELECT 1 FROM user_role_bindings b JOIN roles r ON r.id = b.role_id
      WHERE b.user_id = u.id AND r.name = sqlc.narg(role_name)::text))
  AND (sqlc.narg(status)::text IS NULL
      OR (sqlc.narg(status)::text = 'active' AND u.is_active = TRUE)
      OR (sqlc.narg(status)::text = 'inactive' AND u.is_active = FALSE));

-- name: CreateUser :one
INSERT INTO users (email, display_name, is_active)
VALUES (@email, @display_name, @is_active)
RETURNING id, email, display_name, is_active, created_at, updated_at;

-- name: UpdateUser :one
UPDATE users
SET email = @email,
    display_name = @display_name,
    is_active = @is_active,
    updated_at = now()
WHERE id = @id
RETURNING id, email, display_name, is_active, created_at, updated_at;

-- name: DeleteUserRoleBindings :execrows
DELETE FROM user_role_bindings WHERE user_id = $1;

-- name: SoftDeleteUser :execrows
UPDATE users SET is_active = FALSE, updated_at = now() WHERE id = $1;

-- name: CountActiveGlobalAdminsExcluding :one
SELECT count(*)::int AS count
FROM user_role_bindings b
JOIN roles r ON r.id = b.role_id
JOIN users u ON u.id = b.user_id
WHERE r.name = 'admin' AND b.domain_id IS NULL AND u.is_active = TRUE AND b.user_id <> $1;

-- name: UserReferences :one
SELECT
    (SELECT count(*) FROM domains d WHERE d.default_owner_user_id = @user_id::uuid OR d.default_steward_user_id = @user_id::uuid)::int AS domains_count,
    (SELECT count(*) FROM catalog_assets a WHERE a.owner_user_id = @user_id::uuid OR a.steward_user_id = @user_id::uuid)::int AS assets_count,
    (SELECT count(*) FROM business_glossary_terms t WHERE t.owner_user_id = @user_id::uuid OR t.steward_user_id = @user_id::uuid)::int AS terms_count;


-- ============================================================
-- Fase 3.9: dbt meta governance sync helpers
-- ============================================================

-- name: FindDomainBySlugOrName :one
SELECT id, slug, name, is_active FROM domains
WHERE lower(slug) = lower(@ident::text) OR lower(name) = lower(@ident::text)
ORDER BY CASE WHEN lower(slug) = lower(@ident::text) THEN 0 ELSE 1 END
LIMIT 1;

-- name: FindUserByEmailOrName :one
SELECT id, email, display_name, is_active FROM users
WHERE lower(email) = lower(@ident::text) OR lower(display_name) = lower(@ident::text)
ORDER BY CASE WHEN lower(email) = lower(@ident::text) THEN 0 ELSE 1 END
LIMIT 1;

-- name: CreateDynamicDomain :one
INSERT INTO domains (slug, name, description)
VALUES (@slug, @name, @description)
ON CONFLICT (slug) DO UPDATE SET name = EXCLUDED.name
RETURNING id, slug, name, is_active;

-- name: CreatePlaceholderUser :one
INSERT INTO users (email, display_name, is_active)
VALUES (@email, @display_name, FALSE)
ON CONFLICT (email) DO UPDATE SET display_name = users.display_name
RETURNING id, email, display_name, is_active;

-- name: DeletePlaceholderUsersByEmailPrefix :execrows
DELETE FROM users WHERE email LIKE @pattern::text AND is_active = FALSE AND NOT EXISTS (SELECT 1 FROM user_role_bindings b WHERE b.user_id = users.id) AND NOT EXISTS (SELECT 1 FROM catalog_assets a WHERE a.owner_user_id = users.id OR a.steward_user_id = users.id);
