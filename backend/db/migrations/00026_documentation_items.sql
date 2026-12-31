-- +goose Up
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS documentation_items (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    target_type TEXT NOT NULL CHECK (target_type IN ('asset', 'data_product')),
    target_id UUID NOT NULL,
    doc_type TEXT NOT NULL CHECK (doc_type IN ('markdown', 'pdf', 'hackolade_erd')),
    title TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    content_text TEXT NULL,
    content_json JSONB NULL,
    file_path TEXT NULL,
    file_name TEXT NULL,
    file_size_bytes BIGINT NULL,
    mime_type TEXT NULL,
    sort_order INT NOT NULL DEFAULT 0,
    created_by UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    updated_by UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_documentation_items_target
    ON documentation_items (target_type, target_id, sort_order, created_at);

-- Granular Apache Airflow/Superset-style resource:action permissions for Documentation.
INSERT INTO permissions (code, description) VALUES
    ('asset_docs:read', 'View documentation attached to catalog assets'),
    ('asset_docs:write', 'Create and edit documentation attached to catalog assets'),
    ('asset_docs:delete', 'Delete documentation attached to catalog assets'),
    ('marketplace_docs:read', 'View documentation attached to Marketplace data products'),
    ('marketplace_docs:write', 'Create and edit documentation attached to Marketplace data products'),
    ('marketplace_docs:delete', 'Delete documentation attached to Marketplace data products')
ON CONFLICT (code) DO NOTHING;

-- Grant granular documentation permissions to seeded roles (custom roles can pick any subset).
INSERT INTO role_permissions (role_id, permission_id)
SELECT r.id, p.id
FROM roles r
JOIN permissions p ON p.code IN (
    'asset_docs:read', 'asset_docs:write', 'asset_docs:delete',
    'marketplace_docs:read', 'marketplace_docs:write', 'marketplace_docs:delete'
)
WHERE r.name IN ('admin', 'data_owner', 'data_steward', 'data_engineer', 'custodian')
ON CONFLICT DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id)
SELECT r.id, p.id
FROM roles r
JOIN permissions p ON p.code IN ('asset_docs:read', 'marketplace_docs:read')
WHERE r.name = 'viewer'
ON CONFLICT DO NOTHING;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DELETE FROM role_permissions
WHERE permission_id IN (
    SELECT id FROM permissions WHERE code IN (
        'asset_docs:read', 'asset_docs:write', 'asset_docs:delete',
        'marketplace_docs:read', 'marketplace_docs:write', 'marketplace_docs:delete'
    )
);

DELETE FROM permissions WHERE code IN (
    'asset_docs:read', 'asset_docs:write', 'asset_docs:delete',
    'marketplace_docs:read', 'marketplace_docs:write', 'marketplace_docs:delete'
);

DROP INDEX IF EXISTS idx_documentation_items_target;
DROP TABLE IF EXISTS documentation_items;
-- +goose StatementEnd
