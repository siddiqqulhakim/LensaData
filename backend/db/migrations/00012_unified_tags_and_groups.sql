-- +goose Up
-- Fase 3.10 — Unified Tags & Tag Groups (OpenMetadata-style).
-- Idempotent: IF NOT EXISTS / ON CONFLICT DO NOTHING.

-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS tag_groups (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    slug TEXT NOT NULL UNIQUE,
    name TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    mutually_exclusive BOOLEAN NOT NULL DEFAULT false,
    is_system BOOLEAN NOT NULL DEFAULT false,
    sort_order INT NOT NULL DEFAULT 100,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS tags (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    group_id UUID NOT NULL REFERENCES tag_groups(id) ON DELETE CASCADE,
    slug TEXT NOT NULL,
    fqn TEXT NOT NULL UNIQUE,
    name TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    color_key TEXT NOT NULL DEFAULT 'slate',
    source TEXT NOT NULL DEFAULT 'manual',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (group_id, slug)
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_tags_group_id ON tags (group_id);
CREATE INDEX IF NOT EXISTS idx_tags_fqn_lower ON tags (LOWER(fqn));
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS tag_assignments (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    asset_id UUID NOT NULL REFERENCES catalog_assets(id) ON DELETE CASCADE,
    column_name TEXT NULL,
    tag_id UUID NOT NULL REFERENCES tags(id) ON DELETE CASCADE,
    source TEXT NOT NULL DEFAULT 'manual',
    propagated_from_asset_id UUID NULL REFERENCES catalog_assets(id) ON DELETE SET NULL,
    created_by UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE UNIQUE INDEX IF NOT EXISTS uq_tag_assignments
    ON tag_assignments (asset_id, COALESCE(column_name, ''), tag_id, source);
CREATE INDEX IF NOT EXISTS idx_tag_assignments_asset ON tag_assignments (asset_id);
CREATE INDEX IF NOT EXISTS idx_tag_assignments_tag ON tag_assignments (tag_id);
-- +goose StatementEnd

-- Seed system tag groups
-- +goose StatementBegin
INSERT INTO tag_groups (slug, name, description, mutually_exclusive, is_system, sort_order) VALUES
    ('sensitivity', 'Sensitivity', 'Data sensitivity classification (public, internal, confidential, restricted)', true, true, 10),
    ('pii', 'PII', 'Personally identifiable information markers', true, true, 20),
    ('dbt', 'dbt', 'Tags originating from dbt manifests', false, true, 30),
    ('general', 'General', 'Free-form and general purpose tags', false, true, 40)
ON CONFLICT (slug) DO NOTHING;
-- +goose StatementEnd

-- Seed tags from legacy classifications
-- +goose StatementBegin
INSERT INTO tags (group_id, slug, fqn, name, description, color_key, source)
SELECT g.id, c.code, 'sensitivity.' || c.code, c.name, c.description, c.color_key, 'manual'
FROM classifications c
JOIN tag_groups g ON g.slug = 'sensitivity'
WHERE c.code IN ('public', 'internal', 'confidential', 'restricted')
ON CONFLICT (fqn) DO NOTHING;
-- +goose StatementEnd

-- +goose StatementBegin
INSERT INTO tags (group_id, slug, fqn, name, description, color_key, source)
SELECT g.id, 'sensitive', 'pii.sensitive', 'Sensitive', 'Contains personally identifiable information', 'red', 'manual'
FROM tag_groups g WHERE g.slug = 'pii'
ON CONFLICT (fqn) DO NOTHING;
-- +goose StatementEnd

-- +goose StatementBegin
INSERT INTO tags (group_id, slug, fqn, name, description, color_key, source)
SELECT g.id, 'non_sensitive', 'pii.non_sensitive', 'Non-Sensitive', 'Does not contain personally identifiable information', 'green', 'manual'
FROM tag_groups g WHERE g.slug = 'pii'
ON CONFLICT (fqn) DO NOTHING;
-- +goose StatementEnd

-- Backfill asset_classifications -> tag_assignments
-- +goose StatementBegin
INSERT INTO tag_assignments (id, asset_id, column_name, tag_id, source, propagated_from_asset_id, created_by, created_at)
SELECT ac.id, ac.asset_id, ac.column_name, t.id, ac.source, ac.propagated_from_asset_id, ac.created_by, ac.created_at
FROM asset_classifications ac
JOIN classifications cl ON cl.id = ac.classification_id
JOIN tags t ON (
    (cl.code = 'pii' AND t.fqn = 'pii.sensitive')
    OR (cl.code IN ('public', 'internal', 'confidential', 'restricted') AND t.fqn = 'sensitivity.' || cl.code)
)
ON CONFLICT DO NOTHING;
-- +goose StatementEnd

-- Backfill free-form asset tags -> general group
-- +goose StatementBegin
INSERT INTO tags (group_id, slug, fqn, name, description, color_key, source)
SELECT DISTINCT g.id,
       trim(both '_' from regexp_replace(lower(t.tag), '[^a-z0-9]+', '_', 'g')) AS slug,
       'general.' || trim(both '_' from regexp_replace(lower(t.tag), '[^a-z0-9]+', '_', 'g')) AS fqn,
       t.tag AS name,
       '', 'slate',
       CASE WHEN 'dbt' = ANY(a.source_origin) THEN 'dbt' ELSE 'manual' END
FROM catalog_assets a
CROSS JOIN LATERAL unnest(a.tags) AS t(tag)
JOIN tag_groups g ON g.slug = 'general'
WHERE trim(both '_' from regexp_replace(lower(t.tag), '[^a-z0-9]+', '_', 'g')) <> ''
ON CONFLICT (fqn) DO NOTHING;
-- +goose StatementEnd

-- +goose StatementBegin
INSERT INTO tag_assignments (asset_id, column_name, tag_id, source, created_by, created_at)
SELECT a.id, NULL, t.id,
       CASE WHEN 'dbt' = ANY(a.source_origin) THEN 'dbt' ELSE 'manual' END,
       NULL, now()
FROM catalog_assets a
CROSS JOIN LATERAL unnest(a.tags) AS x(tag)
JOIN tags t ON t.fqn = 'general.' || trim(both '_' from regexp_replace(lower(x.tag), '[^a-z0-9]+', '_', 'g'))
ON CONFLICT DO NOTHING;
-- +goose StatementEnd

-- Backfill free-form column tags -> general group
-- +goose StatementBegin
INSERT INTO tags (group_id, slug, fqn, name, description, color_key, source)
SELECT DISTINCT g.id,
       trim(both '_' from regexp_replace(lower(t.tag), '[^a-z0-9]+', '_', 'g')),
       'general.' || trim(both '_' from regexp_replace(lower(t.tag), '[^a-z0-9]+', '_', 'g')),
       t.tag, '', 'slate',
       CASE WHEN 'dbt' = ANY(a.source_origin) THEN 'dbt' ELSE 'manual' END
FROM catalog_columns c
JOIN catalog_assets a ON a.id = c.asset_id
CROSS JOIN LATERAL unnest(c.tags) AS t(tag)
JOIN tag_groups g ON g.slug = 'general'
WHERE trim(both '_' from regexp_replace(lower(t.tag), '[^a-z0-9]+', '_', 'g')) <> ''
ON CONFLICT (fqn) DO NOTHING;
-- +goose StatementEnd

-- +goose StatementBegin
INSERT INTO tag_assignments (asset_id, column_name, tag_id, source, created_by, created_at)
SELECT c.asset_id, c.name, t.id,
       CASE WHEN 'dbt' = ANY(a.source_origin) THEN 'dbt' ELSE 'manual' END,
       NULL, now()
FROM catalog_columns c
JOIN catalog_assets a ON a.id = c.asset_id
CROSS JOIN LATERAL unnest(c.tags) AS x(tag)
JOIN tags t ON t.fqn = 'general.' || trim(both '_' from regexp_replace(lower(x.tag), '[^a-z0-9]+', '_', 'g'))
ON CONFLICT DO NOTHING;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS tag_assignments;
DROP TABLE IF EXISTS tags;
DROP TABLE IF EXISTS tag_groups;
-- +goose StatementEnd