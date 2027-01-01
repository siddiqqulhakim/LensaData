-- +goose Up
-- Fase 2 — Data Governance core & approval workflow (idempotent).

-- 1) Extend catalog_assets with governance attributes.
-- +goose StatementBegin
ALTER TABLE catalog_assets ADD COLUMN IF NOT EXISTS certification_status TEXT NOT NULL DEFAULT 'none';
ALTER TABLE catalog_assets ADD COLUMN IF NOT EXISTS tier TEXT NULL;
ALTER TABLE catalog_assets ADD COLUMN IF NOT EXISTS owner_user_id UUID NULL REFERENCES users(id) ON DELETE SET NULL;
ALTER TABLE catalog_assets ADD COLUMN IF NOT EXISTS steward_user_id UUID NULL REFERENCES users(id) ON DELETE SET NULL;
-- +goose StatementEnd

-- 2) Business glossary terms.
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS business_glossary_terms (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    slug TEXT NOT NULL UNIQUE,
    name TEXT NOT NULL,
    definition TEXT NOT NULL,
    synonyms TEXT[] NOT NULL DEFAULT '{}',
    domain_id UUID NOT NULL REFERENCES domains(id) ON DELETE RESTRICT,
    status TEXT NOT NULL DEFAULT 'draft',
    owner_user_id UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    steward_user_id UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    version INT NOT NULL DEFAULT 1,
    created_by UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_glossary_terms_domain ON business_glossary_terms (domain_id);
CREATE INDEX IF NOT EXISTS idx_glossary_terms_status ON business_glossary_terms (status);
CREATE INDEX IF NOT EXISTS idx_glossary_terms_name_trgm ON business_glossary_terms USING GIN (name gin_trgm_ops);
CREATE INDEX IF NOT EXISTS idx_glossary_terms_slug_trgm ON business_glossary_terms USING GIN (slug gin_trgm_ops);
-- +goose StatementEnd

-- ParadeDB BM25 on glossary terms (pg_search V2, no key_field).
-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_glossary_terms_bm25 ON business_glossary_terms USING paradedb (name, definition, slug, synonyms);
-- +goose StatementEnd

-- 3) Asset <-> glossary term links (optionally column-level).
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS asset_glossary_links (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    term_id UUID NOT NULL REFERENCES business_glossary_terms(id) ON DELETE CASCADE,
    asset_id UUID NOT NULL REFERENCES catalog_assets(id) ON DELETE CASCADE,
    column_name TEXT NULL,
    created_by UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE UNIQUE INDEX IF NOT EXISTS uq_asset_glossary_links
    ON asset_glossary_links (term_id, asset_id, COALESCE(column_name, ''));
CREATE INDEX IF NOT EXISTS idx_asset_glossary_links_asset ON asset_glossary_links (asset_id);
-- +goose StatementEnd

-- 4) Classifications catalog + seed.
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS classifications (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    code TEXT NOT NULL UNIQUE,
    name TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    severity INT NOT NULL DEFAULT 0,
    color_key TEXT NOT NULL DEFAULT 'gray'
);
-- +goose StatementEnd

-- +goose StatementBegin
INSERT INTO classifications (code, name, description, severity, color_key) VALUES
    ('public', 'Public', 'May be shared freely outside the organization', 0, 'green'),
    ('internal', 'Internal', 'Internal use only', 1, 'blue'),
    ('confidential', 'Confidential', 'Sensitive business data; restricted distribution', 2, 'amber'),
    ('restricted', 'Restricted', 'Highly sensitive; access limited to named individuals', 3, 'orange'),
    ('pii', 'PII', 'Personally identifiable information', 4, 'red')
ON CONFLICT (code) DO NOTHING;
-- +goose StatementEnd

-- 5) Asset / column classifications (manual + propagated).
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS asset_classifications (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    asset_id UUID NOT NULL REFERENCES catalog_assets(id) ON DELETE CASCADE,
    column_name TEXT NULL,
    classification_id UUID NOT NULL REFERENCES classifications(id) ON DELETE CASCADE,
    source TEXT NOT NULL DEFAULT 'manual',
    propagated_from_asset_id UUID NULL REFERENCES catalog_assets(id) ON DELETE SET NULL,
    created_by UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE UNIQUE INDEX IF NOT EXISTS uq_asset_classifications
    ON asset_classifications (asset_id, COALESCE(column_name, ''), classification_id, source);
CREATE INDEX IF NOT EXISTS idx_asset_classifications_asset ON asset_classifications (asset_id);
CREATE INDEX IF NOT EXISTS idx_asset_classifications_classification ON asset_classifications (classification_id);
-- +goose StatementEnd

-- 6) Approval requests (2-stage workflow).
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS approval_requests (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    request_type TEXT NOT NULL,
    target_type TEXT NOT NULL,
    target_id UUID NULL,
    domain_id UUID NOT NULL REFERENCES domains(id) ON DELETE RESTRICT,
    status TEXT NOT NULL DEFAULT 'pending_steward',
    base_version INT NULL,
    payload JSONB NOT NULL DEFAULT '{}'::jsonb,
    requested_by UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    decided_at TIMESTAMPTZ NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_approval_requests_domain_status ON approval_requests (domain_id, status);
CREATE INDEX IF NOT EXISTS idx_approval_requests_requested_by ON approval_requests (requested_by);
CREATE INDEX IF NOT EXISTS idx_approval_requests_target ON approval_requests (target_type, target_id);
CREATE INDEX IF NOT EXISTS idx_approval_requests_type ON approval_requests (request_type);
-- +goose StatementEnd

-- 7) Approval steps (data_steward -> data_owner).
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS approval_steps (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    request_id UUID NOT NULL REFERENCES approval_requests(id) ON DELETE CASCADE,
    step_order INT NOT NULL,
    required_role TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'pending',
    decided_by UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    comment TEXT NULL,
    decided_at TIMESTAMPTZ NULL,
    UNIQUE (request_id, step_order)
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_approval_steps_request ON approval_steps (request_id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS approval_steps;
DROP TABLE IF EXISTS approval_requests;
DROP TABLE IF EXISTS asset_classifications;
DROP TABLE IF EXISTS classifications;
DROP TABLE IF EXISTS asset_glossary_links;
DROP INDEX IF EXISTS idx_glossary_terms_bm25;
DROP TABLE IF EXISTS business_glossary_terms;
ALTER TABLE catalog_assets DROP COLUMN IF EXISTS owner_user_id;
ALTER TABLE catalog_assets DROP COLUMN IF EXISTS steward_user_id;
ALTER TABLE catalog_assets DROP COLUMN IF EXISTS tier;
ALTER TABLE catalog_assets DROP COLUMN IF EXISTS certification_status;
-- +goose StatementEnd
