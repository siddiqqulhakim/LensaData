-- +goose Up
-- Milestone 2 — Materialized DQ_CURRENT_SCORE table (source of truth: dbt ingestion)
-- plus idempotent backfill from existing quality_assertions.

CREATE TABLE IF NOT EXISTS dq_current_score (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    asset_id UUID NOT NULL REFERENCES catalog_assets(id) ON DELETE CASCADE,
    asset_fqn TEXT NOT NULL,
    data_product_code TEXT NULL,
    dimension TEXT NOT NULL,
    score_pct NUMERIC(5,2) NULL,
    status TEXT NOT NULL CHECK (status IN ('pass', 'warn', 'fail', 'error', 'not_run')),
    tests_total INT NOT NULL DEFAULT 0,
    tests_passed INT NOT NULL DEFAULT 0,
    tests_failed INT NOT NULL DEFAULT 0,
    tests_warned INT NOT NULL DEFAULT 0,
    tests_error INT NOT NULL DEFAULT 0,
    tests_skipped INT NOT NULL DEFAULT 0,
    tests_not_run INT NOT NULL DEFAULT 0,
    run_id TEXT NULL,
    source_system TEXT NOT NULL DEFAULT 'dbt'
        CHECK (source_system IN ('dbt', 'manual', 'snowflake_dq_table')),
    computed_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    synced_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_dq_current_score_key
    ON dq_current_score (asset_id, lower(dimension), source_system);
CREATE INDEX IF NOT EXISTS idx_dq_current_score_fqn
    ON dq_current_score (lower(asset_fqn));
CREATE INDEX IF NOT EXISTS idx_dq_current_score_product
    ON dq_current_score (lower(data_product_code)) WHERE data_product_code IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_dq_current_score_status
    ON dq_current_score (status);
CREATE INDEX IF NOT EXISTS idx_dq_current_score_dimension
    ON dq_current_score (lower(dimension));

-- Backfill per-dimension and overall rows from existing quality_assertions.
WITH base AS (
    SELECT
        qa.asset_id,
        lower(a.asset_key) AS asset_fqn,
        NULLIF(trim(COALESCE(a.meta->>'data_product', a.meta->'dbt'->'meta'->>'data_product', '')), '') AS data_product_code,
        CASE WHEN COALESCE(NULLIF(lower(qa.source), ''), 'dbt') = 'manual' THEN 'manual' ELSE 'dbt' END AS source_system,
        lower(COALESCE(NULLIF(trim(qa.dimension), ''), 'general')) AS dim,
        lower(COALESCE(NULLIF(trim(qa.status), ''), 'not_run')) AS st,
        qa.last_run_at,
        qa.updated_at
    FROM quality_assertions qa
    JOIN catalog_assets a ON a.id = qa.asset_id
),
by_dim AS (
    SELECT
        asset_id, asset_fqn, data_product_code, source_system, dim AS dimension,
        COUNT(*)::int AS tests_total,
        COUNT(*) FILTER (WHERE st = 'pass')::int AS tests_passed,
        COUNT(*) FILTER (WHERE st = 'fail')::int AS tests_failed,
        COUNT(*) FILTER (WHERE st = 'warn')::int AS tests_warned,
        COUNT(*) FILTER (WHERE st = 'error')::int AS tests_error,
        COUNT(*) FILTER (WHERE st = 'skipped')::int AS tests_skipped,
        COUNT(*) FILTER (WHERE st IN ('not_run', 'unknown') OR st NOT IN ('pass','fail','warn','error','skipped'))::int AS tests_not_run,
        COALESCE(MAX(last_run_at), MAX(updated_at), now()) AS computed_at
    FROM base
    GROUP BY asset_id, asset_fqn, data_product_code, source_system, dim
),
overall AS (
    SELECT
        asset_id, asset_fqn, data_product_code, source_system, 'overall'::text AS dimension,
        COUNT(*)::int AS tests_total,
        COUNT(*) FILTER (WHERE st = 'pass')::int AS tests_passed,
        COUNT(*) FILTER (WHERE st = 'fail')::int AS tests_failed,
        COUNT(*) FILTER (WHERE st = 'warn')::int AS tests_warned,
        COUNT(*) FILTER (WHERE st = 'error')::int AS tests_error,
        COUNT(*) FILTER (WHERE st = 'skipped')::int AS tests_skipped,
        COUNT(*) FILTER (WHERE st IN ('not_run', 'unknown') OR st NOT IN ('pass','fail','warn','error','skipped'))::int AS tests_not_run,
        COALESCE(MAX(last_run_at), MAX(updated_at), now()) AS computed_at
    FROM base
    GROUP BY asset_id, asset_fqn, data_product_code, source_system
),
combined AS (
    SELECT * FROM by_dim
    UNION ALL
    SELECT * FROM overall
)
INSERT INTO dq_current_score (
    asset_id, asset_fqn, data_product_code, dimension, score_pct, status,
    tests_total, tests_passed, tests_failed, tests_warned, tests_error, tests_skipped, tests_not_run,
    source_system, computed_at, synced_at
)
SELECT
    asset_id,
    asset_fqn,
    data_product_code,
    dimension,
    CASE
        WHEN (tests_passed + tests_failed + tests_warned + tests_error) > 0
        THEN ROUND((tests_passed::numeric / (tests_passed + tests_failed + tests_warned + tests_error)) * 100, 2)
        ELSE NULL
    END AS score_pct,
    CASE
        WHEN tests_error > 0 THEN 'error'
        WHEN tests_failed > 0 THEN 'fail'
        WHEN tests_warned > 0 THEN 'warn'
        WHEN (tests_passed + tests_failed + tests_warned + tests_error) = 0 THEN 'not_run'
        ELSE 'pass'
    END AS status,
    tests_total, tests_passed, tests_failed, tests_warned, tests_error, tests_skipped, tests_not_run,
    source_system,
    computed_at,
    now()
FROM combined
ON CONFLICT (asset_id, lower(dimension), source_system) DO UPDATE SET
    asset_fqn = EXCLUDED.asset_fqn,
    data_product_code = EXCLUDED.data_product_code,
    score_pct = EXCLUDED.score_pct,
    status = EXCLUDED.status,
    tests_total = EXCLUDED.tests_total,
    tests_passed = EXCLUDED.tests_passed,
    tests_failed = EXCLUDED.tests_failed,
    tests_warned = EXCLUDED.tests_warned,
    tests_error = EXCLUDED.tests_error,
    tests_skipped = EXCLUDED.tests_skipped,
    tests_not_run = EXCLUDED.tests_not_run,
    computed_at = EXCLUDED.computed_at,
    synced_at = now();

-- +goose Down
DROP TABLE IF EXISTS dq_current_score;
