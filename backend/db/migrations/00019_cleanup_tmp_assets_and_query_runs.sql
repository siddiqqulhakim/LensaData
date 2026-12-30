-- +goose Up
-- Fase 4E — Cleanup temporary dbt artifacts and legacy query_history run rows.
-- Tmp objects (__dbt_tmp / _tmp) leaked into the catalog via query-history lineage;
-- GET_LINEAGE and query-history extraction now filter them out.
-- Idempotent: DELETE statements are safe to re-run.

-- +goose StatementBegin
CREATE TEMP TABLE tmp_asset_ids ON COMMIT DROP AS
SELECT id
FROM catalog_assets
WHERE name ILIKE '%\_\_dbt\_tmp' ESCAPE '\'
   OR name ILIKE '%\_tmp' ESCAPE '\'
   OR asset_key ILIKE '%\_\_dbt\_tmp%' ESCAPE '\'
   OR asset_key ILIKE '%\_tmp%' ESCAPE '\';
-- +goose StatementEnd

-- +goose StatementBegin
DELETE FROM lineage_column_edges
WHERE from_asset_id IN (SELECT id FROM tmp_asset_ids)
   OR to_asset_id IN (SELECT id FROM tmp_asset_ids);
DELETE FROM lineage_edges
WHERE source_asset_id IN (SELECT id FROM tmp_asset_ids)
   OR target_asset_id IN (SELECT id FROM tmp_asset_ids);
DELETE FROM quality_assertions WHERE asset_id IN (SELECT id FROM tmp_asset_ids);
DELETE FROM asset_profiles WHERE asset_id IN (SELECT id FROM tmp_asset_ids);
DELETE FROM tag_assignments WHERE asset_id IN (SELECT id FROM tmp_asset_ids);
DELETE FROM asset_classifications WHERE asset_id IN (SELECT id FROM tmp_asset_ids);
DELETE FROM asset_glossary_links WHERE asset_id IN (SELECT id FROM tmp_asset_ids);
DELETE FROM catalog_columns WHERE asset_id IN (SELECT id FROM tmp_asset_ids);
DELETE FROM catalog_assets WHERE id IN (SELECT id FROM tmp_asset_ids);
-- +goose StatementEnd

-- Legacy per-batch query_history run rows are removed; query history now folds
-- into the parent Snowflake ingestion run (same run_id).
-- +goose StatementBegin
DELETE FROM ingestion_run_logs
WHERE run_id IN (SELECT run_id FROM ingestion_runs WHERE source_type = 'query_history');
DELETE FROM ingestion_runs WHERE source_type = 'query_history';
-- +goose StatementEnd

-- +goose Down
-- Data cleanup is irreversible; Down is a no-op.
-- +goose StatementBegin
SELECT 1;
-- +goose StatementEnd