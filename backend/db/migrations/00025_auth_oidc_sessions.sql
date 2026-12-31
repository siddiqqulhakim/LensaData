-- +goose Up
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS auth_oauth_states (
    state TEXT PRIMARY KEY,
    nonce TEXT NOT NULL,
    code_verifier TEXT NOT NULL,
    return_to TEXT NOT NULL DEFAULT '/',
    expires_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_auth_oauth_states_expires_at
    ON auth_oauth_states (expires_at);

ALTER TABLE users
    ADD COLUMN IF NOT EXISTS auth_provider TEXT NOT NULL DEFAULT 'local',
    ADD COLUMN IF NOT EXISTS last_login_at TIMESTAMPTZ NULL,
    ADD COLUMN IF NOT EXISTS idp_groups TEXT[] NOT NULL DEFAULT '{}';

CREATE UNIQUE INDEX IF NOT EXISTS uq_users_oidc_subject
    ON users (oidc_subject) WHERE oidc_subject IS NOT NULL;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX IF EXISTS uq_users_oidc_subject;

ALTER TABLE users
    DROP COLUMN IF EXISTS idp_groups,
    DROP COLUMN IF EXISTS last_login_at,
    DROP COLUMN IF EXISTS auth_provider;

DROP INDEX IF EXISTS idx_auth_oauth_states_expires_at;
DROP TABLE IF EXISTS auth_oauth_states;
-- +goose StatementEnd
