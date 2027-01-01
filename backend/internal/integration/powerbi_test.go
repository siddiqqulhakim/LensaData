package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestPowerbiServiceIngestionAndLineage(t *testing.T) {
	env := setupEnv(t, "development")
	adminCookies := env.login("admin@lensadata.local")

	svcName := "powerbi_int_test"
	runID := "pbi-int-run-1"
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = env.pool.Exec(ctx, `DELETE FROM ingestion_runs WHERE run_id = $1`, runID)
		_, _ = env.pool.Exec(ctx, `DELETE FROM catalog_assets WHERE service_name = $1`, svcName)
		_, _ = env.pool.Exec(ctx, `DELETE FROM services WHERE name = $1`, svcName)
	})

	// 1. Create a Power BI service with encrypted client_secret
	createBody := map[string]any{
		"name":         svcName,
		"display_name": "Power BI Integration Test",
		"platform":     "powerbi",
		"description":  "Integration test Power BI service",
		"connection_config": map[string]any{
			"tenant_id": "00000000-0000-0000-0000-000000000001",
			"client_id": "00000000-0000-0000-0000-000000000002",
			"api_mode":  "auto",
		},
		"credentials": map[string]string{
			"client_secret": "super-secret-value",
		},
	}
	rec := env.do(http.MethodPost, "/api/v1/services", createBody, adminCookies, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create powerbi service: status=%d body=%s", rec.Code, rec.Body.String())
	}
	var svc struct {
		ID                    string          `json:"id"`
		Platform              string          `json:"platform"`
		ConnectionConfig      json.RawMessage `json:"connection_config"`
		CredentialsConfigured map[string]bool `json:"credentials_configured"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &svc); err != nil {
		t.Fatalf("decode service: %v", err)
	}
	if svc.Platform != "powerbi" {
		t.Fatalf("expected platform=powerbi, got %q", svc.Platform)
	}
	if !svc.CredentialsConfigured["client_secret"] {
		t.Fatalf("expected credentials_configured.client_secret=true")
	}
	if strings.Contains(string(svc.ConnectionConfig), "super-secret-value") {
		t.Fatalf("client_secret leaked into connection_config!")
	}

	// 2. Verify schedule creation succeeds for Power BI service
	schedRec := env.do(http.MethodPost, "/api/v1/ingestion/schedules", map[string]any{
		"service_id": svc.ID,
		"name":       "Daily Power BI Refresh",
		"cron_expr":  "0 3 * * *",
		"timezone":   "Asia/Jakarta",
	}, adminCookies, nil)
	if schedRec.Code != http.StatusCreated {
		t.Fatalf("create powerbi schedule: status=%d body=%s", schedRec.Code, schedRec.Body.String())
	}

	// 3. Post a lensadata_powerbi ingestion event with dataset -> report lineage
	eventPayload := map[string]any{
		"event_type": "COMPLETE",
		"event_time": "2026-12-31T12:00:00Z",
		"producer":   "https://lensadata.local/ingestion-worker/powerbi",
		"run_id":     runID,
		"job": map[string]string{
			"namespace": "powerbi://" + svcName,
			"name":      "powerbi_metadata_scan",
		},
		"metadata": map[string]any{
			"lensadata_powerbi": map[string]any{
				"batch_index":  0,
				"batch_total":  1,
				"is_final":     true,
				"finalize":     true,
				"service_id":   svc.ID,
				"service_name": svcName,
				"scope":        map[string]any{"workspaces": []string{"finance_ws"}},
				"assets": []map[string]any{
					{
						"asset_key":      svcName + ".finance_ws.dataset.sales_model",
						"workspace_id":   "ws-1",
						"workspace_name": "Finance WS",
						"workspace_slug": "finance_ws",
						"schema":         "dataset",
						"name":           "sales_model",
						"display_name":   "Sales Model",
						"object_id":      "ds-1",
						"asset_type":     "dataset",
						"description":    "Core sales semantic model",
						"endorsement":    "certified",
						"web_url":        "https://app.powerbi.com/groups/ws-1/datasets/ds-1",
						"columns": []map[string]any{
							{"name": "Sales.Amount", "ordinal_position": 1, "data_type": "Decimal"},
							{"name": "Sales.[Total Revenue]", "ordinal_position": 2, "data_type": "DAX Measure", "meta": map[string]any{"kind": "measure", "expression": "SUM(Sales[Amount])"}},
						},
						"tags": []string{"workspace:Finance WS"},
					},
					{
						"asset_key":      svcName + ".finance_ws.report.exec_sales",
						"workspace_id":   "ws-1",
						"workspace_name": "Finance WS",
						"workspace_slug": "finance_ws",
						"schema":         "report",
						"name":           "exec_sales",
						"display_name":   "Executive Sales Report",
						"object_id":      "rpt-1",
						"asset_type":     "report",
						"description":    "Executive monthly sales report",
						"web_url":        "https://app.powerbi.com/groups/ws-1/reports/rpt-1",
					},
				},
				"edges": []map[string]any{
					{
						"source_asset_key": svcName + ".finance_ws.dataset.sales_model",
						"target_asset_key": svcName + ".finance_ws.report.exec_sales",
						"source_platform":  "powerbi",
						"edge_source":      "powerbi_lineage",
					},
				},
			},
		},
	}
	evRec := env.do(http.MethodPost, "/api/v1/ingestion/events", eventPayload, nil, map[string]string{
		"Authorization": "Bearer " + testServiceToken,
	})
	if evRec.Code != http.StatusAccepted {
		t.Fatalf("post powerbi event: status=%d body=%s", evRec.Code, evRec.Body.String())
	}
	var evOut struct {
		Accepted       bool `json:"accepted"`
		AssetsUpserted int  `json:"assets_upserted"`
		EdgesUpserted  int  `json:"edges_upserted"`
	}
	if err := json.Unmarshal(evRec.Body.Bytes(), &evOut); err != nil {
		t.Fatalf("decode event resp: %v", err)
	}
	if !evOut.Accepted || evOut.AssetsUpserted != 2 || evOut.EdgesUpserted != 1 {
		t.Fatalf("unexpected ingestion counters: %+v", evOut)
	}

	// 4. Verify asset detail + lineage graph
	detRec := env.do(http.MethodGet, "/api/v1/catalog/assets/by-fqn/"+svcName+".finance_ws.report.exec_sales?depth=3", nil, adminCookies, nil)
	if detRec.Code != http.StatusOK {
		t.Fatalf("get powerbi report detail: status=%d body=%s", detRec.Code, detRec.Body.String())
	}
	var det struct {
		Asset struct {
			Platform  string `json:"platform"`
			AssetType string `json:"asset_type"`
		} `json:"asset"`
		Graph struct {
			Edges []struct {
				EdgeSource string `json:"edge_source"`
			} `json:"edges"`
		} `json:"graph"`
	}
	if err := json.Unmarshal(detRec.Body.Bytes(), &det); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	if det.Asset.Platform != "powerbi" || det.Asset.AssetType != "report" {
		t.Fatalf("unexpected asset: %+v", det.Asset)
	}
	if len(det.Graph.Edges) != 1 || det.Graph.Edges[0].EdgeSource != "powerbi_lineage" {
		t.Fatalf("expected 1 powerbi_lineage edge, got %+v", det.Graph.Edges)
	}
}
