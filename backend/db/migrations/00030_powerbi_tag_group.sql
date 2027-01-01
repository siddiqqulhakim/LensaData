-- +goose Up
-- Power BI connector: system tag group for Power BI endorsement/workspace metadata tags.
-- Idempotent: ON CONFLICT DO NOTHING.

-- +goose StatementBegin
INSERT INTO tag_groups (slug, name, description, mutually_exclusive, is_system, sort_order)
VALUES ('powerbi', 'Power BI', 'Endorsement and metadata tags ingested from Microsoft Power BI', false, true, 65)
ON CONFLICT (slug) DO NOTHING;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DELETE FROM tag_groups WHERE slug = 'powerbi' AND is_system = true;
-- +goose StatementEnd
