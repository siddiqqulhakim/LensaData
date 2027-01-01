-- +goose Up
-- Seed data bersifat idempotent (ON CONFLICT DO NOTHING) dan dijalankan
-- oleh cmd/migrate setelah migrasi selesai.

-- Permissions
-- +goose StatementBegin
INSERT INTO permissions (code, description) VALUES
    ('metadata:read', 'Read metadata, catalog and lineage'),
    ('metadata:write', 'Create and update metadata'),
    ('glossary:approve', 'Approve glossary terms'),
    ('ingestion:run', 'Trigger ingestion and background jobs'),
    ('admin:manage', 'Manage roles, permissions and platform administration')
ON CONFLICT (code) DO NOTHING;
-- +goose StatementEnd

-- Roles (data-driven; role baru dapat ditambahkan lewat insert SQL)
-- +goose StatementBegin
INSERT INTO roles (name, description) VALUES
    ('viewer', 'Read-only access to metadata'),
    ('custodian', 'Data custodian: operates and ingests metadata'),
    ('data_steward', 'Data steward: curates metadata and approves glossary'),
    ('data_owner', 'Data owner: accountable for data domain'),
    ('data_engineer', 'Data engineer: builds and ingests metadata'),
    ('admin', 'Platform administrator')
ON CONFLICT (name) DO NOTHING;
-- +goose StatementEnd

-- Role -> Permission mapping
-- +goose StatementBegin
INSERT INTO role_permissions (role_id, permission_id)
SELECT r.id, p.id
FROM (VALUES
    ('viewer', 'metadata:read'),
    ('custodian', 'metadata:read'),
    ('custodian', 'metadata:write'),
    ('custodian', 'ingestion:run'),
    ('data_steward', 'metadata:read'),
    ('data_steward', 'metadata:write'),
    ('data_steward', 'glossary:approve'),
    ('data_owner', 'metadata:read'),
    ('data_owner', 'metadata:write'),
    ('data_owner', 'glossary:approve'),
    ('data_engineer', 'metadata:read'),
    ('data_engineer', 'metadata:write'),
    ('data_engineer', 'ingestion:run'),
    ('admin', 'metadata:read'),
    ('admin', 'metadata:write'),
    ('admin', 'glossary:approve'),
    ('admin', 'ingestion:run'),
    ('admin', 'admin:manage')
) AS m(role_name, permission_code)
JOIN roles r ON r.name = m.role_name
JOIN permissions p ON p.code = m.permission_code
ON CONFLICT (role_id, permission_id) DO NOTHING;
-- +goose StatementEnd

-- Domains
-- +goose StatementBegin
INSERT INTO domains (slug, name, description) VALUES
    ('mining', 'Mining Operations', 'Mining operational data domain'),
    ('processing', 'Processing Plant', 'Processing plant data domain'),
    ('ops', 'Platform Operations', 'Platform operations and housekeeping'),
    ('default', 'Default Domain', 'Fallback domain')
ON CONFLICT (slug) DO NOTHING;
-- +goose StatementEnd

-- Dev users (dev-mode local login). Satu user per role + satu user tanpa role
-- untuk membuktikan default-deny.
-- +goose StatementBegin
INSERT INTO users (email, display_name) VALUES
    ('admin@lensadata.local', 'Admin User'),
    ('engineer@lensadata.local', 'Data Engineer'),
    ('custodian@lensadata.local', 'Data Custodian'),
    ('steward@lensadata.local', 'Data Steward'),
    ('owner@lensadata.local', 'Data Owner'),
    ('viewer@lensadata.local', 'Viewer User'),
    ('norole@lensadata.local', 'No Role User')
ON CONFLICT (email) DO NOTHING;
-- +goose StatementEnd

-- Bindings:
--   admin/engineer/custodian/viewer -> binding global (domain_id NULL)
--   steward/owner -> domain-scoped ke mining
--   norole -> tidak ada binding (default-deny)
-- +goose StatementBegin
INSERT INTO user_role_bindings (user_id, role_id, domain_id)
SELECT u.id, r.id, NULL
FROM (VALUES
    ('admin@lensadata.local', 'admin'),
    ('engineer@lensadata.local', 'data_engineer'),
    ('custodian@lensadata.local', 'custodian'),
    ('viewer@lensadata.local', 'viewer')
) AS m(email, role_name)
JOIN users u ON u.email = m.email
JOIN roles r ON r.name = m.role_name
ON CONFLICT (user_id, role_id, domain_id) DO NOTHING;
-- +goose StatementEnd
-- +goose StatementBegin
INSERT INTO user_role_bindings (user_id, role_id, domain_id)
SELECT u.id, r.id, d.id
FROM (VALUES
    ('steward@lensadata.local', 'data_steward'),
    ('owner@lensadata.local', 'data_owner')
) AS m(email, role_name)
JOIN users u ON u.email = m.email
JOIN roles r ON r.name = m.role_name
JOIN domains d ON d.slug = 'mining'
ON CONFLICT (user_id, role_id, domain_id) DO NOTHING;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DELETE FROM user_role_bindings
WHERE user_id IN (SELECT id FROM users WHERE email LIKE '%@lensadata.local');
DELETE FROM users WHERE email LIKE '%@lensadata.local';
DELETE FROM domains WHERE slug IN ('mining', 'processing', 'ops', 'default');
DELETE FROM role_permissions
WHERE role_id IN (SELECT id FROM roles WHERE name IN ('viewer','custodian','data_steward','data_owner','data_engineer','admin'));
DELETE FROM roles WHERE name IN ('viewer','custodian','data_steward','data_owner','data_engineer','admin');
DELETE FROM permissions WHERE code IN ('metadata:read','metadata:write','glossary:approve','ingestion:run','admin:manage');
-- +goose StatementEnd
