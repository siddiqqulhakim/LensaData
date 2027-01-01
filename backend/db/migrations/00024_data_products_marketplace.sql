-- +goose Up
-- Milestone 3: Snowflake Internal Marketplace (Data Products)

-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS data_products (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    service_id UUID NULL REFERENCES services(id) ON DELETE SET NULL,
    source_system TEXT NOT NULL DEFAULT 'snowflake_marketplace'
        CHECK (source_system IN ('snowflake_marketplace', 'snowflake_tag_fallback')),
    global_name TEXT NOT NULL UNIQUE,
    listing_name TEXT NOT NULL,
    slug TEXT NOT NULL UNIQUE,
    title TEXT NOT NULL,
    subtitle TEXT NOT NULL DEFAULT '',
    description TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL DEFAULT 'PUBLISHED',
    distribution TEXT NOT NULL DEFAULT 'ORGANIZATION',
    owner_name TEXT NULL,
    approver_contact TEXT NULL,
    support_contact TEXT NULL,
    share_name TEXT NULL,
    domain_id UUID NULL REFERENCES domains(id) ON DELETE SET NULL,
    categories TEXT[] NOT NULL DEFAULT '{}',
    business_needs TEXT[] NOT NULL DEFAULT '{}',
    data_attributes JSONB NOT NULL DEFAULT '{}'::jsonb,
    target_accounts JSONB NOT NULL DEFAULT '[]'::jsonb,
    manifest JSONB NOT NULL DEFAULT '{}'::jsonb,
    visibility TEXT NOT NULL DEFAULT 'public'
        CHECK (visibility IN ('public', 'internal', 'restricted')),
    published_on TIMESTAMPTZ NULL,
    source_updated_at TIMESTAMPTZ NULL,
    last_seen_run_id TEXT NULL,
    deleted_in_source_at TIMESTAMPTZ NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_data_products_service_id ON data_products (service_id);
CREATE INDEX IF NOT EXISTS idx_data_products_state ON data_products (upper(state));
CREATE INDEX IF NOT EXISTS idx_data_products_domain_id ON data_products (domain_id);
CREATE INDEX IF NOT EXISTS idx_data_products_stale ON data_products (deleted_in_source_at);
CREATE INDEX IF NOT EXISTS idx_data_products_name_trgm ON data_products USING GIN (title gin_trgm_ops);
CREATE INDEX IF NOT EXISTS idx_data_products_bm25
    ON data_products USING paradedb (title, subtitle, description, listing_name, global_name, categories);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS data_product_assets (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    product_id UUID NOT NULL REFERENCES data_products(id) ON DELETE CASCADE,
    asset_id UUID NOT NULL REFERENCES catalog_assets(id) ON DELETE CASCADE,
    asset_fqn TEXT NOT NULL,
    role TEXT NOT NULL DEFAULT 'primary' CHECK (role IN ('primary', 'supporting', 'reference')),
    last_seen_run_id TEXT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_data_product_assets_pair
    ON data_product_assets (product_id, asset_id);
CREATE INDEX IF NOT EXISTS idx_data_product_assets_asset_id
    ON data_product_assets (asset_id);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS data_product_queries (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    product_id UUID NOT NULL REFERENCES data_products(id) ON DELETE CASCADE,
    title TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    sql_text TEXT NOT NULL,
    source TEXT NOT NULL DEFAULT 'snowflake_listing',
    sql_hash TEXT NOT NULL,
    display_order INT NOT NULL DEFAULT 0,
    last_seen_run_id TEXT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_data_product_queries_hash
    ON data_product_queries (product_id, source, sql_hash);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS data_product_queries;
DROP TABLE IF EXISTS data_product_assets;
DROP TABLE IF EXISTS data_products;
-- +goose StatementEnd
