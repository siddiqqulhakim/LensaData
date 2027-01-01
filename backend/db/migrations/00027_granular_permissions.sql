-- +goose Up
-- +goose StatementBegin
-- Granular Apache Airflow / Superset-style resource:action permissions across all LensaData modules.
INSERT INTO permissions (code, description) VALUES
    -- Catalog & Assets
    ('catalog:read', 'Browse Explore and view catalog asset schema, SQL, and properties'),
    ('catalog:write', 'Edit catalog asset and column metadata, ownership, tier, and certification'),
    ('catalog:lineage:read', 'View table/column lineage graphs and impact analysis'),
    ('catalog:security:read', 'View Snowflake security info, applied policies, and grants'),
    ('catalog:profile:read', 'View asset and column profiling statistics'),
    ('catalog:sample_data:read', 'View sample data previews on catalog assets'),
    ('catalog:sample_queries:read', 'View sample queries on catalog assets'),
    ('catalog:sample_queries:write', 'Create and edit sample queries on catalog assets'),
    ('catalog:sample_queries:delete', 'Delete sample queries on catalog assets'),
    -- Marketplace
    ('marketplace:read', 'Browse published public and internal Data Products in Marketplace'),
    ('marketplace:restricted:read', 'View restricted or unpublished Data Products in allowed domains'),
    ('marketplace:sample_data:read', 'View PII-redacted sample data previews in Marketplace'),
    ('marketplace:lineage:read', 'View Data Product lineage graphs in Marketplace'),
    -- Data Quality
    ('quality:read', 'View data quality assertions, summaries, and DQ_CURRENT_SCORE'),
    ('quality:write', 'Create and update manual data quality assertions'),
    -- Governance
    ('domains:read', 'View data domains'),
    ('domains:manage', 'Create, edit, and delete data domains'),
    ('glossary:read', 'View business glossary terms and linked assets'),
    ('glossary:write', 'Propose glossary term creations, updates, and asset links'),
    ('tags:read', 'View tag groups, tags, and classifications'),
    ('tags:manage', 'Create, edit, and delete tag groups and tags'),
    ('tags:assign', 'Assign or unassign tags on catalog assets and columns'),
    ('approvals:read', 'View governance approval requests and history'),
    ('approvals:decide', 'Approve or reject pending governance approval requests'),
    ('approvals:cancel', 'Cancel governance approval requests'),
    ('scorecard:read', 'View governance scorecard and compliance metrics'),
    -- Ingestion & Connectors
    ('services:read', 'View configured Snowflake and dbt connector services'),
    ('services:manage', 'Create, edit, and delete connector services'),
    ('services:test', 'Run connector Test Connection capability probes'),
    ('ingestion:read', 'View ingestion run history and stateful progress'),
    ('ingestion:logs:read', 'View detailed ingestion run logs'),
    ('ingestion:dbt:upload', 'Upload dbt manifest, catalog, and run_results artifacts'),
    -- Administration
    ('users:read', 'View user accounts and role bindings'),
    ('users:manage', 'Create, edit, deactivate, delete users and manage role bindings'),
    ('roles:read', 'View roles and permission matrix'),
    ('roles:manage', 'Create, edit, clone, and delete custom roles and permission assignments'),
    ('audit:read', 'View platform audit logs and admin overview'),
    ('diagnostics:run', 'Trigger background diagnostic ping jobs'),
    ('system:nuke', 'Wipe operational and catalog data via Admin Nuke')
ON CONFLICT (code) DO UPDATE SET description = EXCLUDED.description;

-- Clarify legacy umbrella descriptions so admins can distinguish them in the Role Editor.
UPDATE permissions SET description = 'Legacy umbrella read across Catalog, Quality, and Governance' WHERE code = 'metadata:read';
UPDATE permissions SET description = 'Legacy umbrella write across Catalog, Quality, Glossary, and Tags' WHERE code = 'metadata:write';

-- Map granular permissions to seeded roles idempotently (preserving existing role capabilities).

-- 1. admin -> every permission
INSERT INTO role_permissions (role_id, permission_id)
SELECT r.id, p.id
FROM roles r
CROSS JOIN permissions p
WHERE r.name = 'admin'
ON CONFLICT DO NOTHING;

-- 2. viewer -> read-only permissions across Catalog, Marketplace, Quality, Governance
INSERT INTO role_permissions (role_id, permission_id)
SELECT r.id, p.id
FROM roles r
JOIN permissions p ON p.code IN (
    'catalog:read', 'catalog:lineage:read', 'catalog:security:read', 'catalog:profile:read',
    'catalog:sample_data:read', 'catalog:sample_queries:read', 'asset_docs:read',
    'marketplace:read', 'marketplace:sample_data:read', 'marketplace:lineage:read', 'marketplace_docs:read',
    'quality:read',
    'domains:read', 'glossary:read', 'tags:read', 'approvals:read', 'scorecard:read'
)
WHERE r.name = 'viewer'
ON CONFLICT DO NOTHING;

-- 3. data_owner & data_steward -> Catalog + Marketplace + Quality + Governance read/write/approve
INSERT INTO role_permissions (role_id, permission_id)
SELECT r.id, p.id
FROM roles r
JOIN permissions p ON p.code IN (
    'catalog:read', 'catalog:write', 'catalog:lineage:read', 'catalog:security:read', 'catalog:profile:read',
    'catalog:sample_data:read', 'catalog:sample_queries:read', 'catalog:sample_queries:write', 'catalog:sample_queries:delete',
    'asset_docs:read', 'asset_docs:write', 'asset_docs:delete',
    'marketplace:read', 'marketplace:restricted:read', 'marketplace:sample_data:read', 'marketplace:lineage:read',
    'marketplace_docs:read', 'marketplace_docs:write', 'marketplace_docs:delete',
    'quality:read', 'quality:write',
    'domains:read', 'glossary:read', 'glossary:write', 'glossary:approve',
    'tags:read', 'tags:manage', 'tags:assign',
    'approvals:read', 'approvals:decide', 'approvals:cancel', 'scorecard:read'
)
WHERE r.name IN ('data_owner', 'data_steward')
ON CONFLICT DO NOTHING;

-- 4. data_engineer & custodian -> Catalog + Marketplace + Quality + Governance write + Ingestion & Services
INSERT INTO role_permissions (role_id, permission_id)
SELECT r.id, p.id
FROM roles r
JOIN permissions p ON p.code IN (
    'catalog:read', 'catalog:write', 'catalog:lineage:read', 'catalog:security:read', 'catalog:profile:read',
    'catalog:sample_data:read', 'catalog:sample_queries:read', 'catalog:sample_queries:write', 'catalog:sample_queries:delete',
    'asset_docs:read', 'asset_docs:write', 'asset_docs:delete',
    'marketplace:read', 'marketplace:restricted:read', 'marketplace:sample_data:read', 'marketplace:lineage:read',
    'marketplace_docs:read', 'marketplace_docs:write', 'marketplace_docs:delete',
    'quality:read', 'quality:write',
    'domains:read', 'glossary:read', 'glossary:write',
    'tags:read', 'tags:manage', 'tags:assign',
    'approvals:read', 'approvals:cancel', 'scorecard:read',
    'services:read', 'services:manage', 'services:test',
    'ingestion:read', 'ingestion:logs:read', 'ingestion:run', 'ingestion:dbt:upload',
    'diagnostics:run'
)
WHERE r.name IN ('data_engineer', 'custodian')
ON CONFLICT DO NOTHING;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DELETE FROM role_permissions
WHERE permission_id IN (
    SELECT id FROM permissions WHERE code IN (
        'catalog:read', 'catalog:write', 'catalog:lineage:read', 'catalog:security:read',
        'catalog:profile:read', 'catalog:sample_data:read', 'catalog:sample_queries:read',
        'catalog:sample_queries:write', 'catalog:sample_queries:delete',
        'marketplace:read', 'marketplace:restricted:read', 'marketplace:sample_data:read', 'marketplace:lineage:read',
        'quality:read', 'quality:write',
        'domains:read', 'domains:manage', 'glossary:read', 'glossary:write',
        'tags:read', 'tags:manage', 'tags:assign',
        'approvals:read', 'approvals:decide', 'approvals:cancel', 'scorecard:read',
        'services:read', 'services:manage', 'services:test',
        'ingestion:read', 'ingestion:logs:read', 'ingestion:dbt:upload',
        'users:read', 'users:manage', 'roles:read', 'roles:manage',
        'audit:read', 'diagnostics:run', 'system:nuke'
    )
);

DELETE FROM permissions WHERE code IN (
    'catalog:read', 'catalog:write', 'catalog:lineage:read', 'catalog:security:read',
    'catalog:profile:read', 'catalog:sample_data:read', 'catalog:sample_queries:read',
    'catalog:sample_queries:write', 'catalog:sample_queries:delete',
    'marketplace:read', 'marketplace:restricted:read', 'marketplace:sample_data:read', 'marketplace:lineage:read',
    'quality:read', 'quality:write',
    'domains:read', 'domains:manage', 'glossary:read', 'glossary:write',
    'tags:read', 'tags:manage', 'tags:assign',
    'approvals:read', 'approvals:decide', 'approvals:cancel', 'scorecard:read',
    'services:read', 'services:manage', 'services:test',
    'ingestion:read', 'ingestion:logs:read', 'ingestion:dbt:upload',
    'users:read', 'users:manage', 'roles:read', 'roles:manage',
    'audit:read', 'diagnostics:run', 'system:nuke'
);
-- +goose StatementEnd
