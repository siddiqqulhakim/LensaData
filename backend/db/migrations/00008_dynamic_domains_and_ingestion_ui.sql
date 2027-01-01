-- +goose Up
-- Fase 3.6 — dynamic domains, editable RBAC bindings, upload-driven dbt ingestion.
-- Idempotent: IF NOT EXISTS / ADD COLUMN IF NOT EXISTS.

-- +goose StatementBegin
ALTER TABLE domains ADD COLUMN IF NOT EXISTS default_owner_user_id UUID NULL REFERENCES users(id) ON DELETE SET NULL;
ALTER TABLE domains ADD COLUMN IF NOT EXISTS default_steward_user_id UUID NULL REFERENCES users(id) ON DELETE SET NULL;
ALTER TABLE domains ADD COLUMN IF NOT EXISTS is_active BOOL NOT NULL DEFAULT TRUE;
ALTER TABLE domains ADD COLUMN IF NOT EXISTS updated_at TIMESTAMPTZ NOT NULL DEFAULT now();
-- +goose StatementEnd

-- +goose StatementBegin
ALTER TABLE ingestion_runs ADD COLUMN IF NOT EXISTS uploaded_by UUID NULL REFERENCES users(id) ON DELETE SET NULL;
ALTER TABLE ingestion_runs ADD COLUMN IF NOT EXISTS error_message TEXT NULL;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_ingestion_runs_started_at ON ingestion_runs (started_at DESC);
CREATE INDEX IF NOT EXISTS idx_ingestion_runs_status ON ingestion_runs (status);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX IF EXISTS idx_ingestion_runs_status;
DROP INDEX IF EXISTS idx_ingestion_runs_started_at;
ALTER TABLE ingestion_runs DROP COLUMN IF EXISTS error_message;
ALTER TABLE ingestion_runs DROP COLUMN IF EXISTS uploaded_by;
ALTER TABLE domains DROP COLUMN IF EXISTS updated_at;
ALTER TABLE domains DROP COLUMN IF EXISTS is_active;
ALTER TABLE domains DROP COLUMN IF EXISTS default_steward_user_id;
ALTER TABLE domains DROP COLUMN IF EXISTS default_owner_user_id;
-- +goose StatementEnd