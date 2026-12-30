-- Reference SQL (Documentation Only — NOT executed automatically by LensaData)
-- Optional Snowflake-side DQ_CURRENT_SCORE view over DBT_TEST__AUDIT.DQ_MODEL_SCORES
-- for downstream SQL consumers querying directly inside Snowflake.
--
-- Primary source of truth in LensaData is Postgres table `public.dq_current_score`,
-- materialized automatically on every dbt ingestion run.

CREATE OR REPLACE VIEW DEV_ENT_AMMAN_DATA.DBT_TEST__AUDIT.DQ_CURRENT_SCORE AS
SELECT
    MODEL_FQN                                          AS ASSET_FQN,
    DATA_PRODUCT_CODE                                  AS DATA_PRODUCT_CODE,
    LOWER(COALESCE(NULLIF(DIMENSION, ''), 'overall'))  AS DIMENSION,
    ROUND(SCORE_PCT, 2)                                AS SCORE_PCT,
    LOWER(STATUS)                                      AS STATUS,
    TESTS_TOTAL,
    TESTS_PASSED,
    TESTS_FAILED,
    TESTS_WARNED,
    TESTS_ERROR,
    RUN_ID,
    COMPUTED_AT
FROM DEV_ENT_AMMAN_DATA.DBT_TEST__AUDIT.DQ_MODEL_SCORES
QUALIFY ROW_NUMBER() OVER (
    PARTITION BY UPPER(MODEL_FQN), LOWER(COALESCE(NULLIF(DIMENSION, ''), 'overall'))
    ORDER BY COMPUTED_AT DESC
) = 1;
