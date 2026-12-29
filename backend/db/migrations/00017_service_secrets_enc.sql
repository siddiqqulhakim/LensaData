-- +goose Up
-- Fase 4B — Encrypted Snowflake credentials per service.
-- Secrets (password / private key / passphrase) are typed in the UI and stored
-- AES-256-GCM encrypted in services.secrets_enc, never returned by the API.
-- +goose StatementBegin
ALTER TABLE services ADD COLUMN IF NOT EXISTS secrets_enc BYTEA NULL;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE services DROP COLUMN IF EXISTS secrets_enc;
-- +goose StatementEnd
