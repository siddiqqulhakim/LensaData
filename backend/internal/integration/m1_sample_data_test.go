package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

func TestM1_SampleDataAndSampleQueries(t *testing.T) {
	env := setupEnv(t, "development")
	ctx := context.Background()
	admin := env.login("admin@lensadata.local")
	steward := env.login("steward@lensadata.local") // mining only
	norole := env.login("norole@lensadata.local")

	svcName := "m1_test_sf"
	cleanup := func() {
		_, _ = env.pool.Exec(ctx, `DELETE FROM catalog_assets WHERE service_name = $1`, svcName)
		_, _ = env.pool.Exec(ctx, `DELETE FROM services WHERE name = $1`, svcName)
		_, _ = env.pool.Exec(ctx, `DELETE FROM ingestion_runs WHERE run_id LIKE 'sf-m1-%'`)
	}
	cleanup()
	t.Cleanup(cleanup)

	// Create Snowflake service
	rec := env.do(http.MethodPost, "/api/v1/services", map[string]any{
		"name":         svcName,
		"display_name": "M1 Test Snowflake",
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
	assetKey := svcName + ".dev_db.sch_silver.tbl_m1_emp"

	// Ingest Snowflake asset with sample_data + sample_queries + masking policy on ah_name.
	sfEv := map[string]any{
		"event_type": "COMPLETE",
		"event_time": now,
		"producer":   "https://lensadata.local/test",
		"run_id":     "sf-m1-run-1",
		"job":        map[string]any{"namespace": "snowflake", "name": svcName},
		"metadata": map[string]any{
			"lensadata_snowflake": map[string]any{
				"batch_index":       0,
				"batch_total":       1,
				"is_final":          true,
				"finalize":          true,
				"policies_included": true,
				"service_id":        svcResp.ID,
				"service_name":      svcName,
				"scope":             map[string]any{"databases": []string{"DEV_DB"}, "schemas": []string{}, "include_views": true},
				"assets": []map[string]any{
					{
						"asset_key":               assetKey,
						"database":                "DEV_DB",
						"schema":                  "SCH_SILVER",
						"name":                    "TBL_M1_EMP",
						"table_type":              "BASE TABLE",
						"asset_type":              "table",
						"policies_included":       true,
						"sample_data_included":    true,
						"sample_queries_included": true,
						"columns": []map[string]any{
							{"name": "emp_id", "ordinal_position": 1, "data_type": "VARCHAR"},
							{"name": "ah_name", "ordinal_position": 2, "data_type": "VARCHAR"},
							{"name": "email", "ordinal_position": 3, "data_type": "VARCHAR"},
							{"name": "site", "ordinal_position": 4, "data_type": "VARCHAR"},
						},
						"policies": []map[string]any{
							{
								"policy_name":     "MP_MASK_PII_NAME",
								"policy_fqn":      "dev_db.sch_governance.mp_mask_pii_name",
								"policy_kind":     "MASKING_POLICY",
								"ref_column_name": "ah_name",
								"policy_status":   "ACTIVE",
							},
						},
						"sample_data": map[string]any{
							"columns": []map[string]any{
								{"name": "emp_id", "data_type": "VARCHAR", "is_masked": false, "redacted": false},
								{"name": "ah_name", "data_type": "VARCHAR", "is_masked": true, "redacted": false},
								{"name": "email", "data_type": "VARCHAR", "is_masked": false, "redacted": false},
								{"name": "site", "data_type": "VARCHAR", "is_masked": false, "redacted": false},
							},
							// Even if raw sensitive values somehow landed in DB, API-level redaction must mask them.
							"rows": []map[string]any{
								{"emp_id": "E001", "ah_name": "SHOULD_BE_REDACTED", "email": "secret@example.com", "site": "BATU_HIJAU"},
							},
							"row_limit":         10,
							"row_count_sampled": 1,
							"redacted_columns":  []string{},
							"warnings":          []string{},
							"sampled_at":        now,
						},
						"sample_queries": []map[string]any{
							{
								"title":           "Popular SELECT on TBL_M1_EMP",
								"description":     "From query history",
								"sql_text":        "SELECT site, COUNT(*) FROM DEV_DB.SCH_SILVER.TBL_M1_EMP GROUP BY site",
								"language":        "sql",
								"source":          "query_history",
								"execution_count": 42,
								"avg_duration_ms": 120,
								"last_executed_at": now,
							},
						},
					},
				},
				"edges":        []any{},
				"column_edges": []any{},
			},
		},
	}
	if rec := env.do(http.MethodPost, "/api/v1/ingestion/events", sfEv, nil, ingestHeaders); rec.Code != http.StatusAccepted {
		t.Fatalf("ingest m1 run 1: %d %s", rec.Code, rec.Body.String())
	}

	// Lookup asset ID & move to processing domain to verify steward (mining) gets 403.
	var assetID string
	if err := env.pool.QueryRow(ctx, `SELECT id::text FROM catalog_assets WHERE asset_key = $1`, assetKey).Scan(&assetID); err != nil {
		t.Fatalf("lookup asset: %v", err)
	}
	_, _ = env.pool.Exec(ctx, `UPDATE catalog_assets SET domain_id = (SELECT id FROM domains WHERE slug = 'processing') WHERE id = $1`, assetID)

	// Tag `email` with propagated pii.sensitive to prove API-level redaction catches propagated PII!
	_, err := env.pool.Exec(ctx, `
		INSERT INTO tag_assignments (asset_id, column_name, tag_id, source)
		SELECT $1::uuid, 'email', t.id, 'propagated'
		FROM tags t WHERE t.fqn = 'pii.sensitive'
		ON CONFLICT DO NOTHING`, assetID)
	if err != nil {
		t.Fatalf("seed propagated pii tag: %v", err)
	}

	// 1. Read sample-data as admin -> ah_name (is_masked) and email (propagated pii.sensitive) MUST be [REDACTED].
	rec = env.do(http.MethodGet, "/api/v1/catalog/assets/"+assetID+"/sample-data", nil, admin, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get sample-data: %d %s", rec.Code, rec.Body.String())
	}
	var sdResp struct {
		HasSampleData   bool             `json:"has_sample_data"`
		Rows            []map[string]any `json:"rows"`
		RedactedColumns []string         `json:"redacted_columns"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &sdResp); err != nil {
		t.Fatalf("decode sample-data: %v", err)
	}
	if !sdResp.HasSampleData || len(sdResp.Rows) != 1 {
		t.Fatalf("unexpected sample data: %+v", sdResp)
	}
	if sdResp.Rows[0]["ah_name"] != "[REDACTED]" {
		t.Fatalf("expected ah_name redacted, got %v", sdResp.Rows[0]["ah_name"])
	}
	if sdResp.Rows[0]["email"] != "[REDACTED]" {
		t.Fatalf("expected propagated PII email redacted, got %v", sdResp.Rows[0]["email"])
	}
	if sdResp.Rows[0]["site"] != "BATU_HIJAU" {
		t.Fatalf("expected non-sensitive site untouched, got %v", sdResp.Rows[0]["site"])
	}

	// Verify audit log `asset.sample_data_viewed` recorded without row data.
	var auditCount int
	_ = env.pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action = 'asset.sample_data_viewed' AND resource_id = $1`, assetID).Scan(&auditCount)
	if auditCount < 1 {
		t.Fatalf("expected asset.sample_data_viewed audit log")
	}

	// 2. RBAC checks: norole 403, steward (mining) 403 on processing asset.
	if rec := env.do(http.MethodGet, "/api/v1/catalog/assets/"+assetID+"/sample-data", nil, norole, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("norole sample-data: %d, want 403", rec.Code)
	}
	if rec := env.do(http.MethodGet, "/api/v1/catalog/assets/"+assetID+"/sample-data", nil, steward, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("steward sample-data cross-domain: %d, want 403", rec.Code)
	}

	// 3. Create manual sample query -> survives re-ingest of auto queries.
	rec = env.do(http.MethodPost, "/api/v1/catalog/assets/"+assetID+"/sample-queries", map[string]any{
		"title":       "Curated Site Summary",
		"description": "Official query for Marketplace",
		"sql_text":    "SELECT site, COUNT(*) AS cnt FROM DEV_DB.SCH_SILVER.TBL_M1_EMP GROUP BY 1",
		"is_public":   true,
	}, admin, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create manual query: %d %s", rec.Code, rec.Body.String())
	}
	var createdQ struct {
		ID       string `json:"id"`
		Source   string `json:"source"`
		IsPublic bool   `json:"is_public"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &createdQ)
	if createdQ.Source != "manual" || !createdQ.IsPublic {
		t.Fatalf("unexpected created query: %+v", createdQ)
	}

	// Re-ingest with different auto query -> old query_history cleaned up, manual survives!
	sfEv2 := map[string]any{
		"event_type": "COMPLETE",
		"event_time": now,
		"producer":   "https://lensadata.local/test",
		"run_id":     "sf-m1-run-2",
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
					{
						"asset_key":               assetKey,
						"database":                "DEV_DB",
						"schema":                  "SCH_SILVER",
						"name":                    "TBL_M1_EMP",
						"security_only":           true,
						"sample_queries_included": true,
						"sample_queries": []map[string]any{
							{
								"title":    "Starter SELECT Query",
								"sql_text": "SELECT emp_id, site FROM DEV_DB.SCH_SILVER.TBL_M1_EMP LIMIT 100;",
								"source":   "auto_template",
							},
						},
					},
				},
				"edges":        []any{},
				"column_edges": []any{},
			},
		},
	}
	if rec := env.do(http.MethodPost, "/api/v1/ingestion/events", sfEv2, nil, ingestHeaders); rec.Code != http.StatusAccepted {
		t.Fatalf("ingest m1 run 2: %d %s", rec.Code, rec.Body.String())
	}

	rec = env.do(http.MethodGet, "/api/v1/catalog/assets/"+assetID+"/sample-queries", nil, admin, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list sample queries: %d %s", rec.Code, rec.Body.String())
	}
	var sqList struct {
		Queries []struct {
			ID     string `json:"id"`
			Source string `json:"source"`
			Title  string `json:"title"`
		} `json:"queries"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &sqList)
	if len(sqList.Queries) != 2 {
		t.Fatalf("expected 2 queries (1 manual + 1 auto_template), got %d: %+v", len(sqList.Queries), sqList.Queries)
	}
	if sqList.Queries[0].Source != "manual" || sqList.Queries[1].Source != "auto_template" {
		t.Fatalf("expected manual first then auto_template, got %+v", sqList.Queries)
	}

	// Patch & Delete manual query
	rec = env.do(http.MethodPatch, "/api/v1/catalog/assets/"+assetID+"/sample-queries/"+createdQ.ID, map[string]any{
		"title":     "Updated Curated Query",
		"is_public": false,
	}, admin, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch query: %d %s", rec.Code, rec.Body.String())
	}
	if rec := env.do(http.MethodDelete, "/api/v1/catalog/assets/"+assetID+"/sample-queries/"+createdQ.ID, nil, admin, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete query: %d %s", rec.Code, rec.Body.String())
	}
}
