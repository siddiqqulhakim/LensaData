-- +goose Up
-- Fase 3.9 — Sync dbt meta data_domain / data_owner into domains & users.

-- Track how an asset's domain was assigned (default|dbt|manual) so re-ingest
-- does not overwrite a manual override.
-- +goose StatementBegin
ALTER TABLE catalog_assets ADD COLUMN IF NOT EXISTS domain_source TEXT NOT NULL DEFAULT 'default';
-- +goose StatementEnd

-- Auto-create domains from distinct dbt meta.data_domain (slug = snake_case, name = display name).
-- +goose StatementBegin
INSERT INTO domains (slug, name, description)
SELECT slug, display_name, 'Auto-created from dbt meta.data_domain'
FROM (
    SELECT DISTINCT
        trim(both '_' from regexp_replace(lower(meta->>'data_domain'), '[^a-z0-9]+', '_', 'g')) AS slug,
        trim(meta->>'data_domain') AS display_name
    FROM catalog_assets
    WHERE COALESCE(trim(meta->>'data_domain'), '') <> ''
) src
WHERE slug <> ''
ON CONFLICT (slug) DO NOTHING;
-- +goose StatementEnd

-- Assign assets' domain_id from meta.data_domain when not manually overridden.
-- +goose StatementBegin
UPDATE catalog_assets a
SET domain_id = d.id,
    domain_source = 'dbt'
FROM domains d
WHERE COALESCE(trim(a.meta->>'data_domain'), '') <> ''
  AND a.domain_source <> 'manual'
  AND (lower(d.name) = lower(trim(a.meta->>'data_domain'))
       OR lower(d.slug) = lower(trim(a.meta->>'data_domain')));
-- +goose StatementEnd

-- Auto-create placeholder users for dbt meta.data_owner values with no matching user.
-- +goose StatementBegin
INSERT INTO users (email, display_name, is_active)
SELECT DISTINCT
    trim(both '_' from regexp_replace(lower(meta->>'data_owner'), '[^a-z0-9]+', '_', 'g')) || '@placeholder.local' AS email,
    trim(meta->>'data_owner') AS display_name,
    FALSE AS is_active
FROM catalog_assets
WHERE COALESCE(trim(meta->>'data_owner'), '') <> ''
ON CONFLICT (email) DO NOTHING;
-- +goose StatementEnd

-- Assign placeholder owner where asset has no explicit owner yet and no matching user exists.
-- +goose StatementBegin
UPDATE catalog_assets a
SET owner_user_id = u.id
FROM users u
WHERE a.owner_user_id IS NULL
  AND COALESCE(trim(a.meta->>'data_owner'), '') <> ''
  AND (
      lower(u.email) = lower(trim(a.meta->>'data_owner'))
      OR lower(u.display_name) = lower(trim(a.meta->>'data_owner'))
      OR lower(u.email) = trim(both '_' from regexp_replace(lower(a.meta->>'data_owner'), '[^a-z0-9]+', '_', 'g')) || '@placeholder.local'
  );
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE catalog_assets DROP COLUMN IF EXISTS domain_source;
-- +goose StatementEnd