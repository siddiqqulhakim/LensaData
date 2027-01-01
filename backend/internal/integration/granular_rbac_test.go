package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
)

func TestGranularRBAC_CustomRoleCRUD_Enforcement_And_AntiLockout(t *testing.T) {
	env := setupEnv(t, "development")
	ctx := context.Background()
	admin := env.login("admin@lensadata.local")

	// Seed a throwaway asset so we can test per-feature catalog endpoints cleanly.
	var assetID string
	if err := env.pool.QueryRow(ctx, `
		INSERT INTO catalog_assets (asset_key, platform, service_name, database_name, schema_name, name, asset_type, domain_id)
		SELECT 'testrbac.db.sch.tbl_audit', 'snowflake', 'testrbac', 'db', 'sch', 'tbl_audit', 'table', d.id
		FROM domains d WHERE d.slug = 'mining'
		ON CONFLICT (lower(asset_key)) DO UPDATE SET name = EXCLUDED.name
		RETURNING id::text`).Scan(&assetID); err != nil {
		t.Fatalf("seed asset: %v", err)
	}
	t.Cleanup(func() {
		_, _ = env.pool.Exec(context.Background(), `DELETE FROM users WHERE email = 'rbac-auditor@lensadata.local'`)
		_, _ = env.pool.Exec(context.Background(), `DELETE FROM roles WHERE name = 'security_auditor_test'`)
		_, _ = env.pool.Exec(context.Background(), `DELETE FROM catalog_assets WHERE id = $1::uuid`, assetID)
	})

	// 1. Catalog of permissions has >= 50 granular permissions.
	permRec := env.do(http.MethodGet, "/api/v1/admin/permissions", nil, admin, nil)
	if permRec.Code != http.StatusOK {
		t.Fatalf("GET /admin/permissions = %d", permRec.Code)
	}
	var permsResp struct {
		Permissions []struct {
			Code string `json:"code"`
		} `json:"permissions"`
	}
	_ = json.Unmarshal(permRec.Body.Bytes(), &permsResp)
	if len(permsResp.Permissions) < 50 {
		t.Fatalf("permissions count = %d, want >= 50", len(permsResp.Permissions))
	}

	// 2. Create custom role with ONLY catalog:read, catalog:security:read, audit:read (no legacy metadata:read!).
	createRoleRec := env.do(http.MethodPost, "/api/v1/admin/roles", map[string]any{
		"name":        "security_auditor_test",
		"description": "Can inspect catalog security & audit logs only",
		"permissions": []string{"catalog:read", "catalog:security:read", "audit:read"},
	}, admin, nil)
	if createRoleRec.Code != http.StatusCreated {
		t.Fatalf("POST /admin/roles = %d %s", createRoleRec.Code, createRoleRec.Body.String())
	}
	var customRole struct {
		ID          string   `json:"id"`
		Name        string   `json:"name"`
		IsSystem    bool     `json:"is_system"`
		Permissions []string `json:"permissions"`
	}
	_ = json.Unmarshal(createRoleRec.Body.Bytes(), &customRole)
	if customRole.ID == "" || customRole.IsSystem || len(customRole.Permissions) != 3 {
		t.Fatalf("unexpected custom role: %+v", customRole)
	}

	// 3. Create user bound globally to security_auditor_test.
	createUserRec := env.do(http.MethodPost, "/api/v1/admin/users", map[string]any{
		"email":        "rbac-auditor@lensadata.local",
		"display_name": "RBAC Security Auditor",
		"is_active":    true,
		"bindings":     []map[string]any{{"role_name": "security_auditor_test", "domain_id": nil}},
	}, admin, nil)
	if createUserRec.Code != http.StatusCreated {
		t.Fatalf("POST /admin/users = %d %s", createUserRec.Code, createUserRec.Body.String())
	}
	var createdUser struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(createUserRec.Body.Bytes(), &createdUser)

	auditor := env.login("rbac-auditor@lensadata.local")

	// 4. Verify granular allow vs deny!
	if rec := env.do(http.MethodGet, "/api/v1/catalog/assets", nil, auditor, nil); rec.Code != http.StatusOK {
		t.Fatalf("auditor GET /catalog/assets = %d, want 200", rec.Code)
	}
	if rec := env.do(http.MethodGet, "/api/v1/catalog/assets/"+assetID+"/security", nil, auditor, nil); rec.Code != http.StatusOK {
		t.Fatalf("auditor GET /security = %d, want 200", rec.Code)
	}
	if rec := env.do(http.MethodGet, "/api/v1/admin/overview", nil, auditor, nil); rec.Code != http.StatusOK {
		t.Fatalf("auditor GET /admin/overview (audit:read) = %d, want 200", rec.Code)
	}
	// Denied features (lacks granular permissions and lacks legacy metadata:read / admin:manage):
	if rec := env.do(http.MethodGet, "/api/v1/catalog/assets/"+assetID+"/sample-data", nil, auditor, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("auditor GET /sample-data = %d, want 403", rec.Code)
	}
	if rec := env.do(http.MethodGet, "/api/v1/catalog/assets/"+assetID+"/profile", nil, auditor, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("auditor GET /profile = %d, want 403", rec.Code)
	}
	if rec := env.do(http.MethodGet, "/api/v1/quality/scores", nil, auditor, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("auditor GET /quality/scores = %d, want 403", rec.Code)
	}
	if rec := env.do(http.MethodPost, "/api/v1/admin/nuke", map[string]any{"confirm": "NUKE"}, auditor, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("auditor POST /admin/nuke = %d, want 403", rec.Code)
	}

	// 5. Patch role to grant quality:read -> immediately takes effect!
	patchRec := env.do(http.MethodPatch, "/api/v1/admin/roles/"+customRole.ID, map[string]any{
		"permissions": []string{"catalog:read", "catalog:security:read", "audit:read", "quality:read"},
	}, admin, nil)
	if patchRec.Code != http.StatusOK {
		t.Fatalf("PATCH /admin/roles = %d %s", patchRec.Code, patchRec.Body.String())
	}
	if rec := env.do(http.MethodGet, "/api/v1/quality/scores", nil, auditor, nil); rec.Code != http.StatusOK {
		t.Fatalf("auditor GET /quality/scores after grant = %d, want 200", rec.Code)
	}

	// 6. Anti-lockout: cannot strip admin:manage from built-in admin or delete admin.
	var adminRoleID string
	if err := env.pool.QueryRow(ctx, `SELECT id::text FROM roles WHERE name = 'admin'`).Scan(&adminRoleID); err != nil {
		t.Fatalf("lookup admin role: %v", err)
	}
	if rec := env.do(http.MethodPatch, "/api/v1/admin/roles/"+adminRoleID, map[string]any{
		"permissions": []string{"catalog:read"},
	}, admin, nil); rec.Code != http.StatusConflict {
		t.Fatalf("strip admin:manage from admin = %d, want 409", rec.Code)
	}
	if rec := env.do(http.MethodDelete, "/api/v1/admin/roles/"+adminRoleID, nil, admin, nil); rec.Code != http.StatusConflict {
		t.Fatalf("delete built-in admin role = %d, want 409", rec.Code)
	}

	// 7. Cannot delete custom role while still assigned to active user; succeeds after removing user.
	if rec := env.do(http.MethodDelete, "/api/v1/admin/roles/"+customRole.ID, nil, admin, nil); rec.Code != http.StatusConflict {
		t.Fatalf("delete bound custom role = %d, want 409", rec.Code)
	}
	if rec := env.do(http.MethodDelete, "/api/v1/admin/users/"+createdUser.ID, nil, admin, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete test user = %d, want 204", rec.Code)
	}
	if rec := env.do(http.MethodDelete, "/api/v1/admin/roles/"+customRole.ID, nil, admin, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete unbound custom role = %d, want 204", rec.Code)
	}
}
