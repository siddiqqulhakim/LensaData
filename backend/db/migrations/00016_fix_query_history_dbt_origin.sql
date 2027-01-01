-- +goose Up
-- Fase 4C fix — Remove the bogus 'dbt' origin that query-history ingestion added
-- to non-dbt assets. Query history used upsertAsset()/UpsertStubAsset(), which
-- hardcoded source_origin=['dbt']; targets were therefore shown with the dbt
-- icon even though they were never ingested by dbt. Real dbt assets carry
-- dbt_unique_id and/or meta.dbt; only those keep 'dbt'.
-- Idempotent.

-- +goose StatementBegin
UPDATE catalog_assets
SET source_origin = array_remove(source_origin, 'dbt')
WHERE 'dbt' = ANY(source_origin)
  AND dbt_unique_id IS NULL
  AND NOT (meta ? 'dbt')
  AND COALESCE(meta->>'stub', 'false') <> 'true';
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
-- Irreversible data fix: the original (incorrect) dbt origin cannot be
-- reconstructed reliably; nothing to revert.
SELECT 1;
-- +goose StatementEnd
