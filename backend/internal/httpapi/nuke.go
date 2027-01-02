package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"lensadata/backend/internal/auth"
)

type nukeReq struct {
	Confirm string `json:"confirm"`
}

// NukeAssetsTx removes all catalog, governance, ingestion, and configuration data
// in the caller's transaction, keeping only a minimal admin bootstrap:
//   - the acting admin user, the global `admin` role with its permissions and
//     the global admin binding (so the UI stays usable after the nuke).
//
// Everything else is deleted: catalog assets/columns/lineage/quality/profiles,
// tags/tag groups, classifications, glossary, approvals, services, ingestion
// runs + logs, river jobs, domains, and all other users/roles. Historical
// audit_logs are intentionally preserved for auditability (actor_user_id is
// set to NULL via ON DELETE SET NULL for removed users).
// Domains are removed; ingestion auto-creates the `default` fallback domain on
// demand (see resolveDomainID).
func NukeAssetsTx(ctx context.Context, tx pgx.Tx, actorID uuid.UUID) (map[string]int64, error) {
	deleted := map[string]int64{}
	exec := func(table, query string, args ...any) error {
		tag, err := tx.Exec(ctx, query, args...)
		if err != nil {
			return fmt.Errorf("%s: %w", table, err)
		}
		deleted[table] += tag.RowsAffected()
		return nil
	}

	// --- operational / governance data ---
	for _, q := range []struct{ name, sql string }{
		{"approval_steps", `DELETE FROM approval_steps`},
		{"approval_requests", `DELETE FROM approval_requests`},
		{"asset_glossary_links", `DELETE FROM asset_glossary_links`},
		{"business_glossary_terms", `DELETE FROM business_glossary_terms`},
		{"glossary_groups", `DELETE FROM glossary_groups WHERE is_system = false`},
		{"asset_classifications", `DELETE FROM asset_classifications`},
		{"asset_policies", `DELETE FROM asset_policies`},
		{"asset_grants", `DELETE FROM asset_grants`},
		{"asset_sample_data", `DELETE FROM asset_sample_data`},
		{"asset_sample_queries", `DELETE FROM asset_sample_queries`},
		{"documentation_items", `DELETE FROM documentation_items`},
		{"data_product_queries", `DELETE FROM data_product_queries`},
		{"data_product_assets", `DELETE FROM data_product_assets`},
		{"data_products", `DELETE FROM data_products`},
		{"quality_assertions", `DELETE FROM quality_assertions`},
		{"dq_current_score", `DELETE FROM dq_current_score`},
		{"asset_profiles", `DELETE FROM asset_profiles`},
		{"tag_assignments", `DELETE FROM tag_assignments`},
		{"catalog_columns", `DELETE FROM catalog_columns`},
		{"lineage_column_edges", `DELETE FROM lineage_column_edges`},
		{"lineage_edges", `DELETE FROM lineage_edges`},
		{"catalog_assets", `DELETE FROM catalog_assets`},
		{"tags", `DELETE FROM tags`},
		{"tag_groups", `DELETE FROM tag_groups WHERE is_system = false`},
		{"classifications", `DELETE FROM classifications`},
		{"ingestion_run_logs", `DELETE FROM ingestion_run_logs`},
		{"ingestion_runs", `DELETE FROM ingestion_runs`},
		{"ingestion_schedules", `DELETE FROM ingestion_schedules`},
		{"auth_oauth_states", `DELETE FROM auth_oauth_states`},
	} {
		if err := exec(q.name, q.sql); err != nil {
			return nil, err
		}
	}

	// Services have a self-referencing target_service_id (ON DELETE RESTRICT).
	if err := exec("services", `UPDATE services SET target_service_id = NULL WHERE target_service_id IS NOT NULL`); err != nil {
		return nil, err
	}
	if err := exec("services", `DELETE FROM services`); err != nil {
		return nil, err
	}
	if err := exec("river_job", `DELETE FROM river_job`); err != nil {
		return nil, err
	}

	// --- RBAC cleanup: keep actor + admin role + admin global binding ---
	if err := exec("user_role_bindings",
		`DELETE FROM user_role_bindings
		 WHERE NOT (user_id = $1 AND domain_id IS NULL
		            AND role_id = (SELECT id FROM roles WHERE name = 'admin'))`, actorID); err != nil {
		return nil, err
	}
	if err := exec("users", `DELETE FROM users WHERE id <> $1`, actorID); err != nil {
		return nil, err
	}
	if err := exec("role_permissions",
		`DELETE FROM role_permissions
		 WHERE role_id <> (SELECT id FROM roles WHERE name = 'admin')`); err != nil {
		return nil, err
	}
	if err := exec("roles", `DELETE FROM roles WHERE name <> 'admin'`); err != nil {
		return nil, err
	}
	if err := exec("permissions",
		`DELETE FROM permissions
		 WHERE id NOT IN (SELECT permission_id FROM role_permissions)`); err != nil {
		return nil, err
	}
	if err := exec("domains", `DELETE FROM domains`); err != nil {
		return nil, err
	}
	// Ensure the actor's global admin binding survived (idempotent).
	if _, err := tx.Exec(ctx, `
		INSERT INTO user_role_bindings (user_id, role_id)
		SELECT $1, r.id FROM roles r
		WHERE r.name = 'admin'
		  AND NOT EXISTS (
		      SELECT 1 FROM user_role_bindings b
		      WHERE b.user_id = $1 AND b.role_id = r.id AND b.domain_id IS NULL
		  )`, actorID); err != nil {
		return nil, fmt.Errorf("ensure admin binding: %w", err)
	}

	return deleted, nil
}

// handleAdminNuke wipes operational + configuration data (keeping only the acting
// admin's bootstrap and historical audit logs). Disabled in production unless
// ALLOW_ADMIN_NUKE=true. Requires system:nuke or admin:manage and a literal "NUKE"
// confirmation.
func (s *Server) handleAdminNuke(w http.ResponseWriter, r *http.Request) {
	if s.cfg == nil || !s.cfg.AdminNukeEnabled() {
		WriteError(w, r, http.StatusForbidden, "nuke_disabled", "Admin nuke is disabled in production unless ALLOW_ADMIN_NUKE=true")
		return
	}
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, "unauthenticated", "A valid session is required")
		return
	}
	var req nukeReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid JSON body")
		return
	}
	if strings.TrimSpace(req.Confirm) != "NUKE" {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error",
			"Confirmation required: type NUKE to confirm",
			ErrorDetail{Path: "/confirm", Message: "must equal NUKE"})
		return
	}

	ctx := r.Context()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to start transaction")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	deleted, err := NukeAssetsTx(ctx, tx, user.ID)
	if err != nil {
		s.logger.Error("admin_nuke_failed", "request_id", RequestIDFromContext(ctx), "error", err)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to nuke assets")
		return
	}
	metaJSON, _ := json.Marshal(map[string]any{"deleted": deleted})
	if _, err := tx.Exec(ctx, `
		INSERT INTO audit_logs (actor_user_id, action, resource_type, resource_id, metadata)
		VALUES ($1, 'admin.nuke_assets', 'system', 'nuke', $2::jsonb)`, pgUUID(user.ID), metaJSON); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to write audit log")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit nuke")
		return
	}

	// Best-effort cleanup of uploaded dbt artifact folders.
	if s.cfg.UploadsDir != "" {
		if entries, derr := os.ReadDir(s.cfg.UploadsDir); derr == nil {
			for _, e := range entries {
				_ = os.RemoveAll(filepath.Join(s.cfg.UploadsDir, e.Name()))
			}
		}
	}

	s.logger.Info("admin_nuke_assets", "request_id", RequestIDFromContext(ctx), "actor", user.Email, "deleted", deleted)
	WriteJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"deleted": deleted,
		"kept": map[string]any{
			"user_id":    user.ID.String(),
			"user_email": user.Email,
			"role":       "admin",
		},
	})
}
