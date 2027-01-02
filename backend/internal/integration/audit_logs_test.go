package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestAuditLogs_ExplorerExportAndHistory(t *testing.T) {
	env := setupEnv(t, "development")
	admin := env.login("admin@lensadata.local")
	viewer := env.login("viewer@lensadata.local")
	ctx := context.Background()

	// Viewer cannot access /api/v1/audit-logs, /facets, or /export.
	for _, p := range []string{"/api/v1/audit-logs", "/api/v1/audit-logs/facets", "/api/v1/audit-logs/export?format=csv"} {
		if rec := env.do(http.MethodGet, p, nil, viewer, nil); rec.Code != http.StatusForbidden {
			t.Fatalf("viewer GET %s = %d, want 403", p, rec.Code)
		}
	}

	// Create and update a service with credentials -> verify enriched audit log records diff and redacts password.
	svcName := "audit-test-svc"
	t.Cleanup(func() {
		_, _ = env.pool.Exec(context.Background(), `DELETE FROM services WHERE name = $1`, svcName)
	})
	svcID, _ := createServiceHelper(t, env, admin, map[string]any{
		"name":         svcName,
		"display_name": "Audit Test Service",
		"platform":     "snowflake",
		"connection_config": map[string]any{
			"account": "audit-acct", "username": "svc_audit", "auth_type": "password", "warehouse": "WH_OLD",
		},
		"credentials": map[string]string{"password": "top-secret-password-999"},
	})

	patchRec := env.do(http.MethodPatch, "/api/v1/services/"+svcID, map[string]any{
		"display_name": "Audit Test Service Updated",
		"connection_config": map[string]any{
			"account": "audit-acct", "username": "svc_audit", "auth_type": "password", "warehouse": "WH_NEW",
		},
		"credentials": map[string]string{"password": "new-secret-password-888"},
	}, admin, nil)
	if patchRec.Code != http.StatusOK {
		t.Fatalf("patch service = %d %s", patchRec.Code, patchRec.Body.String())
	}

	// Query filtered audit logs for this service.
	listRec := env.do(http.MethodGet, "/api/v1/audit-logs?resource_type=service&resource_id="+svcID+"&action=service.updated", nil, admin, nil)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /audit-logs = %d %s", listRec.Code, listRec.Body.String())
	}
	if strings.Contains(listRec.Body.String(), "top-secret-password-999") || strings.Contains(listRec.Body.String(), "new-secret-password-888") {
		t.Fatalf("raw password leaked into audit logs: %s", listRec.Body.String())
	}
	var listResp struct {
		Items []struct {
			Action     string          `json:"action"`
			ActorEmail *string         `json:"actor_email"`
			Status     string          `json:"status"`
			Diff       json.RawMessage `json:"diff"`
		} `json:"items"`
		Total int `json:"total"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode audit list: %v", err)
	}
	if listResp.Total < 1 || len(listResp.Items) < 1 {
		t.Fatalf("expected at least 1 service.updated audit log, got %d", listResp.Total)
	}
	entry := listResp.Items[0]
	if entry.ActorEmail == nil || *entry.ActorEmail != "admin@lensadata.local" {
		t.Fatalf("actor_email = %v, want admin@lensadata.local", entry.ActorEmail)
	}
	if entry.Status != "success" {
		t.Fatalf("status = %q, want success", entry.Status)
	}
	if !strings.Contains(string(entry.Diff), "WH_NEW") {
		t.Fatalf("expected diff to capture warehouse change, got %s", string(entry.Diff))
	}

	// Facets endpoint returns distinct actions and resource_types.
	facetsRec := env.do(http.MethodGet, "/api/v1/audit-logs/facets", nil, admin, nil)
	if facetsRec.Code != http.StatusOK {
		t.Fatalf("GET /audit-logs/facets = %d %s", facetsRec.Code, facetsRec.Body.String())
	}

	// CSV and JSON exports succeed.
	csvRec := env.do(http.MethodGet, "/api/v1/audit-logs/export?format=csv&resource_id="+svcID, nil, admin, nil)
	if csvRec.Code != http.StatusOK || !strings.Contains(csvRec.Header().Get("Content-Type"), "text/csv") {
		t.Fatalf("GET /audit-logs/export?format=csv = %d ct=%s", csvRec.Code, csvRec.Header().Get("Content-Type"))
	}
	jsonRec := env.do(http.MethodGet, "/api/v1/audit-logs/export?format=json&resource_id="+svcID, nil, admin, nil)
	if jsonRec.Code != http.StatusOK || !strings.Contains(jsonRec.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("GET /audit-logs/export?format=json = %d ct=%s", jsonRec.Code, jsonRec.Header().Get("Content-Type"))
	}

	// Append-only trigger blocks DELETE on audit_logs.
	if _, derr := env.pool.Exec(ctx, `DELETE FROM audit_logs WHERE resource_id = $1`, svcID); derr == nil {
		t.Fatalf("expected append-only trigger to block DELETE FROM audit_logs, but DELETE succeeded")
	}
}
