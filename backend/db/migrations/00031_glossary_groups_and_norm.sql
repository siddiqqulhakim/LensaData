-- +goose Up
-- Glossary Groups (mirrors tag_groups architecture) + lowercase database/schema normalization.
-- Idempotent: IF NOT EXISTS / ON CONFLICT DO NOTHING.

-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS glossary_groups (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    slug TEXT NOT NULL UNIQUE,
    name TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    color_key TEXT NOT NULL DEFAULT 'emerald',
    is_system BOOLEAN NOT NULL DEFAULT false,
    sort_order INT NOT NULL DEFAULT 100,
    created_by UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- +goose StatementEnd

-- +goose StatementBegin
INSERT INTO glossary_groups (slug, name, description, color_key, is_system, sort_order)
VALUES ('general', 'General Glossary', 'Default business glossary group', 'emerald', true, 10)
ON CONFLICT (slug) DO NOTHING;
-- +goose StatementEnd

-- +goose StatementBegin
ALTER TABLE business_glossary_terms
    ADD COLUMN IF NOT EXISTS group_id UUID NULL REFERENCES glossary_groups(id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS idx_glossary_terms_group_id ON business_glossary_terms (group_id);
-- +goose StatementEnd

-- Backfill existing glossary terms into the default General Glossary group
-- +goose StatementBegin
UPDATE business_glossary_terms
SET group_id = (SELECT id FROM glossary_groups WHERE slug = 'general' LIMIT 1)
WHERE group_id IS NULL;
-- +goose StatementEnd

-- Normalize any remaining mixed-case database_name/schema_name from legacy dbt ingests
-- +goose StatementBegin
UPDATE catalog_assets
SET database_name = lower(database_name),
    schema_name = lower(schema_name)
WHERE database_name <> lower(database_name)
   OR schema_name <> lower(schema_name);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX IF EXISTS idx_glossary_terms_group_id;
ALTER TABLE business_glossary_terms DROP COLUMN IF EXISTS group_id;
DROP TABLE IF EXISTS glossary_groups;
-- +goose StatementEnd
