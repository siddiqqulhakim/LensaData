package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
)

func TestSecurity_PrivilegeEscalationBlocked(t *testing.T) {
	env := setupEnv(t, "development")
	ctx := context.Background()
	admin := env.login("admin@lensadata.local")

	t.Cleanup(func() {
		_, _ = env.pool.Exec(context.Background(), `DELETE FROM users WHERE email IN ('sec-user-mgr@lensadata.local', 'sec-role-mgr@lensadata.local', 'sec-victim@lensadata.local')`)
		_, _ = env.pool.Exec(context.Background(), `DELETE FROM roles WHERE name IN ('sec_user_manager', 'sec_role_manager', 'sec_escalated_role')`)
	})

	// Create two delegated non-admin roles: one with users:manage, one with roles:manage.
	r1 := env.do(http.MethodPost, "/api/v1/admin/roles", map[string]any{
		"name":        "sec_user_manager",
		"description": "Delegated user manager without admin:manage",
		"permissions": []string{"users:read", "users:manage"},
	}, admin, nil)
	if r1.Code != http.StatusCreated {
		t.Fatalf("create sec_user_manager = %d %s", r1.Code, r1.Body.String())
	}
	r2 := env.do(http.MethodPost, "/api/v1/admin/roles", map[string]any{
		"name":        "sec_role_manager",
		"description": "Delegated role manager without admin:manage",
		"permissions": []string{"roles:read", "roles:manage"},
	}, admin, nil)
	if r2.Code != http.StatusCreated {
		t.Fatalf("create sec_role_manager = %d %s", r2.Code, r2.Body.String())
	}
	var roleMgrRole struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(r2.Body.Bytes(), &roleMgrRole)

	// Admin also cannot set a custom role with admin:manage as default role.
	defPriv := env.do(http.MethodPost, "/api/v1/admin/roles", map[string]any{
		"name":        "sec_escalated_role",
		"description": "Should not be default",
		"permissions": []string{"admin:manage"},
		"is_default":  true,
	}, admin, nil)
	if defPriv.Code != http.StatusConflict {
		t.Fatalf("create privileged default role = %d, want 409", defPriv.Code)
	}

	// Create users bound to those delegated roles.
	u1 := env.do(http.MethodPost, "/api/v1/admin/users", map[string]any{
		"email":        "sec-user-mgr@lensadata.local",
		"display_name": "User Manager",
		"bindings":     []map[string]any{{"role_name": "sec_user_manager", "domain_id": nil}},
	}, admin, nil)
	if u1.Code != http.StatusCreated {
		t.Fatalf("create sec-user-mgr = %d %s", u1.Code, u1.Body.String())
	}
	var userMgr struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(u1.Body.Bytes(), &userMgr)

	u2 := env.do(http.MethodPost, "/api/v1/admin/users", map[string]any{
		"email":        "sec-role-mgr@lensadata.local",
		"display_name": "Role Manager",
		"bindings":     []map[string]any{{"role_name": "sec_role_manager", "domain_id": nil}},
	}, admin, nil)
	if u2.Code != http.StatusCreated {
		t.Fatalf("create sec-role-mgr = %d %s", u2.Code, u2.Body.String())
	}

	userMgrCookie := env.login("sec-user-mgr@lensadata.local")
	roleMgrCookie := env.login("sec-role-mgr@lensadata.local")

	// F-01a: users:manage cannot assign admin role to self via bindings or PATCH.
	if rec := env.do(http.MethodPost, "/api/v1/admin/users/"+userMgr.ID+"/bindings", map[string]any{
		"role_name": "admin", "domain_id": nil,
	}, userMgrCookie, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("users:manage self-grant admin via bindings = %d, want 403", rec.Code)
	}
	if rec := env.do(http.MethodPatch, "/api/v1/admin/users/"+userMgr.ID, map[string]any{
		"bindings": []map[string]any{{"role_name": "admin", "domain_id": nil}},
	}, userMgrCookie, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("users:manage self-grant admin via PATCH = %d, want 403", rec.Code)
	}
	if rec := env.do(http.MethodPost, "/api/v1/admin/users", map[string]any{
		"email":        "sec-victim@lensadata.local",
		"display_name": "Escalated Victim",
		"bindings":     []map[string]any{{"role_name": "admin", "domain_id": nil}},
	}, userMgrCookie, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("users:manage create admin user = %d, want 403", rec.Code)
	}

	// F-01b: roles:manage cannot grant admin:manage or system:nuke to own role or a new role.
	if rec := env.do(http.MethodPatch, "/api/v1/admin/roles/"+roleMgrRole.ID, map[string]any{
		"permissions": []string{"roles:read", "roles:manage", "admin:manage"},
	}, roleMgrCookie, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("roles:manage self-escalate via PATCH = %d, want 403", rec.Code)
	}
	if rec := env.do(http.MethodPost, "/api/v1/admin/roles", map[string]any{
		"name":        "sec_escalated_role",
		"permissions": []string{"system:nuke"},
	}, roleMgrCookie, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("roles:manage create role with system:nuke = %d, want 403", rec.Code)
	}

	// F-06: logout revokes the session token immediately server-side.
	if rec := env.do(http.MethodPost, "/api/v1/auth/logout", nil, userMgrCookie, nil); rec.Code != http.StatusOK {
		t.Fatalf("POST /auth/logout = %d, want 200", rec.Code)
	}
	if rec := env.do(http.MethodGet, "/api/v1/me", nil, userMgrCookie, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /me with logged-out cookie = %d, want 401", rec.Code)
	}

	// Suppress unused ctx warning if needed.
	_ = ctx
}

func TestSecurity_TestServiceConfigBlocksCrossTargetCredentialReuse(t *testing.T) {
	env := setupEnv(t, "development")
	admin := env.login("admin@lensadata.local")
	t.Cleanup(func() {
		_, _ = env.pool.Exec(context.Background(), `DELETE FROM services WHERE name = 'sec-sf-cred-reuse'`)
	})

	svcID, _ := createServiceHelper(t, env, admin, map[string]any{
		"name":         "sec-sf-cred-reuse",
		"display_name": "Sec SF Cred Reuse",
		"platform":     "snowflake",
		"connection_config": map[string]any{
			"account": "org-prod-acct", "username": "svc_prod", "auth_type": "password",
		},
		"credentials": map[string]string{"password": "super-secret-prod-password"},
	})

	// Attempting to reuse stored credentials against a DIFFERENT Snowflake account must be rejected (422).
	rec := env.do(http.MethodPost, "/api/v1/services/test", map[string]any{
		"service_id": svcID,
		"platform":   "snowflake",
		"connection_config": map[string]any{
			"account": "attacker-account", "username": "svc_prod", "auth_type": "password",
		},
	}, admin, nil)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("cross-account credential reuse = %d %s, want 422", rec.Code, rec.Body.String())
	}

	// Attempting to reuse stored credentials with a DIFFERENT username must also be rejected (422).
	rec2 := env.do(http.MethodPost, "/api/v1/services/test", map[string]any{
		"service_id": svcID,
		"platform":   "snowflake",
		"connection_config": map[string]any{
			"account": "org-prod-acct", "username": "other_user", "auth_type": "password",
		},
	}, admin, nil)
	if rec2.Code != http.StatusUnprocessableEntity {
		t.Fatalf("cross-username credential reuse = %d %s, want 422", rec2.Code, rec2.Body.String())
	}
}
