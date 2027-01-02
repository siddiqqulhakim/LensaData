-- +goose Up
-- Local ParadeDB/pgvector embeddings (384-dim, intfloat/multilingual-e5-small) for zero-external-AI semantic search.

ALTER TABLE catalog_assets
    ADD COLUMN IF NOT EXISTS embedding vector(384) NULL,
    ADD COLUMN IF NOT EXISTS embedding_text_hash TEXT NULL,
    ADD COLUMN IF NOT EXISTS embedded_at TIMESTAMPTZ NULL;

ALTER TABLE catalog_columns
    ADD COLUMN IF NOT EXISTS embedding vector(384) NULL,
    ADD COLUMN IF NOT EXISTS embedding_text_hash TEXT NULL,
    ADD COLUMN IF NOT EXISTS embedded_at TIMESTAMPTZ NULL;

ALTER TABLE business_glossary_terms
    ADD COLUMN IF NOT EXISTS embedding vector(384) NULL,
    ADD COLUMN IF NOT EXISTS embedding_text_hash TEXT NULL,
    ADD COLUMN IF NOT EXISTS embedded_at TIMESTAMPTZ NULL;

ALTER TABLE tags
    ADD COLUMN IF NOT EXISTS embedding vector(384) NULL,
    ADD COLUMN IF NOT EXISTS embedding_text_hash TEXT NULL,
    ADD COLUMN IF NOT EXISTS embedded_at TIMESTAMPTZ NULL;

-- Avoid parallel HNSW index workers allocating a >64MB POSIX /dev/shm segment
-- on large existing tables (e.g. 80k+ catalog_columns) inside default Docker containers.
SET LOCAL max_parallel_maintenance_workers = 0;

CREATE INDEX IF NOT EXISTS idx_catalog_assets_embedding_hnsw
    ON catalog_assets USING hnsw (embedding vector_cosine_ops)
    WITH (m = 16, ef_construction = 64);

CREATE INDEX IF NOT EXISTS idx_catalog_columns_embedding_hnsw
    ON catalog_columns USING hnsw (embedding vector_cosine_ops)
    WITH (m = 16, ef_construction = 64);

CREATE INDEX IF NOT EXISTS idx_glossary_terms_embedding_hnsw
    ON business_glossary_terms USING hnsw (embedding vector_cosine_ops)
    WITH (m = 16, ef_construction = 64);

CREATE INDEX IF NOT EXISTS idx_tags_embedding_hnsw
    ON tags USING hnsw (embedding vector_cosine_ops)
    WITH (m = 16, ef_construction = 64);

-- +goose Down
DROP INDEX IF EXISTS idx_tags_embedding_hnsw;
DROP INDEX IF EXISTS idx_glossary_terms_embedding_hnsw;
DROP INDEX IF EXISTS idx_catalog_columns_embedding_hnsw;
DROP INDEX IF EXISTS idx_catalog_assets_embedding_hnsw;

ALTER TABLE tags
    DROP COLUMN IF EXISTS embedded_at,
    DROP COLUMN IF EXISTS embedding_text_hash,
    DROP COLUMN IF EXISTS embedding;

ALTER TABLE business_glossary_terms
    DROP COLUMN IF EXISTS embedded_at,
    DROP COLUMN IF EXISTS embedding_text_hash,
    DROP COLUMN IF EXISTS embedding;

ALTER TABLE catalog_columns
    DROP COLUMN IF EXISTS embedded_at,
    DROP COLUMN IF EXISTS embedding_text_hash,
    DROP COLUMN IF EXISTS embedding;

ALTER TABLE catalog_assets
    DROP COLUMN IF EXISTS embedded_at,
    DROP COLUMN IF EXISTS embedding_text_hash,
    DROP COLUMN IF EXISTS embedding;
