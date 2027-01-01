package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
)

func TestGlossaryGroupsDirectManagementAndColumnSearch(t *testing.T) {
	env := setupEnv(t, "development")
	adminCookies := env.login("admin@lensadata.local")

	// Zero-role user for RBAC checks
	noRoleEmail := "glossary-col-norole@lensadata.local"
	var noRoleUserID string
	createUserRec := env.do(http.MethodPost, "/api/v1/admin/users", map[string]any{
		"email":        noRoleEmail,
		"display_name": "Glossary NoRole",
		"is_active":    true,
		"bindings":     []any{},
	}, adminCookies, nil)
	if createUserRec.Code == http.StatusCreated {
		var u struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(createUserRec.Body.Bytes(), &u)
		noRoleUserID = u.ID
	}
	noroleCookies := env.login(noRoleEmail)

	var createdGroupID string
	var directTermID string
	var proposedTermID string
	svcName := "sf_colsearch_test"
	runID := "sf-colsearch-run-1"

	t.Cleanup(func() {
		ctx := context.Background()
		if directTermID != "" {
			_, _ = env.pool.Exec(ctx, `DELETE FROM business_glossary_terms WHERE id = $1::uuid`, directTermID)
		}
		if proposedTermID != "" {
			_, _ = env.pool.Exec(ctx, `DELETE FROM approval_requests WHERE target_id = $1::uuid`, proposedTermID)
			_, _ = env.pool.Exec(ctx, `DELETE FROM business_glossary_terms WHERE id = $1::uuid`, proposedTermID)
		}
		if createdGroupID != "" {
			_, _ = env.pool.Exec(ctx, `DELETE FROM glossary_groups WHERE id = $1::uuid`, createdGroupID)
		}
		_, _ = env.pool.Exec(ctx, `DELETE FROM ingestion_runs WHERE run_id = $1`, runID)
		_, _ = env.pool.Exec(ctx, `DELETE FROM catalog_assets WHERE service_name = $1`, svcName)
		_, _ = env.pool.Exec(ctx, `DELETE FROM services WHERE name = $1`, svcName)
		if noRoleUserID != "" {
			_, _ = env.pool.Exec(ctx, `DELETE FROM users WHERE id = $1::uuid`, noRoleUserID)
		}
	})

	// 1. RBAC: zero-role user gets 403 on glossary groups and column search
	if rec := env.do(http.MethodGet, "/api/v1/glossary/groups", nil, noroleCookies, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("norole GET /glossary/groups = %d, want 403", rec.Code)
	}
	if rec := env.do(http.MethodGet, "/api/v1/catalog/columns/search", nil, noroleCookies, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("norole GET /catalog/columns/search = %d, want 403", rec.Code)
	}

	// 2. Seeded 'general' system group exists and cannot be deleted (409)
	grpListRec := env.do(http.MethodGet, "/api/v1/glossary/groups", nil, adminCookies, nil)
	if grpListRec.Code != http.StatusOK {
		t.Fatalf("GET /glossary/groups = %d %s", grpListRec.Code, grpListRec.Body.String())
	}
	var grpList struct {
		Groups []struct {
			ID       string `json:"id"`
			Slug     string `json:"slug"`
			IsSystem bool   `json:"is_system"`
		} `json:"groups"`
	}
	_ = json.Unmarshal(grpListRec.Body.Bytes(), &grpList)
	var generalID string
	for _, g := range grpList.Groups {
		if g.Slug == "general" && g.IsSystem {
			generalID = g.ID
		}
	}
	if generalID == "" {
		t.Fatalf("expected seeded system group 'general', got %+v", grpList.Groups)
	}
	if delSys := env.do(http.MethodDelete, "/api/v1/glossary/groups/"+generalID, nil, adminCookies, nil); delSys.Code != http.StatusConflict {
		t.Fatalf("DELETE system group = %d, want 409", delSys.Code)
	}

	// 3. Create & patch a custom Glossary Group
	grpCreateRec := env.do(http.MethodPost, "/api/v1/glossary/groups", map[string]any{
		"name":        "Finance KPIs Test",
		"slug":        "finance-kpis-test",
		"description": "Core finance definitions",
		"color_key":   "violet",
	}, adminCookies, nil)
	if grpCreateRec.Code != http.StatusCreated {
		t.Fatalf("POST /glossary/groups = %d %s", grpCreateRec.Code, grpCreateRec.Body.String())
	}
	var createdGroup struct {
		ID   string `json:"id"`
		Slug string `json:"slug"`
	}
	_ = json.Unmarshal(grpCreateRec.Body.Bytes(), &createdGroup)
	createdGroupID = createdGroup.ID

	grpPatchRec := env.do(http.MethodPatch, "/api/v1/glossary/groups/"+createdGroupID, map[string]any{
		"description": "Updated finance definitions",
		"color_key":   "teal",
	}, adminCookies, nil)
	if grpPatchRec.Code != http.StatusOK {
		t.Fatalf("PATCH /glossary/groups = %d %s", grpPatchRec.Code, grpPatchRec.Body.String())
	}

	// 4. Direct Glossary Term create (direct: true -> approved immediately in group)
	directRec := env.do(http.MethodPost, "/api/v1/glossary/terms", map[string]any{
		"name":       "EBITDA Margin Test",
		"slug":       "ebitda-margin-test",
		"definition": "EBITDA divided by total revenue",
		"domain":     "default",
		"group_id":   createdGroupID,
		"direct":     true,
		"synonyms":   []string{"operating margin"},
	}, adminCookies, nil)
	if directRec.Code != http.StatusCreated {
		t.Fatalf("POST /glossary/terms direct = %d %s", directRec.Code, directRec.Body.String())
	}
	var directOut struct {
		TermID string `json:"term_id"`
		Status string `json:"status"`
		Term   struct {
			GroupSlug string `json:"group_slug"`
		} `json:"term"`
	}
	_ = json.Unmarshal(directRec.Body.Bytes(), &directOut)
	directTermID = directOut.TermID
	if directOut.Status != "approved" || directOut.Term.GroupSlug != "finance-kpis-test" {
		t.Fatalf("unexpected direct create response: %+v", directOut)
	}

	// Filter terms by group
	filterRec := env.do(http.MethodGet, "/api/v1/glossary/terms?group="+createdGroupID, nil, adminCookies, nil)
	if filterRec.Code != http.StatusOK {
		t.Fatalf("GET /glossary/terms?group = %d %s", filterRec.Code, filterRec.Body.String())
	}
	var termList struct {
		Total int `json:"total"`
		Terms []struct {
			ID        string `json:"id"`
			GroupSlug string `json:"group_slug"`
		} `json:"terms"`
	}
	_ = json.Unmarshal(filterRec.Body.Bytes(), &termList)
	if termList.Total != 1 || len(termList.Terms) != 1 || termList.Terms[0].ID != directTermID {
		t.Fatalf("expected 1 term in group, got %+v", termList)
	}

	// Direct PATCH term
	patchTermRec := env.do(http.MethodPatch, "/api/v1/glossary/terms/"+directTermID, map[string]any{
		"definition": "Updated EBITDA definition",
		"group_id":   generalID,
		"status":     "draft",
	}, adminCookies, nil)
	if patchTermRec.Code != http.StatusOK {
		t.Fatalf("PATCH /glossary/terms = %d %s", patchTermRec.Code, patchTermRec.Body.String())
	}
	var patchedTerm struct {
		Status    string `json:"status"`
		GroupSlug string `json:"group_slug"`
	}
	_ = json.Unmarshal(patchTermRec.Body.Bytes(), &patchedTerm)
	if patchedTerm.Status != "draft" || patchedTerm.GroupSlug != "general" {
		t.Fatalf("unexpected patched term: %+v", patchedTerm)
	}

	// Backward compatibility: POST without direct=true still creates pending_steward approval
	propRec := env.do(http.MethodPost, "/api/v1/glossary/terms", map[string]any{
		"name":       "Proposed KPI Test",
		"slug":       "proposed-kpi-test",
		"definition": "Needs steward+owner signoff",
		"domain":     "default",
		"group_id":   createdGroupID,
	}, adminCookies, nil)
	if propRec.Code != http.StatusCreated {
		t.Fatalf("POST /glossary/terms propose = %d %s", propRec.Code, propRec.Body.String())
	}
	var propOut struct {
		TermID    string `json:"term_id"`
		RequestID string `json:"request_id"`
		Status    string `json:"status"`
	}
	_ = json.Unmarshal(propRec.Body.Bytes(), &propOut)
	proposedTermID = propOut.TermID
	if propOut.Status != "pending_steward" || propOut.RequestID == "" {
		t.Fatalf("expected pending_steward proposal, got %+v", propOut)
	}

	// Direct DELETE term and custom group
	if delTerm := env.do(http.MethodDelete, "/api/v1/glossary/terms/"+directTermID, nil, adminCookies, nil); delTerm.Code != http.StatusNoContent {
		t.Fatalf("DELETE /glossary/terms = %d", delTerm.Code)
	}
	directTermID = ""
	if delGrp := env.do(http.MethodDelete, "/api/v1/glossary/groups/"+createdGroupID, nil, adminCookies, nil); delGrp.Code != http.StatusNoContent {
		t.Fatalf("DELETE /glossary/groups = %d", delGrp.Code)
	}
	createdGroupID = ""

	// 5. Column search endpoint (/api/v1/catalog/columns/search)
	svcRec := env.do(http.MethodPost, "/api/v1/services", map[string]any{
		"name":         svcName,
		"display_name": "Snowflake ColSearch Test",
		"platform":     "snowflake",
		"connection_config": map[string]any{
			"account":   "acct-test",
			"username":  "svc_user",
			"auth_type": "password",
		},
		"credentials": map[string]string{"password": "secret"},
	}, adminCookies, nil)
	if svcRec.Code != http.StatusCreated {
		t.Fatalf("create snowflake service: %d %s", svcRec.Code, svcRec.Body.String())
	}
	var sfSvc struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(svcRec.Body.Bytes(), &sfSvc)

	evRec := env.do(http.MethodPost, "/api/v1/ingestion/events", map[string]any{
		"event_type": "COMPLETE",
		"event_time": "2026-12-31T12:00:00Z",
		"producer":   "https://lensadata.local/ingestion-worker/snowflake",
		"run_id":     runID,
		"job":        map[string]string{"namespace": "snowflake://" + svcName, "name": "scan"},
		"metadata": map[string]any{
			"lensadata_snowflake": map[string]any{
				"batch_index":  0,
				"batch_total":  1,
				"is_final":     true,
				"finalize":     true,
				"service_id":   sfSvc.ID,
				"service_name": svcName,
				"scope":        map[string]any{"databases": []string{"DEV_DB"}},
				"assets": []map[string]any{
					{
						"asset_key":  svcName + ".dev_db.sch_bronze.eqt_test",
						"database":   "DEV_DB",
						"schema":     "SCH_BRONZE",
						"name":       "EQT_TEST",
						"asset_type": "table",
						"columns": []map[string]any{
							{"name": "eqt_serial_unique_xyz", "ordinal_position": 1, "data_type": "VARCHAR", "is_primary_key": true, "comment": "Unique equipment serial"},
						},
					},
				},
			},
		},
	}, nil, map[string]string{"Authorization": "Bearer " + testServiceToken})
	if evRec.Code != http.StatusAccepted {
		t.Fatalf("ingest snowflake event: %d %s", evRec.Code, evRec.Body.String())
	}

	colRec := env.do(http.MethodGet, "/api/v1/catalog/columns/search?q=eqt_serial_unique_xyz&platform=snowflake", nil, adminCookies, nil)
	if colRec.Code != http.StatusOK {
		t.Fatalf("GET /catalog/columns/search = %d %s", colRec.Code, colRec.Body.String())
	}
	var colOut struct {
		Total   int `json:"total"`
		Columns []struct {
			ColumnName   string `json:"column_name"`
			IsPrimaryKey bool   `json:"is_primary_key"`
			Platform     string `json:"platform"`
			AssetKey     string `json:"asset_key"`
		} `json:"columns"`
	}
	_ = json.Unmarshal(colRec.Body.Bytes(), &colOut)
	if colOut.Total != 1 || len(colOut.Columns) != 1 || colOut.Columns[0].ColumnName != "eqt_serial_unique_xyz" || !colOut.Columns[0].IsPrimaryKey {
		t.Fatalf("unexpected column search result: %+v", colOut)
	}
}
