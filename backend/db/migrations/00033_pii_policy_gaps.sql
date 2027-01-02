-- +goose Up
-- PII Masking Policy Gap Detection & Compliance Alerts (00033).

-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS pii_policy_gaps (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    asset_id UUID NOT NULL REFERENCES catalog_assets(id) ON DELETE CASCADE,
    column_name TEXT NOT NULL,
    classification_id UUID NOT NULL REFERENCES classifications(id) ON DELETE CASCADE,
    classification_source TEXT NOT NULL DEFAULT 'manual'
        CHECK (classification_source IN ('manual', 'propagated')),
    source_asset_id UUID NULL REFERENCES catalog_assets(id) ON DELETE SET NULL,
    severity SMALLINT NOT NULL DEFAULT 2,
    gap_type TEXT NOT NULL DEFAULT 'missing_masking_policy'
        CHECK (gap_type IN ('missing_masking_policy', 'inactive_masking_policy')),
    status TEXT NOT NULL DEFAULT 'open'
        CHECK (status IN ('open', 'acknowledged', 'waived', 'resolved')),
    waiver_reason TEXT NULL,
    waived_by UUID NULL REFERENCES users(id) ON DELETE SET NULL,
    waived_until TIMESTAMPTZ NULL,
    detected_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    resolved_at TIMESTAMPTZ NULL,
    last_checked_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE UNIQUE INDEX IF NOT EXISTS uq_pii_policy_gaps_target
    ON pii_policy_gaps (asset_id, lower(column_name), classification_id);
CREATE INDEX IF NOT EXISTS idx_pii_policy_gaps_status_sev
    ON pii_policy_gaps (status, severity DESC, detected_at DESC);
CREATE INDEX IF NOT EXISTS idx_pii_policy_gaps_asset
    ON pii_policy_gaps (asset_id);
CREATE INDEX IF NOT EXISTS idx_pii_policy_gaps_waived_until
    ON pii_policy_gaps (waived_until)
    WHERE status = 'waived';
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS pii_policy_gaps;
-- +goose StatementEnd
