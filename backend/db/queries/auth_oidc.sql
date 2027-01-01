-- name: CreateOAuthState :exec
INSERT INTO auth_oauth_states (state, nonce, code_verifier, return_to, expires_at)
VALUES (sqlc.arg(state), sqlc.arg(nonce), sqlc.arg(code_verifier), sqlc.arg(return_to), sqlc.arg(expires_at));

-- name: ConsumeOAuthState :one
DELETE FROM auth_oauth_states
WHERE state = sqlc.arg(state)
  AND expires_at > now()
RETURNING state, nonce, code_verifier, return_to, expires_at, created_at;

-- name: DeleteExpiredOAuthStates :exec
DELETE FROM auth_oauth_states
WHERE expires_at <= now();

-- name: GetUserByOIDCSubject :one
SELECT id, email, display_name, oidc_subject, is_active, created_at, updated_at, auth_provider, last_login_at, idp_groups
FROM users
WHERE oidc_subject = sqlc.arg(oidc_subject)
LIMIT 1;

-- name: GetActiveNonPlaceholderUserByEmail :one
SELECT id, email, display_name, oidc_subject, is_active, created_at, updated_at, auth_provider, last_login_at, idp_groups
FROM users
WHERE lower(email) = lower(sqlc.arg(email))
  AND lower(email) NOT LIKE '%@placeholder.local'
LIMIT 1;

-- name: GetAnyUserByEmailCI :one
SELECT id, email, display_name, oidc_subject, is_active, created_at, updated_at, auth_provider, last_login_at, idp_groups
FROM users
WHERE lower(email) = lower(sqlc.arg(email))
LIMIT 1;

-- name: LinkUserOIDCSubject :one
UPDATE users
SET oidc_subject = sqlc.arg(oidc_subject),
    auth_provider = 'oidc',
    display_name = CASE WHEN sqlc.arg(display_name)::text <> '' THEN sqlc.arg(display_name)::text ELSE display_name END,
    idp_groups = sqlc.arg(idp_groups)::text[],
    last_login_at = now(),
    updated_at = now()
WHERE id = sqlc.arg(id)
RETURNING id, email, display_name, oidc_subject, is_active, created_at, updated_at, auth_provider, last_login_at, idp_groups;

-- name: CreateOIDCUser :one
INSERT INTO users (email, display_name, oidc_subject, is_active, auth_provider, last_login_at, idp_groups)
VALUES (
    lower(sqlc.arg(email)),
    sqlc.arg(display_name),
    sqlc.arg(oidc_subject),
    true,
    'oidc',
    now(),
    sqlc.arg(idp_groups)::text[]
)
RETURNING id, email, display_name, oidc_subject, is_active, created_at, updated_at, auth_provider, last_login_at, idp_groups;

-- name: UpdateUserLoginMeta :one
UPDATE users
SET last_login_at = now(),
    display_name = CASE WHEN sqlc.arg(display_name)::text <> '' THEN sqlc.arg(display_name)::text ELSE display_name END,
    idp_groups = sqlc.arg(idp_groups)::text[],
    updated_at = now()
WHERE id = sqlc.arg(id)
RETURNING id, email, display_name, oidc_subject, is_active, created_at, updated_at, auth_provider, last_login_at, idp_groups;
