-- +goose Up
-- +goose StatementBegin
ALTER TABLE roles
    ADD COLUMN IF NOT EXISTS is_default BOOLEAN NOT NULL DEFAULT FALSE;

CREATE UNIQUE INDEX IF NOT EXISTS uq_roles_single_default
    ON roles (is_default)
    WHERE is_default = TRUE;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX IF EXISTS uq_roles_single_default;

ALTER TABLE roles
    DROP COLUMN IF EXISTS is_default;
-- +goose StatementEnd
