package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
)

func TestDeleteServiceWithAndWithoutAssets(t *testing.T) {
	env := setupEnv(t, "development")
	adminCookies := env.login("admin@lensadata.local")

	svcKeep := "pbi_del_keep_test"
	svcPurge := "pbi_del_purge_test"
	runKeep := "pbi-del-keep-run-1"
	runPurge := "pbi-del-purge-run-1"
	stubKey := "snowflake.del_stub_db.del_stub_sch.orphan_tbl"

	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = env.pool.Exec(ctx, `DELETE FROM ingestion_runs WHERE run_id IN ($1, $2)`, runKeep, runPurge)
		_, _ = env.pool.Exec(ctx, `DELETE FROM catalog_assets WHERE service_name IN ($1, $2) OR asset_key = $3`, svcKeep, svcPurge, stubKey)
		_, _ = env.pool.Exec(ctx, `DELETE FROM services WHERE name IN ($1, $2)`, svcKeep, svcPurge)
	})

	createAndIngest := func(svcName, runID string) string {
		rec := env.do(http.MethodPost, "/api/v1/services", map[string]any{
			"name":         svcName,
			"display_name": "Delete Test " + svcName,
			"platform":     "powerbi",
			"connection_config": map[string]any{
				"tenant_id": "00000000-0000-0000-0000-000000000001",
				"client_id": "00000000-0000-0000-0000-000000000002",
			},
			"credentials": map[string]string{"client_secret": "sec"},
		}, adminCookies, nil)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create %s: %d %s", svcName, rec.Code, rec.Body.String())
		}
		var svc struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &svc)

		ev := env.do(http.MethodPost, "/api/v1/ingestion/events", map[string]any{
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
					"scope":        map[string]any{"workspaces": []string{"ws1"}},
					"assets": []map[string]any{
						{
							"asset_key":      svcName + ".ws1.dataset.ds_one",
							"workspace_slug": "ws1",
							"schema":         "dataset",
							"name":           "ds_one",
							"asset_type":     "dataset",
							"columns":        []map[string]any{{"name": "ColA", "ordinal_position": 1, "data_type": "String"}},
						},
						{
							"asset_key":      svcName + ".ws1.report.rep_one",
							"workspace_slug": "ws1",
							"schema":         "report",
							"name":           "rep_one",
							"asset_type":     "report",
						},
					},
					"edges": func() []map[string]any {
						if svcName != svcPurge {
							return []map[string]any{}
						}
						return []map[string]any{
							{
								"source_asset_key": stubKey,
								"target_asset_key": svcName + ".ws1.dataset.ds_one",
								"source_platform":  "snowflake",
								"edge_source":      "powerbi_datasource",
							},
						}
					}(),
				},
			},
		}, nil, map[string]string{"Authorization": "Bearer " + testServiceToken})
		if ev.Code != http.StatusAccepted {
			t.Fatalf("ingest %s: %d %s", svcName, ev.Code, ev.Body.String())
		}
		return svc.ID
	}

	// Case 1: default DELETE preserves assets (service_id becomes NULL)
	keepID := createAndIngest(svcKeep, runKeep)
	delKeep := env.do(http.MethodDelete, "/api/v1/services/"+keepID, nil, adminCookies, nil)
	if delKeep.Code != http.StatusOK {
		t.Fatalf("DELETE keep service: %d %s", delKeep.Code, delKeep.Body.String())
	}
	var keepResp struct {
		Deleted       bool `json:"deleted"`
		AssetsDeleted int  `json:"assets_deleted"`
	}
	_ = json.Unmarshal(delKeep.Body.Bytes(), &keepResp)
	if !keepResp.Deleted || keepResp.AssetsDeleted != 0 {
		t.Fatalf("expected deleted=true assets_deleted=0, got %+v", keepResp)
	}
	var remainingKeep int
	if err := env.pool.QueryRow(context.Background(), `SELECT count(*) FROM catalog_assets WHERE service_name = $1 AND service_id IS NULL`, svcKeep).Scan(&remainingKeep); err != nil || remainingKeep != 2 {
		t.Fatalf("expected 2 orphaned assets preserved, got %d (err=%v)", remainingKeep, err)
	}

	// Case 2: DELETE with ?delete_assets=true permanently removes assets, child rows, AND orphaned upstream stubs
	purgeID := createAndIngest(svcPurge, runPurge)
	delPurge := env.do(http.MethodDelete, "/api/v1/services/"+purgeID+"?delete_assets=true", nil, adminCookies, nil)
	if delPurge.Code != http.StatusOK {
		t.Fatalf("DELETE purge service: %d %s", delPurge.Code, delPurge.Body.String())
	}
	var purgeResp struct {
		Deleted       bool `json:"deleted"`
		AssetsDeleted int  `json:"assets_deleted"`
	}
	_ = json.Unmarshal(delPurge.Body.Bytes(), &purgeResp)
	if !purgeResp.Deleted || purgeResp.AssetsDeleted != 3 {
		t.Fatalf("expected deleted=true assets_deleted=3 (2 service assets + 1 orphaned stub), got %+v", purgeResp)
	}
	var remainingPurge int
	if err := env.pool.QueryRow(context.Background(), `SELECT count(*) FROM catalog_assets WHERE service_name = $1 OR asset_key = $2`, svcPurge, stubKey).Scan(&remainingPurge); err != nil || remainingPurge != 0 {
		t.Fatalf("expected 0 assets remaining after delete_assets=true, got %d (err=%v)", remainingPurge, err)
	}
}
