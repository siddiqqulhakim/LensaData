package integration

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"lensadata/backend/internal/httpapi"
)

// TestNukeAssetsTx_Rollback verifies NukeAssetsTx wipes operational/config data
// while keeping the acting admin bootstrap, without touching the shared dev DB
// (everything runs inside a transaction that is rolled back).
func TestNukeAssetsTx_Rollback(t *testing.T) {
	env := setupEnv(t, "development")
	ctx := context.Background()

	var adminID string
	if err := env.pool.QueryRow(ctx, `SELECT id::text FROM users WHERE email='admin@lensadata.local'`).Scan(&adminID); err != nil {
		t.Fatalf("lookup admin: %v", err)
	}

	tx, err := env.pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Snapshot a few counts inside the tx before nuking.
	count := func(query string) int {
		var n int
		if err := tx.QueryRow(ctx, query).Scan(&n); err != nil {
			t.Fatalf("count %q: %v", query, err)
		}
		return n
	}
	prefix := "testnuke-"
	// Seed one throwaway domain + asset inside the tx so the test is meaningful even on an empty DB.
	if _, err := tx.Exec(ctx, `INSERT INTO domains (slug, name) VALUES ($1, 'Nuke Test') ON CONFLICT (slug) DO NOTHING`, prefix+"dom"); err != nil {
		t.Fatalf("seed domain: %v", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO catalog_assets (asset_key, platform, service_name, database_name, schema_name, name, asset_type, domain_id)
		SELECT $1, 'snowflake', 'svc', 'db', 'sch', 'tbl', 'table', d.id FROM domains d WHERE d.slug = $2`,
		firstKey(prefix), prefix+"dom"); err != nil {
		t.Fatalf("seed asset: %v", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO auth_oauth_states (state, nonce, code_verifier, return_to, expires_at)
		VALUES ('test-nuke-state', 'test-nonce', 'test-verifier', '/', now() + interval '10 minutes')`); err != nil {
		t.Fatalf("seed auth_oauth_states: %v", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO audit_logs (action, resource_type, resource_id, metadata)
		VALUES ('test.nuke_preserve_audit', 'system', 'pre-nuke', '{}'::jsonb)`); err != nil {
		t.Fatalf("seed audit_logs: %v", err)
	}
	preAuditCount := count(`SELECT count(*) FROM audit_logs`)

	// Call the same function the handler uses, inside our rolled-back transaction.
	actor, perr := uuid.Parse(adminID)
	if perr != nil {
		t.Fatalf("parse admin id: %v", perr)
	}
	if _, err := httpapi.NukeAssetsTx(ctx, tx, actor); err != nil {
		t.Fatalf("nuke tx: %v", err)
	}

	// Operational tables emptied.
	for _, table := range []string{
		"catalog_assets", "catalog_columns", "lineage_edges", "lineage_column_edges",
		"asset_policies", "asset_grants", "asset_sample_data", "asset_sample_queries",
		"documentation_items", "data_product_queries", "data_product_assets", "data_products",
		"quality_assertions", "dq_current_score", "asset_profiles", "tag_assignments", "tags",
		"classifications", "asset_classifications", "pii_policy_gaps", "business_glossary_terms", "asset_glossary_links",
		"approval_requests", "approval_steps", "services", "ingestion_runs", "ingestion_run_logs",
		"auth_oauth_states", "river_job", "domains",
	} {
		if n := count(`SELECT count(*) FROM ` + table); n != 0 {
			t.Fatalf("%s has %d rows after nuke, want 0", table, n)
		}
	}

	// Non-system tag groups are removed while built-in system tag groups survive.
	if n := count(`SELECT count(*) FROM tag_groups WHERE is_system = false`); n != 0 {
		t.Fatalf("non-system tag_groups = %d after nuke, want 0", n)
	}
	if n := count(`SELECT count(*) FROM tag_groups WHERE is_system = true AND slug = 'snowflake'`); n != 1 {
		t.Fatalf("system snowflake tag_group missing after nuke")
	}

	// Audit logs must be preserved across nuke for accountability.
	if n := count(`SELECT count(*) FROM audit_logs`); n != preAuditCount {
		t.Fatalf("audit_logs count = %d after nuke, want %d (preserved)", n, preAuditCount)
	}
	if n := count(`SELECT count(*) FROM audit_logs WHERE action = 'test.nuke_preserve_audit'`); n != 1 {
		t.Fatalf("seeded audit_log row missing after nuke")
	}

	// Admin bootstrap survives: actor user + admin role + global admin binding + permissions.
	if n := count(`SELECT count(*) FROM users WHERE id = '` + adminID + `'`); n != 1 {
		t.Fatalf("actor user missing after nuke")
	}
	if n := count(`SELECT count(*) FROM users`); n != 1 {
		t.Fatalf("users = %d after nuke, want 1 (actor only)", n)
	}
	if n := count(`SELECT count(*) FROM roles WHERE name = 'admin'`); n != 1 {
		t.Fatalf("admin role missing after nuke")
	}
	if n := count(`SELECT count(*) FROM roles`); n != 1 {
		t.Fatalf("roles = %d after nuke, want 1 (admin only)", n)
	}
	if n := count(`SELECT count(*) FROM user_role_bindings WHERE user_id = '` + adminID + `'`); n != 1 {
		t.Fatalf("admin binding count = %d, want 1", n)
	}
	if n := count(`SELECT count(*) FROM role_permissions WHERE role_id = (SELECT id FROM roles WHERE name='admin')`); n < 5 {
		t.Fatalf("admin permissions = %d, want >= 5", n)
	}
	// Every permission is used by the admin role (no dangling permissions).
	if n := count(`SELECT count(*) FROM permissions p WHERE NOT EXISTS (SELECT 1 FROM role_permissions rp WHERE rp.permission_id = p.id)`); n != 0 {
		t.Fatalf("%d dangling permissions after nuke", n)
	}
}

func firstKey(prefix string) string {
	return prefix + "svc.db.sch.tbl"
}

// HTTP-level guard: non-admin forbidden, wrong confirm -> 422.
// Runs inside a transaction rollback by using the service directly is not possible
// via the router, so this uses a separate throwaway user check only (no data mutation).
func TestNukeAssets_HTTPGuards(t *testing.T) {
	env := setupEnv(t, "development")
	viewer := env.login("viewer@lensadata.local")
	admin := env.login("admin@lensadata.local")

	if rec := env.do(http.MethodPost, "/api/v1/admin/nuke", map[string]any{"confirm": "NUKE"}, viewer, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer nuke: %d, want 403", rec.Code)
	}
	if rec := env.do(http.MethodPost, "/api/v1/admin/nuke", map[string]any{"confirm": "nope"}, admin, nil); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("admin nuke wrong confirm: %d, want 422", rec.Code)
	}

	// Production environment disables /api/v1/admin/nuke by default (404 Not Found).
	prodEnv := setupEnv(t, "production")
	if rec := prodEnv.do(http.MethodPost, "/api/v1/admin/nuke", map[string]any{"confirm": "NUKE"}, admin, nil); rec.Code != http.StatusNotFound && rec.Code != http.StatusForbidden {
		t.Fatalf("production nuke without opt-in: %d, want 404 or 403", rec.Code)
	}
}
