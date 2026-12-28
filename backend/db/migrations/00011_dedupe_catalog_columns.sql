-- +goose Up
-- Fase 3.9 — Remove case-insensitive duplicate catalog_columns created when
-- dbt manifest keys (lowercase) and Snowflake catalog keys (UPPERCASE) did not match.
-- Keep the row with the most complete metadata (data_type present), then the one
-- matching the manifest lowercase name.
-- +goose StatementBegin
DELETE FROM catalog_columns c
USING catalog_columns keep
WHERE c.asset_id = keep.asset_id
  AND lower(c.name) = lower(keep.name)
  AND c.name <> keep.name
  AND c.id <> keep.id
  AND (
      (COALESCE(keep.data_type, '') <> '' AND COALESCE(c.data_type, '') = '')
      OR ((COALESCE(keep.data_type, '') = COALESCE(c.data_type, '')) AND
          (keep.name = lower(keep.name) AND c.name <> lower(c.name)))
      OR (COALESCE(keep.data_type, '') = COALESCE(c.data_type, '')
          AND keep.name <> lower(keep.name) AND c.name <> lower(c.name) AND keep.id < c.id)
      OR (COALESCE(keep.data_type, '') = COALESCE(c.data_type, '')
          AND keep.name <> lower(keep.name) AND c.name = lower(c.name))
  );
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
-- No-op: deleted duplicate column rows cannot be reconstructed.
-- +goose StatementEnd
