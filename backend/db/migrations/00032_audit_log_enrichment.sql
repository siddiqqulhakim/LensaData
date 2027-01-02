-- +goose Up
-- Comprehensive Audit Log enrichment: actor snapshots, before/after state,
-- structured field diffs, request metadata, filtering indexes, and append-only trigger.

-- +goose StatementBegin
ALTER TABLE audit_logs
    ADD COLUMN IF NOT EXISTS actor_email TEXT NULL,
    ADD COLUMN IF NOT EXISTS actor_display_name TEXT NULL,
    ADD COLUMN IF NOT EXISTS before_state JSONB NULL,
    ADD COLUMN IF NOT EXISTS after_state JSONB NULL,
    ADD COLUMN IF NOT EXISTS diff JSONB NULL,
    ADD COLUMN IF NOT EXISTS request_id TEXT NULL,
    ADD COLUMN IF NOT EXISTS ip_address TEXT NULL,
    ADD COLUMN IF NOT EXISTS user_agent TEXT NULL,
    ADD COLUMN IF NOT EXISTS status TEXT NOT NULL DEFAULT 'success';
-- +goose StatementEnd

-- Backfill actor email/display_name snapshots for historical rows where user still exists.
-- +goose StatementBegin
UPDATE audit_logs a
SET actor_email = COALESCE(a.actor_email, u.email),
    actor_display_name = COALESCE(a.actor_display_name, u.display_name)
FROM users u
WHERE a.actor_user_id = u.id
  AND (a.actor_email IS NULL OR a.actor_display_name IS NULL);
-- +goose StatementEnd

-- Composite indexes for audit log explorer filtering, pagination, and asset history.
-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_audit_logs_created_at_desc
    ON audit_logs (created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_audit_logs_action_created
    ON audit_logs (action, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_audit_logs_resource
    ON audit_logs (resource_type, resource_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_audit_logs_actor
    ON audit_logs (actor_user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_audit_logs_actor_email
    ON audit_logs (lower(actor_email), created_at DESC);
-- +goose StatementEnd

-- Append-only guard: prevent DELETE and arbitrary UPDATE on audit_logs while
-- still permitting PostgreSQL's ON DELETE SET NULL FK cascade on users(id).
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION enforce_audit_logs_append_only()
RETURNS TRIGGER
LANGUAGE plpgsql
AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        RAISE EXCEPTION 'audit_logs is append-only; deletion is forbidden'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    IF TG_OP = 'UPDATE' THEN
        -- Allow FK ON DELETE SET NULL cascade (actor_user_id -> NULL) while
        -- keeping every immutable audit field intact.
        IF OLD.actor_user_id IS NOT NULL
           AND NEW.actor_user_id IS NULL
           AND NEW.id = OLD.id
           AND NEW.action = OLD.action
           AND NEW.resource_type = OLD.resource_type
           AND NEW.resource_id IS NOT DISTINCT FROM OLD.resource_id
           AND NEW.metadata IS NOT DISTINCT FROM OLD.metadata
           AND NEW.actor_email IS NOT DISTINCT FROM OLD.actor_email
           AND NEW.actor_display_name IS NOT DISTINCT FROM OLD.actor_display_name
           AND NEW.before_state IS NOT DISTINCT FROM OLD.before_state
           AND NEW.after_state IS NOT DISTINCT FROM OLD.after_state
           AND NEW.diff IS NOT DISTINCT FROM OLD.diff
           AND NEW.request_id IS NOT DISTINCT FROM OLD.request_id
           AND NEW.ip_address IS NOT DISTINCT FROM OLD.ip_address
           AND NEW.user_agent IS NOT DISTINCT FROM OLD.user_agent
           AND NEW.status = OLD.status
           AND NEW.created_at = OLD.created_at THEN
            RETURN NEW;
        END IF;
        RAISE EXCEPTION 'audit_logs is append-only; modification is forbidden'
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
DROP TRIGGER IF EXISTS trg_audit_logs_append_only ON audit_logs;
CREATE TRIGGER trg_audit_logs_append_only
    BEFORE UPDATE OR DELETE ON audit_logs
    FOR EACH ROW
    EXECUTE FUNCTION enforce_audit_logs_append_only();
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TRIGGER IF EXISTS trg_audit_logs_append_only ON audit_logs;
DROP FUNCTION IF EXISTS enforce_audit_logs_append_only();
DROP INDEX IF EXISTS idx_audit_logs_actor_email;
DROP INDEX IF EXISTS idx_audit_logs_actor;
DROP INDEX IF EXISTS idx_audit_logs_resource;
DROP INDEX IF EXISTS idx_audit_logs_action_created;
DROP INDEX IF EXISTS idx_audit_logs_created_at_desc;
ALTER TABLE audit_logs
    DROP COLUMN IF EXISTS status,
    DROP COLUMN IF EXISTS user_agent,
    DROP COLUMN IF EXISTS ip_address,
    DROP COLUMN IF EXISTS request_id,
    DROP COLUMN IF EXISTS diff,
    DROP COLUMN IF EXISTS after_state,
    DROP COLUMN IF EXISTS before_state,
    DROP COLUMN IF EXISTS actor_display_name,
    DROP COLUMN IF EXISTS actor_email;
-- +goose StatementEnd
