-- +goose Up
-- Milestone 0 — Semantic Views, Security Info (is_secure, snowflake_owner_role, grants)
-- and Policies Applied (masking, row access, aggregation, projection, tag-based).

CREATE TABLE IF NOT EXISTS asset_policies (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    asset_id UUID NOT NULL REFERENCES catalog_assets(id) ON DELETE CASCADE,
    policy_name TEXT NOT NULL,
    policy_db TEXT NOT NULL DEFAULT '',
    policy_schema TEXT NOT NULL DEFAULT '',
    policy_fqn TEXT NOT NULL,
    policy_kind TEXT NOT NULL,
    ref_column_name TEXT NULL,
    ref_arg_column_names TEXT[] NOT NULL DEFAULT '{}',
    tag_db TEXT NULL,
    tag_schema TEXT NULL,
    tag_name TEXT NULL,
    tag_value TEXT NULL,
    policy_status TEXT NOT NULL DEFAULT 'ACTIVE',
    body_excerpt TEXT NULL,
    source TEXT NOT NULL DEFAULT 'snowflake',
    last_seen_run_id TEXT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_asset_policies_key
    ON asset_policies (asset_id, lower(policy_fqn), upper(policy_kind), COALESCE(lower(ref_column_name), ''));
CREATE INDEX IF NOT EXISTS idx_asset_policies_asset_id ON asset_policies (asset_id);
CREATE INDEX IF NOT EXISTS idx_asset_policies_kind ON asset_policies (upper(policy_kind));
CREATE INDEX IF NOT EXISTS idx_asset_policies_fqn ON asset_policies (lower(policy_fqn));

CREATE TABLE IF NOT EXISTS asset_grants (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    asset_id UUID NOT NULL REFERENCES catalog_assets(id) ON DELETE CASCADE,
    grantee_name TEXT NOT NULL,
    grantee_type TEXT NOT NULL DEFAULT 'ROLE',
    privilege TEXT NOT NULL,
    grant_option BOOLEAN NOT NULL DEFAULT false,
    granted_by TEXT NULL,
    last_seen_run_id TEXT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_asset_grants_key
    ON asset_grants (asset_id, upper(grantee_name), upper(grantee_type), upper(privilege));
CREATE INDEX IF NOT EXISTS idx_asset_grants_asset_id ON asset_grants (asset_id);
CREATE INDEX IF NOT EXISTS idx_asset_grants_grantee ON asset_grants (upper(grantee_name));

ALTER TABLE catalog_assets
    ADD COLUMN IF NOT EXISTS is_secure BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS snowflake_owner_role TEXT NULL;

CREATE INDEX IF NOT EXISTS idx_catalog_assets_is_secure
    ON catalog_assets (is_secure) WHERE is_secure = true;

ALTER TABLE catalog_columns
    ADD COLUMN IF NOT EXISTS is_masked BOOLEAN NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE catalog_columns DROP COLUMN IF EXISTS is_masked;
DROP INDEX IF EXISTS idx_catalog_assets_is_secure;
ALTER TABLE catalog_assets
    DROP COLUMN IF EXISTS snowflake_owner_role,
    DROP COLUMN IF EXISTS is_secure;
DROP TABLE IF EXISTS asset_grants;
DROP TABLE IF EXISTS asset_policies;
