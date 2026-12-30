package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

func TestM2_DqCurrentScoreAndLineageProvenance(t *testing.T) {
	env := setupEnv(t, "development")
	ctx := context.Background()
	admin := env.login("admin@lensadata.local")
	steward := env.login("steward@lensadata.local") // mining only
	norole := env.login("norole@lensadata.local")

	svcName := "m2_test_sf"
	cleanup := func() {
		_, _ = env.pool.Exec(ctx, `DELETE FROM catalog_assets WHERE service_name = $1`, svcName)
		_, _ = env.pool.Exec(ctx, `DELETE FROM services WHERE name = $1`, svcName)
		_, _ = env.pool.Exec(ctx, `DELETE FROM ingestion_runs WHERE run_id LIKE 'm2-%'`)
	}
	cleanup()
	t.Cleanup(cleanup)

	// Create Snowflake service
	rec := env.do(http.MethodPost, "/api/v1/services", map[string]any{
		"name":         svcName,
		"display_name": "M2 Test Snowflake",
		"platform":     "snowflake",
		"connection_config": map[string]any{
			"account":   "acct.test",
			"username":  "svc_user",
			"auth_type": "password",
		},
		"credentials": map[string]string{"password": "test-only-password"},
	}, admin, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create service: %d %s", rec.Code, rec.Body.String())
	}
	var svcResp struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &svcResp)

	ingestHeaders := map[string]string{"Authorization": "Bearer " + testServiceToken}
	now := time.Now().UTC().Format(time.RFC3339)
	srcKey := svcName + ".dev_db.sch_bronze.tbl_src"
	tgtKey := svcName + ".dev_db.sch_gold.tbl_m2_tgt"

	// 1. Multi-batch dbt ingestion: batch 0 has assets + edges; batch 1 (is_final=true) has assets=[] + quality_assertions.
	dbtBatch0 := map[string]any{
		"event_type": "RUNNING",
		"event_time": now,
		"producer":   "https://lensadata.local/test",
		"run_id":     "m2-dbt-1",
		"job":        map[string]any{"namespace": "dbt", "name": "test"},
		"metadata": map[string]any{
			"lensadata_dbt": map[string]any{
				"batch_index": 0,
				"batch_total": 2,
				"is_final":    false,
				"assets": []map[string]any{
					{
						"asset_key":   srcKey,
						"asset_type":  "source",
						"platform":    "snowflake",
						"database":    "dev_db",
						"schema":      "sch_bronze",
						"name":        "tbl_src",
						"domain_slug": "processing",
					},
					{
						"asset_key":   tgtKey,
						"asset_type":  "model",
						"platform":    "snowflake",
						"database":    "dev_db",
						"schema":      "sch_gold",
						"name":        "tbl_m2_tgt",
						"description": "dbt model description",
						"domain_slug": "processing",
						"meta":        map[string]any{"data_product": "DP01-M2", "dbt": map[string]any{"raw_code": "SELECT 1"}},
					},
				},
				"edges": []map[string]any{
					{"source_asset_key": srcKey, "target_asset_key": tgtKey},
				},
			},
		},
	}
	if rec := env.do(http.MethodPost, "/api/v1/ingestion/events", dbtBatch0, nil, ingestHeaders); rec.Code != http.StatusAccepted {
		t.Fatalf("dbt batch 0: %d %s", rec.Code, rec.Body.String())
	}

	// Batch 1: metadata-only batch (assets: []) carrying quality_assertions across 2 dimensions + unknown/skipped.
	dbtBatch1 := map[string]any{
		"event_type": "COMPLETE",
		"event_time": now,
		"producer":   "https://lensadata.local/test",
		"run_id":     "m2-dbt-1",
		"job":        map[string]any{"namespace": "dbt", "name": "test"},
		"metadata": map[string]any{
			"lensadata_dbt": map[string]any{
				"batch_index": 1,
				"batch_total": 2,
				"is_final":    true,
				"assets":      []any{},
				"edges":       []any{},
				"quality_assertions": []map[string]any{
					// completeness: 1 pass, 1 fail -> 50.00%, status=fail
					{"asset_key": tgtKey, "assertion_type": "not_null", "name": "id_not_null", "dimension": "completeness", "status": "pass", "last_run_at": now},
					{"asset_key": tgtKey, "assertion_type": "not_null", "name": "name_not_null", "dimension": "completeness", "status": "fail", "last_run_at": now},
					// uniqueness: 1 pass, 1 unknown, 1 skipped -> executed=1, score=100.00%, status=pass
					{"asset_key": tgtKey, "assertion_type": "unique", "name": "id_unique", "dimension": "uniqueness", "status": "pass", "last_run_at": now},
					{"asset_key": tgtKey, "assertion_type": "custom", "name": "u_unknown", "dimension": "uniqueness", "status": "unknown", "last_run_at": now},
					{"asset_key": tgtKey, "assertion_type": "custom", "name": "u_skipped", "dimension": "uniqueness", "status": "skipped", "last_run_at": now},
				},
			},
		},
	}
	if rec := env.do(http.MethodPost, "/api/v1/ingestion/events", dbtBatch1, nil, ingestHeaders); rec.Code != http.StatusAccepted {
		t.Fatalf("dbt batch 1: %d %s", rec.Code, rec.Body.String())
	}

	var tgtID string
	if err := env.pool.QueryRow(ctx, `SELECT id::text FROM catalog_assets WHERE asset_key = $1`, tgtKey).Scan(&tgtID); err != nil {
		t.Fatalf("lookup tgt asset: %v", err)
	}

	// 2. Verify /catalog/assets/{id}/dq-score: overall = 2/3 executed = 66.67%, status=fail; uniqueness = 100.00%, completeness = 50.00%.
	rec = env.do(http.MethodGet, "/api/v1/catalog/assets/"+tgtID+"/dq-score", nil, admin, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get dq-score: %d %s", rec.Code, rec.Body.String())
	}
	var dqResp struct {
		Overall *struct {
			ScorePct        *float64 `json:"score_pct"`
			Status          string   `json:"status"`
			TestsTotal      int      `json:"tests_total"`
			TestsPassed     int      `json:"tests_passed"`
			TestsFailed     int      `json:"tests_failed"`
			TestsNotRun     int      `json:"tests_not_run"`
			TestsSkipped    int      `json:"tests_skipped"`
			DataProductCode *string  `json:"data_product_code"`
			SourceSystem    string   `json:"source_system"`
		} `json:"overall"`
		ByDimension []struct {
			Dimension string   `json:"dimension"`
			ScorePct  *float64 `json:"score_pct"`
			Status    string   `json:"status"`
		} `json:"by_dimension"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &dqResp); err != nil {
		t.Fatalf("decode dq-score: %v", err)
	}
	if dqResp.Overall == nil || dqResp.Overall.ScorePct == nil {
		t.Fatalf("expected non-nil overall score: %+v", dqResp)
	}
	if *dqResp.Overall.ScorePct != 66.67 || dqResp.Overall.Status != "fail" || dqResp.Overall.TestsTotal != 5 || dqResp.Overall.TestsNotRun != 1 || dqResp.Overall.TestsSkipped != 1 {
		t.Fatalf("unexpected overall score: %+v (score=%.2f)", dqResp.Overall, *dqResp.Overall.ScorePct)
	}
	if dqResp.Overall.DataProductCode == nil || *dqResp.Overall.DataProductCode != "DP01-M2" {
		t.Fatalf("expected data_product_code=DP01-M2, got %v", dqResp.Overall.DataProductCode)
	}
	dimMap := map[string]float64{}
	for _, d := range dqResp.ByDimension {
		if d.ScorePct != nil {
			dimMap[d.Dimension] = *d.ScorePct
		}
	}
	if dimMap["completeness"] != 50.0 || dimMap["uniqueness"] != 100.0 {
		t.Fatalf("unexpected dimension scores: %+v", dimMap)
	}

	// 3. Domain-scoped RBAC on /quality/scores & /catalog/assets/{id}/dq-score
	if rec := env.do(http.MethodGet, "/api/v1/catalog/assets/"+tgtID+"/dq-score", nil, norole, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("norole dq-score: %d, want 403", rec.Code)
	}
	if rec := env.do(http.MethodGet, "/api/v1/catalog/assets/"+tgtID+"/dq-score", nil, steward, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("steward cross-domain dq-score: %d, want 403", rec.Code)
	}
	rec = env.do(http.MethodGet, "/api/v1/quality/scores?data_product_code=DP01-M2&dimension=overall", nil, admin, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list quality scores: %d %s", rec.Code, rec.Body.String())
	}
	var listResp struct {
		Total int `json:"total"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &listResp)
	if listResp.Total != 1 {
		t.Fatalf("expected 1 overall score for DP01-M2, got %d", listResp.Total)
	}

	// 4. Snowflake re-ingest adding multiple lineage sources on the SAME edge + external DQ score.
	// Must NOT overwrite source_system='dbt' score or dbt edge/meta.dbt, AND graph must report edge_sources[] + lineage_meta!
	sfEv := map[string]any{
		"event_type": "COMPLETE",
		"event_time": now,
		"producer":   "https://lensadata.local/test",
		"run_id":     "m2-sf-1",
		"job":        map[string]any{"namespace": "snowflake", "name": svcName},
		"metadata": map[string]any{
			"lensadata_snowflake": map[string]any{
				"batch_index":  0,
				"batch_total":  1,
				"is_final":     true,
				"finalize":     true,
				"service_id":   svcResp.ID,
				"service_name": svcName,
				"scope":        map[string]any{"databases": []string{"DEV_DB"}, "schemas": []string{}, "include_views": true},
				"assets": []map[string]any{
					{"asset_key": tgtKey, "database": "DEV_DB", "schema": "SCH_GOLD", "name": "TBL_M2_TGT", "table_type": "BASE TABLE", "asset_type": "table"},
				},
				"edges": []map[string]any{
					{"source_asset_key": srcKey, "target_asset_key": tgtKey, "edge_source": "snowflake_ddl"},
					{"source_asset_key": srcKey, "target_asset_key": tgtKey, "edge_source": "snowflake_dependency"},
					{"source_asset_key": srcKey, "target_asset_key": tgtKey, "edge_source": "snowflake_access_history"},
					{"source_asset_key": srcKey, "target_asset_key": tgtKey, "edge_source": "snowflake_get_lineage"},
				},
				"column_edges": []any{},
				"dq_scores": []map[string]any{
					{"asset_fqn": tgtKey, "dimension": "overall", "score_pct": 99.0, "status": "pass", "tests_total": 10, "tests_passed": 10},
				},
			},
		},
	}
	if rec := env.do(http.MethodPost, "/api/v1/ingestion/events", sfEv, nil, ingestHeaders); rec.Code != http.StatusAccepted {
		t.Fatalf("sf ingest m2: %d %s", rec.Code, rec.Body.String())
	}

	// Verify dbt DQ score remained intact alongside snowflake_dq_table score (and dbt has priority in /dq-score).
	rec = env.do(http.MethodGet, "/api/v1/catalog/assets/"+tgtID+"/dq-score", nil, admin, nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &dqResp)
	if dqResp.Overall == nil || dqResp.Overall.SourceSystem != "dbt" || *dqResp.Overall.ScorePct != 66.67 {
		t.Fatalf("dbt dq_current_score was overwritten by Snowflake: %+v", dqResp.Overall)
	}

	// Verify graph dedupe: 1 edge between src and tgt, winning edge_source="dbt", edge_sources contains all 5 sources, and lineage_meta present!
	rec = env.do(http.MethodGet, "/api/v1/catalog/assets/"+tgtID+"?depth=2", nil, admin, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get detail graph: %d %s", rec.Code, rec.Body.String())
	}
	var det struct {
		Graph struct {
			Edges []struct {
				EdgeSource  string   `json:"edge_source"`
				EdgeSources []string `json:"edge_sources"`
			} `json:"edges"`
			LineageMeta *struct {
				SourcesAvailable        []string `json:"sources_available"`
				AccountUsageLatencyNote string   `json:"account_usage_latency_note"`
			} `json:"lineage_meta"`
		} `json:"graph"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &det); err != nil {
		t.Fatalf("decode detail graph: %v", err)
	}
	if len(det.Graph.Edges) != 1 {
		t.Fatalf("expected 1 deduped edge, got %d", len(det.Graph.Edges))
	}
	e := det.Graph.Edges[0]
	if e.EdgeSource != "dbt" {
		t.Fatalf("expected winning edge_source=dbt, got %q", e.EdgeSource)
	}
	if len(e.EdgeSources) != 5 {
		t.Fatalf("expected 5 provenance edge_sources, got %v", e.EdgeSources)
	}
	if det.Graph.LineageMeta == nil || det.Graph.LineageMeta.AccountUsageLatencyNote == "" || len(det.Graph.LineageMeta.SourcesAvailable) != 5 {
		t.Fatalf("unexpected lineage_meta: %+v", det.Graph.LineageMeta)
	}
}
