package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
)

func TestCatalogFacetsAndMultiValueFilters(t *testing.T) {
	env := setupEnv(t, "development")
	adminCookies := env.login("admin@lensadata.local")

	// Create a temporary user with zero role bindings to verify default-deny RBAC on /catalog/facets
	noRoleEmail := "facets-norole-test@lensadata.local"
	var noRoleUserID string
	createUserRec := env.do(http.MethodPost, "/api/v1/admin/users", map[string]any{
		"email":        noRoleEmail,
		"display_name": "Facets NoRole",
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

	// RBAC check: user with no permissions must get 403 on /catalog/facets
	if rec := env.do(http.MethodGet, "/api/v1/catalog/facets", nil, noroleCookies, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("norole GET /catalog/facets = %d, want 403", rec.Code)
	}

	svcName := "pbi_facets_test"
	runID := "pbi-facets-run-1"
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = env.pool.Exec(ctx, `DELETE FROM ingestion_runs WHERE run_id = $1`, runID)
		_, _ = env.pool.Exec(ctx, `DELETE FROM catalog_assets WHERE service_name = $1`, svcName)
		_, _ = env.pool.Exec(ctx, `DELETE FROM services WHERE name = $1`, svcName)
		if noRoleUserID != "" {
			_, _ = env.pool.Exec(ctx, `DELETE FROM users WHERE id = $1::uuid`, noRoleUserID)
		}
	})

	createRec := env.do(http.MethodPost, "/api/v1/services", map[string]any{
		"name":         svcName,
		"display_name": "Power BI Facets Test",
		"platform":     "powerbi",
		"connection_config": map[string]any{
			"tenant_id": "00000000-0000-0000-0000-000000000001",
			"client_id": "00000000-0000-0000-0000-000000000002",
		},
		"credentials": map[string]string{"client_secret": "sec"},
	}, adminCookies, nil)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create service: %d %s", createRec.Code, createRec.Body.String())
	}
	var svc struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(createRec.Body.Bytes(), &svc)

	evRec := env.do(http.MethodPost, "/api/v1/ingestion/events", map[string]any{
		"event_type": "COMPLETE",
		"event_time": "2026-12-31T12:00:00Z",
		"producer":   "https://lensadata.local/ingestion-worker/powerbi",
		"run_id":     runID,
		"job":        map[string]string{"namespace": "powerbi://" + svcName, "name": "scan"},
		"metadata": map[string]any{
			"lensadata_powerbi": map[string]any{
				"batch_index":  0,
				"batch_total":  1,
				"is_final":     true,
				"finalize":     true,
				"service_id":   svc.ID,
				"service_name": svcName,
				"scope":        map[string]any{"workspaces": []string{"exec_ws"}},
				"assets": []map[string]any{
					{
						"asset_key":      svcName + ".exec_ws.dataset.rev_model",
						"workspace_slug": "exec_ws",
						"schema":         "dataset",
						"name":           "rev_model",
						"asset_type":     "dataset",
						"columns": []map[string]any{
							{"name": "Sales.Amount", "ordinal_position": 1, "data_type": "Decimal"},
							{"name": "Sales.Cost", "ordinal_position": 2, "data_type": "Decimal"},
						},
					},
					{
						"asset_key":      svcName + ".exec_ws.report.rev_report",
						"workspace_slug": "exec_ws",
						"schema":         "report",
						"name":           "rev_report",
						"asset_type":     "report",
					},
				},
			},
		},
	}, nil, map[string]string{"Authorization": "Bearer " + testServiceToken})
	if evRec.Code != http.StatusAccepted {
		t.Fatalf("ingest event: %d %s", evRec.Code, evRec.Body.String())
	}

	// 1. Check live facets scoped to this service
	facRec := env.do(http.MethodGet, "/api/v1/catalog/facets?service="+svcName, nil, adminCookies, nil)
	if facRec.Code != http.StatusOK {
		t.Fatalf("GET /catalog/facets: %d %s", facRec.Code, facRec.Body.String())
	}
	var fac struct {
		Total      int `json:"total"`
		Categories struct {
			All      int `json:"all"`
			Tables   int `json:"tables"`
			Semantic int `json:"semantic"`
			BI       int `json:"bi"`
		} `json:"categories"`
		Databases []struct {
			Value string `json:"value"`
			Count int    `json:"count"`
		} `json:"databases"`
		AssetTypes []struct {
			Value string `json:"value"`
			Count int    `json:"count"`
		} `json:"asset_types"`
	}
	if err := json.Unmarshal(facRec.Body.Bytes(), &fac); err != nil {
		t.Fatalf("decode facets: %v", err)
	}
	if fac.Total != 2 || fac.Categories.All != 2 || fac.Categories.Semantic != 1 || fac.Categories.BI != 1 {
		t.Fatalf("unexpected facet totals: %+v", fac)
	}
	if len(fac.Databases) != 1 || fac.Databases[0].Value != "exec_ws" || fac.Databases[0].Count != 2 {
		t.Fatalf("unexpected databases facet: %+v", fac.Databases)
	}

	// 2. Disjunctive check: filtering asset_type=report keeps semantic=1 and bi=1 in categories and dataset in asset_types
	facRec2 := env.do(http.MethodGet, "/api/v1/catalog/facets?service="+svcName+"&asset_type=report", nil, adminCookies, nil)
	if facRec2.Code != http.StatusOK {
		t.Fatalf("GET /catalog/facets filtered: %d %s", facRec2.Code, facRec2.Body.String())
	}
	var fac2 struct {
		Total      int `json:"total"`
		Categories struct {
			All      int `json:"all"`
			Semantic int `json:"semantic"`
			BI       int `json:"bi"`
		} `json:"categories"`
		AssetTypes []struct {
			Value string `json:"value"`
			Count int    `json:"count"`
		} `json:"asset_types"`
	}
	_ = json.Unmarshal(facRec2.Body.Bytes(), &fac2)
	if fac2.Total != 1 || fac2.Categories.All != 2 || len(fac2.AssetTypes) != 2 {
		t.Fatalf("expected disjunctive facets (total=1, categories.all=2, 2 asset_types), got %+v", fac2)
	}

	// 3. Multi-value asset_type filter + columns_desc sort
	listRec := env.do(http.MethodGet, "/api/v1/catalog/assets?service="+svcName+"&asset_type=dataset,report&sort=columns_desc", nil, adminCookies, nil)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /catalog/assets multi-value: %d %s", listRec.Code, listRec.Body.String())
	}
	var listOut struct {
		Total  int `json:"total"`
		Assets []struct {
			Name        string `json:"name"`
			ColumnCount int    `json:"column_count"`
		} `json:"assets"`
	}
	_ = json.Unmarshal(listRec.Body.Bytes(), &listOut)
	if listOut.Total != 2 || len(listOut.Assets) != 2 || listOut.Assets[0].Name != "rev_model" || listOut.Assets[0].ColumnCount != 2 {
		t.Fatalf("unexpected multi-value list output: %+v", listOut)
	}

	// 4. Verify source_origin ('dbt') surfaces as a platform facet and filters correctly even when platform='powerbi'/'snowflake'
	if _, err := env.pool.Exec(context.Background(),
		`UPDATE catalog_assets SET source_origin = ARRAY['dbt','powerbi'] WHERE service_name = $1 AND name = 'rev_model'`,
		svcName,
	); err != nil {
		t.Fatalf("update source_origin: %v", err)
	}
	dbtFacRec := env.do(http.MethodGet, "/api/v1/catalog/facets?service="+svcName, nil, adminCookies, nil)
	if dbtFacRec.Code != http.StatusOK {
		t.Fatalf("GET /catalog/facets dbt check: %d %s", dbtFacRec.Code, dbtFacRec.Body.String())
	}
	var dbtFac struct {
		PlatformsTotal int `json:"platforms_total"`
		Platforms      []struct {
			Value string `json:"value"`
			Count int    `json:"count"`
		} `json:"platforms"`
	}
	_ = json.Unmarshal(dbtFacRec.Body.Bytes(), &dbtFac)
	foundDbt := false
	for _, p := range dbtFac.Platforms {
		if p.Value == "dbt" && p.Count == 1 {
			foundDbt = true
		}
	}
	if !foundDbt || dbtFac.PlatformsTotal != 2 {
		t.Fatalf("expected dbt=1 and platforms_total=2 in facets, got %+v", dbtFac)
	}
	dbtListRec := env.do(http.MethodGet, "/api/v1/catalog/assets?service="+svcName+"&platform=dbt", nil, adminCookies, nil)
	if dbtListRec.Code != http.StatusOK {
		t.Fatalf("GET /catalog/assets?platform=dbt: %d %s", dbtListRec.Code, dbtListRec.Body.String())
	}
	var dbtList struct {
		Total int `json:"total"`
	}
	_ = json.Unmarshal(dbtListRec.Body.Bytes(), &dbtList)
	if dbtList.Total != 1 {
		t.Fatalf("expected 1 asset for platform=dbt, got %d", dbtList.Total)
	}
}
