package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

func TestM0_SemanticViewSecurityAndPolicies(t *testing.T) {
	env := setupEnv(t, "development")
	ctx := context.Background()
	admin := env.login("admin@lensadata.local")
	norole := env.login("norole@lensadata.local")
	steward := env.login("steward@lensadata.local") // mining only

	svcName := "m0_test_sf"
	// Clean up any leftover data from prior runs.
	cleanup := func() {
		_, _ = env.pool.Exec(ctx, `DELETE FROM catalog_assets WHERE service_name = $1`, svcName)
		_, _ = env.pool.Exec(ctx, `DELETE FROM services WHERE name = $1`, svcName)
		_, _ = env.pool.Exec(ctx, `DELETE FROM ingestion_runs WHERE run_id LIKE 'sf-m0-%'`)
	}
	cleanup()
	t.Cleanup(cleanup)

	// Create a Snowflake service.
	rec := env.do(http.MethodPost, "/api/v1/services", map[string]any{
		"name":         svcName,
		"display_name": "M0 Test Snowflake",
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
	if err := json.Unmarshal(rec.Body.Bytes(), &svcResp); err != nil {
		t.Fatalf("decode service: %v", err)
	}

	ingestHeaders := map[string]string{"Authorization": "Bearer " + testServiceToken}
	now := time.Now().UTC().Format(time.RFC3339)

	// 1. Seed a dbt asset first to verify Zero Data Loss merge when Snowflake adds security/policies.
	empKey := svcName + ".dev_db.sch_silver.tbl_emp"
	dbtEv := map[string]any{
		"event_type": "COMPLETE",
		"event_time": now,
		"producer":   "https://lensadata.local/test",
		"run_id":     "sf-m0-dbt-1",
		"job":        map[string]any{"namespace": "dbt", "name": "test"},
		"metadata": map[string]any{
			"lensadata_dbt": map[string]any{
				"batch_index": 0,
				"batch_total": 1,
				"is_final":    true,
				"assets": []map[string]any{
					{
						"asset_key":   empKey,
						"asset_type":  "model",
						"platform":    "snowflake",
						"database":    "dev_db",
						"schema":      "sch_silver",
						"name":        "tbl_emp",
						"description": "Authoritative dbt description",
						"domain_slug": "processing",
						"meta":        map[string]any{"dbt": map[string]any{"raw_code": "SELECT 1"}},
						"columns": []map[string]any{
							{"name": "ah_name", "ordinal_position": 1, "data_type": "VARCHAR", "description": "Employee name"},
							{"name": "site", "ordinal_position": 2, "data_type": "VARCHAR", "description": "Site code"},
						},
					},
				},
				"edges": []any{},
			},
		},
	}
	if rec := env.do(http.MethodPost, "/api/v1/ingestion/events", dbtEv, nil, ingestHeaders); rec.Code != http.StatusAccepted {
		t.Fatalf("ingest dbt seed: %d %s", rec.Code, rec.Body.String())
	}

	// 2. Ingest Snowflake batch: tbl_emp (with policies + grants), vw_sec (is_secure), sv_kpi (semantic_view + edge).
	secViewKey := svcName + ".dev_db.sch_gold.vw_sec_summary"
	svKey := svcName + ".dev_db.sch_gold.sv_emp_kpi"
	sfEv1 := map[string]any{
		"event_type": "COMPLETE",
		"event_time": now,
		"producer":   "https://lensadata.local/test",
		"run_id":     "sf-m0-run-1",
		"job":        map[string]any{"namespace": "snowflake", "name": svcName},
		"metadata": map[string]any{
			"lensadata_snowflake": map[string]any{
				"batch_index":       0,
				"batch_total":       1,
				"is_final":          true,
				"finalize":          true,
				"policies_included": true,
				"grants_included":   true,
				"service_id":        svcResp.ID,
				"service_name":      svcName,
				"scope":             map[string]any{"databases": []string{"DEV_DB"}, "schemas": []string{}, "include_views": true},
				"assets": []map[string]any{
					{
						"asset_key":            empKey,
						"database":             "DEV_DB",
						"schema":               "SCH_SILVER",
						"name":                 "TBL_EMP",
						"table_type":           "BASE TABLE",
						"asset_type":           "table",
						"description":          "Snowflake comment should not overwrite dbt",
						"snowflake_owner_role": "RL_DATA_ENGINEER",
						"is_secure":            false,
						"policies_included":    true,
						"grants_included":      true,
						"columns": []map[string]any{
							{"name": "ah_name", "ordinal_position": 1, "data_type": "VARCHAR"},
							{"name": "site", "ordinal_position": 2, "data_type": "VARCHAR"},
						},
						"policies": []map[string]any{
							{
								"policy_name":          "MP_MASK_PII_NAME",
								"policy_db":            "DEV_DB",
								"policy_schema":        "SCH_GOVERNANCE",
								"policy_fqn":           "dev_db.sch_governance.mp_mask_pii_name",
								"policy_kind":          "MASKING_POLICY",
								"ref_column_name":      "ah_name",
								"ref_arg_column_names": []string{"ah_name"},
								"tag_db":               "DEV_DB",
								"tag_schema":           "SCH_GOVERNANCE",
								"tag_name":             "TAG_PII",
								"policy_status":        "ACTIVE",
							},
							{
								"policy_name":          "RAP_BY_SITE",
								"policy_db":            "DEV_DB",
								"policy_schema":        "SCH_GOVERNANCE",
								"policy_fqn":           "dev_db.sch_governance.rap_by_site",
								"policy_kind":          "ROW_ACCESS_POLICY",
								"ref_column_name":      nil,
								"ref_arg_column_names": []string{"site"},
								"policy_status":        "ACTIVE",
							},
						},
						"grants": []map[string]any{
							{"grantee_name": "RL_ANALYST", "grantee_type": "ROLE", "privilege": "SELECT", "grant_option": false, "granted_by": "SYSADMIN"},
							{"grantee_name": "RL_OWNER", "grantee_type": "ROLE", "privilege": "OWNERSHIP", "grant_option": true, "granted_by": "SYSADMIN"},
						},
					},
					{
						"asset_key":            secViewKey,
						"database":             "DEV_DB",
						"schema":               "SCH_GOLD",
						"name":                 "VW_SEC_SUMMARY",
						"table_type":           "VIEW",
						"asset_type":           "view",
						"is_secure":            true,
						"snowflake_owner_role": "RL_SECURITY",
						"ddl":                  "",
						"policies":             []any{},
						"grants":               []any{},
					},
					{
						"asset_key":            svKey,
						"database":             "DEV_DB",
						"schema":               "SCH_GOLD",
						"name":                 "SV_EMP_KPI",
						"table_type":           "SEMANTIC VIEW",
						"asset_type":           "semantic_view",
						"snowflake_owner_role": "RL_ANALYTICS",
						"columns": []map[string]any{
							{"name": "site_name", "ordinal_position": 1, "data_type": "VARCHAR", "meta": map[string]any{"semantic_role": "dimension"}},
							{"name": "headcount", "ordinal_position": 2, "data_type": "NUMBER", "meta": map[string]any{"semantic_role": "metric"}},
						},
						"semantic_view": map[string]any{
							"logical_tables": []map[string]any{{"name": "emp", "base_table": "dev_db.sch_silver.tbl_emp"}},
							"dimensions":     []map[string]any{{"name": "site_name", "table": "emp", "expr": "emp.site"}},
							"facts":          []any{},
							"metrics":        []map[string]any{{"name": "headcount", "table": "emp", "expr": "COUNT(*)"}},
							"relationships":  []any{},
							"source_tables":  []string{empKey},
						},
						"policies": []any{},
						"grants":   []any{},
					},
				},
				"edges": []map[string]any{
					{
						"source_asset_key": empKey,
						"target_asset_key": svKey,
						"edge_source":      "snowflake_semantic_view",
					},
				},
				"column_edges": []any{},
			},
		},
	}
	if rec := env.do(http.MethodPost, "/api/v1/ingestion/events", sfEv1, nil, ingestHeaders); rec.Code != http.StatusAccepted {
		t.Fatalf("ingest sf run 1: %d %s", rec.Code, rec.Body.String())
	}

	// 3. Verify asset detail on tbl_emp: dbt description preserved, meta.dbt preserved, is_masked set, security summary populated.
	rec = env.do(http.MethodGet, "/api/v1/catalog/assets/by-fqn/"+empKey, nil, admin, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get emp detail: %d %s", rec.Code, rec.Body.String())
	}
	var empDetail struct {
		Asset struct {
			ID                 string         `json:"id"`
			Description        string         `json:"description"`
			SnowflakeOwnerRole string         `json:"snowflake_owner_role"`
			Meta               map[string]any `json:"meta"`
		} `json:"asset"`
		Columns []struct {
			Name            string   `json:"name"`
			IsMasked        bool     `json:"is_masked"`
			MaskingPolicies []string `json:"masking_policies"`
		} `json:"columns"`
		Security struct {
			PolicyCount        int `json:"policy_count"`
			MaskingPolicyCount int `json:"masking_policy_count"`
			RowAccessCount     int `json:"row_access_policy_count"`
			GrantCount         int `json:"grant_count"`
		} `json:"security"`
		Graph struct {
			Edges []struct {
				EdgeSource string `json:"edge_source"`
			} `json:"edges"`
		} `json:"graph"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &empDetail); err != nil {
		t.Fatalf("decode emp detail: %v", err)
	}
	if empDetail.Asset.Description != "Authoritative dbt description" {
		t.Fatalf("dbt description overwritten: got %q", empDetail.Asset.Description)
	}
	if _, hasDbt := empDetail.Asset.Meta["dbt"]; !hasDbt {
		t.Fatalf("meta.dbt lost during snowflake security ingest")
	}
	if empDetail.Asset.SnowflakeOwnerRole != "RL_DATA_ENGINEER" {
		t.Fatalf("snowflake_owner_role = %q, want RL_DATA_ENGINEER", empDetail.Asset.SnowflakeOwnerRole)
	}
	if empDetail.Security.PolicyCount != 2 || empDetail.Security.MaskingPolicyCount != 1 || empDetail.Security.RowAccessCount != 1 || empDetail.Security.GrantCount != 2 {
		t.Fatalf("unexpected security summary: %+v", empDetail.Security)
	}
	maskedMap := map[string]bool{}
	for _, c := range empDetail.Columns {
		maskedMap[c.Name] = c.IsMasked
	}
	if !maskedMap["ah_name"] || maskedMap["site"] {
		t.Fatalf("unexpected masked flags: %+v", maskedMap)
	}
	foundSVEdge := false
	for _, e := range empDetail.Graph.Edges {
		if e.EdgeSource == "snowflake_semantic_view" {
			foundSVEdge = true
		}
	}
	if !foundSVEdge {
		t.Fatalf("expected snowflake_semantic_view edge in graph: %+v", empDetail.Graph.Edges)
	}

	// 4. Verify /security endpoint & RBAC (admin 200, norole 403, steward mining-only 403 on processing asset).
	rec = env.do(http.MethodGet, "/api/v1/catalog/assets/"+empDetail.Asset.ID+"/security", nil, admin, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin /security: %d %s", rec.Code, rec.Body.String())
	}
	var secResp struct {
		Policies []map[string]any `json:"policies"`
		Grants   []map[string]any `json:"grants"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &secResp)
	if len(secResp.Policies) != 2 || len(secResp.Grants) != 2 {
		t.Fatalf("security endpoint counts: policies=%d grants=%d", len(secResp.Policies), len(secResp.Grants))
	}
	if rec := env.do(http.MethodGet, "/api/v1/catalog/assets/"+empDetail.Asset.ID+"/security", nil, norole, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("norole /security: %d, want 403", rec.Code)
	}
	if rec := env.do(http.MethodGet, "/api/v1/catalog/assets/"+empDetail.Asset.ID+"/security", nil, steward, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("steward (mining) /security on processing asset: %d, want 403", rec.Code)
	}

	// 5. Verify list filters: asset_type=semantic_view, has_policy=true, policy_kind=MASKING_POLICY, is_secure=true.
	checkListCount := func(query string, want int) {
		t.Helper()
		r := env.do(http.MethodGet, "/api/v1/catalog/assets?service="+svcName+"&"+query, nil, admin, nil)
		if r.Code != http.StatusOK {
			t.Fatalf("list %s: %d %s", query, r.Code, r.Body.String())
		}
		var resp struct {
			Total int `json:"total"`
		}
		_ = json.Unmarshal(r.Body.Bytes(), &resp)
		if resp.Total != want {
			t.Fatalf("list %s: total=%d, want %d", query, resp.Total, want)
		}
	}
	checkListCount("asset_type=semantic_view", 1)
	checkListCount("has_policy=true", 1)
	checkListCount("policy_kind=MASKING_POLICY", 1)
	checkListCount("is_secure=true", 1)

	// 6. Verify impact analysis includes semantic_view downstream from tbl_emp.
	rec = env.do(http.MethodGet, "/api/v1/catalog/assets/"+empDetail.Asset.ID+"/impact?depth=3", nil, admin, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("impact: %d %s", rec.Code, rec.Body.String())
	}
	var impactResp struct {
		TotalDownstream int `json:"total_downstream_assets"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &impactResp)
	if impactResp.TotalDownstream < 1 {
		t.Fatalf("expected semantic_view in impact downstream, got %d", impactResp.TotalDownstream)
	}

	// 7. Re-ingest with policies_included=false -> existing policies MUST NOT be deleted.
	sfEvKeep := map[string]any{
		"event_type": "COMPLETE",
		"event_time": now,
		"producer":   "https://lensadata.local/test",
		"run_id":     "sf-m0-run-2",
		"job":        map[string]any{"namespace": "snowflake", "name": svcName},
		"metadata": map[string]any{
			"lensadata_snowflake": map[string]any{
				"batch_index":       0,
				"batch_total":       1,
				"is_final":          true,
				"finalize":          true,
				"policies_included": false,
				"grants_included":   false,
				"service_id":        svcResp.ID,
				"service_name":      svcName,
				"scope":             map[string]any{"databases": []string{"DEV_DB"}, "schemas": []string{}, "include_views": true},
				"assets": []map[string]any{
					{
						"asset_key":         empKey,
						"database":          "DEV_DB",
						"schema":            "SCH_SILVER",
						"name":              "TBL_EMP",
						"table_type":        "BASE TABLE",
						"asset_type":        "table",
						"policies_included": false,
						"grants_included":   false,
						"policies":          []any{},
						"grants":            []any{},
					},
				},
				"edges":        []any{},
				"column_edges": []any{},
			},
		},
	}
	if rec := env.do(http.MethodPost, "/api/v1/ingestion/events", sfEvKeep, nil, ingestHeaders); rec.Code != http.StatusAccepted {
		t.Fatalf("ingest sf run 2 (policies_included=false): %d %s", rec.Code, rec.Body.String())
	}
	rec = env.do(http.MethodGet, "/api/v1/catalog/assets/"+empDetail.Asset.ID+"/security", nil, admin, nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &secResp)
	if len(secResp.Policies) != 2 {
		t.Fatalf("policies deleted despite policies_included=false: got %d", len(secResp.Policies))
	}

	// 8. Re-ingest with policies_included=true and only RAP_BY_SITE -> MP_MASK_PII_NAME removed & is_masked becomes false.
	sfEvDrop := map[string]any{
		"event_type": "COMPLETE",
		"event_time": now,
		"producer":   "https://lensadata.local/test",
		"run_id":     "sf-m0-run-3",
		"job":        map[string]any{"namespace": "snowflake", "name": svcName},
		"metadata": map[string]any{
			"lensadata_snowflake": map[string]any{
				"batch_index":       0,
				"batch_total":       1,
				"is_final":          true,
				"finalize":          true,
				"policies_included": true,
				"grants_included":   true,
				"service_id":        svcResp.ID,
				"service_name":      svcName,
				"scope":             map[string]any{"databases": []string{"DEV_DB"}, "schemas": []string{}, "include_views": true},
				"assets": []map[string]any{
					{
						"asset_key":         empKey,
						"database":          "DEV_DB",
						"schema":            "SCH_SILVER",
						"name":              "TBL_EMP",
						"table_type":        "BASE TABLE",
						"asset_type":        "table",
						"policies_included": true,
						"grants_included":   true,
						"policies": []map[string]any{
							{
								"policy_name":          "RAP_BY_SITE",
								"policy_db":            "DEV_DB",
								"policy_schema":        "SCH_GOVERNANCE",
								"policy_fqn":           "dev_db.sch_governance.rap_by_site",
								"policy_kind":          "ROW_ACCESS_POLICY",
								"ref_column_name":      nil,
								"ref_arg_column_names": []string{"site"},
								"policy_status":        "ACTIVE",
							},
						},
						"grants": []map[string]any{
							{"grantee_name": "RL_ANALYST", "grantee_type": "ROLE", "privilege": "SELECT", "grant_option": false, "granted_by": "SYSADMIN"},
						},
					},
				},
				"edges":        []any{},
				"column_edges": []any{},
			},
		},
	}
	if rec := env.do(http.MethodPost, "/api/v1/ingestion/events", sfEvDrop, nil, ingestHeaders); rec.Code != http.StatusAccepted {
		t.Fatalf("ingest sf run 3 (drop masking): %d %s", rec.Code, rec.Body.String())
	}
	rec = env.do(http.MethodGet, "/api/v1/catalog/assets/"+empDetail.Asset.ID+"/security", nil, admin, nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &secResp)
	if len(secResp.Policies) != 1 || len(secResp.Grants) != 1 {
		t.Fatalf("stale cleanup failed: policies=%d grants=%d, want 1/1", len(secResp.Policies), len(secResp.Grants))
	}
	rec = env.do(http.MethodGet, "/api/v1/catalog/assets/by-fqn/"+empKey, nil, admin, nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &empDetail)
	for _, c := range empDetail.Columns {
		if c.Name == "ah_name" && c.IsMasked {
			t.Fatalf("expected ah_name is_masked=false after masking policy removed")
		}
	}
}
