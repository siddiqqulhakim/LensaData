package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func cleanupM3(t *testing.T, env *testEnv) {
	t.Helper()
	ctx := context.Background()
	_, _ = env.pool.Exec(ctx, `DELETE FROM users WHERE email = 'm3-consumer@lensadata.local'`)
	_, _ = env.pool.Exec(ctx, `DELETE FROM roles WHERE name = 'm3_mp_consumer_test'`)
	_, _ = env.pool.Exec(ctx, `DELETE FROM data_products WHERE global_name LIKE 'M3_%' OR global_name LIKE 'tag:m3%'`)
	_, _ = env.pool.Exec(ctx, `DELETE FROM catalog_assets WHERE service_name = 'm3_sf_svc'`)
	_, _ = env.pool.Exec(ctx, `DELETE FROM services WHERE name = 'm3_sf_svc'`)
}

func TestM3_SnowflakeMarketplaceDataProducts(t *testing.T) {
	env := setupEnv(t, "development")
	cleanupM3(t, env)
	defer cleanupM3(t, env)

	admin := env.login("admin@lensadata.local")
	viewer := env.login("viewer@lensadata.local")
	norole := env.login("norole@lensadata.local")

	// 1. Verify NO manual CRUD endpoints exist for /api/v1/data-products (404/405).
	for _, m := range []string{http.MethodPost, http.MethodPatch, http.MethodDelete} {
		rec := env.do(m, "/api/v1/data-products", map[string]any{"title": "Illegal Manual Product"}, admin, nil)
		if rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s /api/v1/data-products: got %d, want 404 or 405", m, rec.Code)
		}
	}

	// 2. Create Snowflake service.
	svcRec := env.do(http.MethodPost, "/api/v1/services", map[string]any{
		"name":         "m3_sf_svc",
		"display_name": "M3 Snowflake",
		"platform":     "snowflake",
		"connection_config": map[string]any{
			"account":           "m3acct",
			"username":          "svc",
			"auth_type":         "password",
			"databases_include": []string{"M3_DB"},
		},
		"credentials": map[string]any{
			"password": "test-dummy-password",
		},
	}, admin, nil)
	if svcRec.Code != http.StatusCreated {
		t.Fatalf("create service: %d %s", svcRec.Code, svcRec.Body.String())
	}
	var svcResp struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(svcRec.Body.Bytes(), &svcResp)

	// 3. Ingest Snowflake assets (with DDL, grants, masked column, sample data, and public sample query) + 3 listings:
	//    - PUBLISHED public listing (with usage_examples, categories, business_needs)
	//    - PUBLISHED restricted listing
	//    - DRAFT listing
	assetKey1 := "m3_sf_svc.m3_db.mart.fact_production"
	assetKey2 := "m3_sf_svc.m3_db.mart.dim_equipment"

	ev1 := map[string]any{
		"event_type": "COMPLETE",
		"event_time": time.Now().UTC().Format(time.RFC3339),
		"producer":   "https://lensadata.local/test-m3",
		"run_id":     "m3-run-1",
		"job":        map[string]any{"namespace": "snowflake", "name": "m3_sf_svc"},
		"metadata": map[string]any{
			"lensadata_snowflake": map[string]any{
				"batch_index":                   0,
				"batch_total":                   1,
				"is_final":                      true,
				"finalize":                      true,
				"policies_included":             true,
				"grants_included":               true,
				"marketplace_listings_included": true,
				"service_id":                    svcResp.ID,
				"service_name":                  "m3_sf_svc",
				"scope":                         map[string]any{"databases": []string{"M3_DB"}, "schemas": []string{}, "include_views": true},
				"assets": []any{
					map[string]any{
						"asset_key":   assetKey1,
						"database":    "M3_DB",
						"schema":      "MART",
						"name":        "FACT_PRODUCTION",
						"table_type":  "BASE TABLE",
						"asset_type":  "table",
						"description": "Daily ore production metrics",
						"row_count":   1200,
						"ddl":         "CREATE TABLE SECRET_DDL_NEVER_EXPOSE AS SELECT 1",
						"columns": []any{
							map[string]any{"name": "prod_id", "ordinal_position": 1, "data_type": "VARCHAR", "is_primary_key": true, "comment": "Production record identifier"},
							map[string]any{"name": "operator_name", "ordinal_position": 2, "data_type": "VARCHAR", "is_masked": true, "comment": "Masked operator PII"},
							map[string]any{"name": "tonnage", "ordinal_position": 3, "data_type": "NUMBER", "comment": "Ore tonnage"},
						},
						"grants": []any{
							map[string]any{"grantee_name": "RL_SECRET_GRANT", "grantee_type": "ROLE", "privilege": "SELECT"},
						},
						"grants_included":      true,
						"sample_data_included": true,
						"sample_data": map[string]any{
							"columns": []any{
								map[string]any{"name": "prod_id", "data_type": "VARCHAR", "is_masked": false, "redacted": false},
								map[string]any{"name": "operator_name", "data_type": "VARCHAR", "is_masked": true, "redacted": false},
								map[string]any{"name": "tonnage", "data_type": "NUMBER", "is_masked": false, "redacted": false},
							},
							"rows": []any{
								map[string]any{"prod_id": "P-01", "operator_name": "LEAKED_PII_NAME", "tonnage": 420.5},
							},
							"row_limit":         10,
							"row_count_sampled": 1,
							"redacted_columns":  []string{},
							"warnings":          []string{},
							"sampled_at":        time.Now().UTC().Format(time.RFC3339),
						},
						"sample_queries_included": true,
						"sample_queries": []any{
							map[string]any{
								"title":           "Daily Tonnage",
								"description":     "Aggregate daily tonnage",
								"sql_text":        "SELECT prod_id, tonnage FROM M3_DB.MART.FACT_PRODUCTION LIMIT 20",
								"source":          "query_history",
								"execution_count": 42,
							},
						},
					},
					map[string]any{
						"asset_key":   assetKey2,
						"database":    "M3_DB",
						"schema":      "MART",
						"name":        "DIM_EQUIPMENT",
						"table_type":  "BASE TABLE",
						"asset_type":  "table",
						"description": "Haul truck fleet dimension",
						"columns": []any{
							map[string]any{"name": "equip_id", "ordinal_position": 1, "data_type": "VARCHAR", "is_primary_key": true},
						},
					},
				},
				"edges": []any{
					map[string]any{"source_asset_key": assetKey2, "target_asset_key": assetKey1, "edge_source": "snowflake_dependency"},
				},
				"column_edges": []any{},
				"marketplace_listings": []any{
					map[string]any{
						"global_name":       "M3_PROD_PUBLIC",
						"listing_name":      "MINING_PRODUCTION_PRODUCT",
						"title":             "Mining Production Data Product",
						"source_system":     "snowflake_marketplace",
						"subtitle":          "Curated daily ore production metrics",
						"description":       "# Overview\nTrusted daily production metrics.\n- Verified by dbt",
						"state":             "PUBLISHED",
						"distribution":      "ORGANIZATION",
						"owner_name":        "Mining Analytics Team",
						"approver_contact":  "owner@example.com",
						"support_contact":   "support@example.com",
						"share_name":        "SH_MINING_PRODUCTION",
						"categories":        []string{"Mining", "Operations"},
						"business_needs":    []string{"Daily production reporting", "Executive KPIs"},
						"data_attributes":   map[string]any{"refresh_rate": "Daily"},
						"visibility":        "public",
						"published_on":      time.Now().UTC().Format(time.RFC3339),
						"member_asset_keys": []string{assetKey1, assetKey2},
						"usage_examples": []any{
							map[string]any{
								"title":       "Top Production Days",
								"description": "Official listing usage example",
								"sql_text":    "SELECT prod_id, tonnage FROM M3_DB.MART.FACT_PRODUCTION ORDER BY tonnage DESC LIMIT 10;",
							},
						},
					},
					map[string]any{
						"global_name":       "M3_PROD_RESTRICTED",
						"listing_name":      "RESTRICTED_FINANCE_PRODUCT",
						"title":             "Restricted Finance Product",
						"source_system":     "snowflake_marketplace",
						"state":             "PUBLISHED",
						"distribution":      "ORGANIZATION",
						"visibility":        "restricted",
						"member_asset_keys": []string{assetKey1},
					},
					map[string]any{
						"global_name":       "M3_PROD_DRAFT",
						"listing_name":      "DRAFT_PRODUCT",
						"title":             "Draft Unreleased Product",
						"source_system":     "snowflake_marketplace",
						"state":             "DRAFT",
						"distribution":      "ORGANIZATION",
						"visibility":        "public",
						"member_asset_keys": []string{assetKey2},
					},
				},
			},
		},
	}
	ingRec := env.do(http.MethodPost, "/api/v1/ingestion/events", ev1, nil, map[string]string{
		"Authorization": "Bearer " + env.cfg.IngestionServiceToken,
	})
	if ingRec.Code != http.StatusAccepted {
		t.Fatalf("ingest m3 run 1: %d %s", ingRec.Code, ingRec.Body.String())
	}

	// Mark asset1's dbt assertions -> materialize DQ_CURRENT_SCORE so marketplace product has DQ metrics!
	dbtEv := map[string]any{
		"event_type": "COMPLETE",
		"event_time": time.Now().UTC().Format(time.RFC3339),
		"producer":   "https://lensadata.local/test-m3-dbt",
		"run_id":     "m3-dbt-1",
		"job":        map[string]any{"namespace": "dbt", "name": "analytics_dbt"},
		"metadata": map[string]any{
			"lensadata_dbt": map[string]any{
				"batch_index": 0,
				"batch_total": 1,
				"is_final":    true,
				"assets": []any{
					map[string]any{
						"asset_key":   assetKey1,
						"platform":    "snowflake",
						"database":    "m3_db",
						"schema":      "mart",
						"name":        "fact_production",
						"asset_type":  "model",
						"domain_slug": "mining",
						"description": "Daily ore production metrics",
						"meta": map[string]any{
							"dbt": map[string]any{
								"raw_code":      "SELECT SECRET_RAW_CODE FROM raw_table",
								"compiled_code": "SELECT SECRET_COMPILED_CODE FROM raw_table",
							},
						},
					},
				},
				"quality_assertions": []any{
					map[string]any{
						"asset_key":      assetKey1,
						"dbt_unique_id":  "test.m3.not_null_prod_id",
						"name":           "not_null_prod_id",
						"assertion_type": "not_null",
						"column_name":    "prod_id",
						"dimension":      "completeness",
						"status":         "pass",
					},
					map[string]any{
						"asset_key":      assetKey1,
						"dbt_unique_id":  "test.m3.unique_prod_id",
						"name":           "unique_prod_id",
						"assertion_type": "unique",
						"column_name":    "prod_id",
						"dimension":      "uniqueness",
						"status":         "pass",
					},
				},
			},
		},
	}
	dbtRec := env.do(http.MethodPost, "/api/v1/ingestion/events", dbtEv, nil, map[string]string{
		"Authorization": "Bearer " + env.cfg.IngestionServiceToken,
	})
	if dbtRec.Code != http.StatusAccepted {
		t.Fatalf("ingest dbt for m3 dq: %d %s", dbtRec.Code, dbtRec.Body.String())
	}

	// Mark sample query on asset1 as is_public=true to verify union with listing usage_examples.
	if _, err := env.pool.Exec(context.Background(), `UPDATE asset_sample_queries SET is_public = TRUE WHERE asset_id = (SELECT id FROM catalog_assets WHERE asset_key = $1)`, assetKey1); err != nil {
		t.Fatalf("mark sample query public: %v", err)
	}

	// 4a. Strict default-deny: norole@ (0 permissions) receives 403 on ALL Marketplace endpoints!
	for _, path := range []string{
		"/api/v1/marketplace/products?q=Product",
		"/api/v1/marketplace/products/mining-production-product",
		"/api/v1/marketplace/products/mining-production-product/lineage",
		"/api/v1/marketplace/products/mining-production-product/sample-data",
		"/api/v1/marketplace/products/draft-product",
		"/api/v1/marketplace/products/restricted-finance-product",
	} {
		if rec := env.do(http.MethodGet, path, nil, norole, nil); rec.Code != http.StatusForbidden {
			t.Fatalf("norole GET %s: got %d, want 403", path, rec.Code)
		}
	}

	// Create a least-privilege Marketplace-only consumer role & user (no catalog:read / metadata:read).
	roleRec := env.do(http.MethodPost, "/api/v1/admin/roles", map[string]any{
		"name":        "m3_mp_consumer_test",
		"description": "Marketplace consumer only",
		"permissions": []string{"marketplace:read", "marketplace:lineage:read", "marketplace:sample_data:read", "marketplace_docs:read"},
	}, admin, nil)
	if roleRec.Code != http.StatusCreated {
		t.Fatalf("create consumer role: %d %s", roleRec.Code, roleRec.Body.String())
	}
	userRec := env.do(http.MethodPost, "/api/v1/admin/users", map[string]any{
		"email":        "m3-consumer@lensadata.local",
		"display_name": "M3 Consumer",
		"is_active":    true,
		"bindings":     []map[string]any{{"role_name": "m3_mp_consumer_test", "domain_id": nil}},
	}, admin, nil)
	if userRec.Code != http.StatusCreated {
		t.Fatalf("create consumer user: %d %s", userRec.Code, userRec.Body.String())
	}
	consumer := env.login("m3-consumer@lensadata.local")

	// 4b. Both mp-consumer@ and viewer@ can list PUBLISHED public products, and CANNOT see DRAFT (or restricted for mp-consumer).
	for _, tc := range []struct {
		name   string
		cookie []*http.Cookie
	}{
		{"consumer", consumer},
		{"viewer", viewer},
	} {
		listRec := env.do(http.MethodGet, "/api/v1/marketplace/products?q=Product", nil, tc.cookie, nil)
		if listRec.Code != http.StatusOK {
			t.Fatalf("%s list marketplace: %d %s", tc.name, listRec.Code, listRec.Body.String())
		}
		var listResp struct {
			Items []struct {
				Slug              string   `json:"slug"`
				Title             string   `json:"title"`
				Visibility        string   `json:"visibility"`
				State             string   `json:"state"`
				AssetCount        int      `json:"asset_count"`
				DqOverallScorePct *float64 `json:"dq_overall_score_pct"`
				DqStatus          string   `json:"dq_status"`
			} `json:"items"`
			Total int `json:"total"`
		}
		if err := json.Unmarshal(listRec.Body.Bytes(), &listResp); err != nil {
			t.Fatalf("decode list: %v", err)
		}
		foundPublic := false
		for _, it := range listResp.Items {
			if it.Slug == "mining-production-product" {
				foundPublic = true
				if it.AssetCount != 2 {
					t.Fatalf("%s public product asset_count = %d, want 2", tc.name, it.AssetCount)
				}
				if it.DqOverallScorePct == nil || *it.DqOverallScorePct != 100 {
					t.Fatalf("%s public product dq_overall_score_pct = %v, want 100", tc.name, it.DqOverallScorePct)
				}
			}
			if it.Slug == "draft-product" {
				t.Fatalf("%s should NOT see DRAFT product in default list", tc.name)
			}
			if tc.name == "consumer" && it.Slug == "restricted-finance-product" {
				t.Fatalf("consumer should NOT see restricted product in list")
			}
		}
		if !foundPublic {
			t.Fatalf("%s did not find published public product in list: %s", tc.name, listRec.Body.String())
		}
	}

	// 5. consumer@ gets 403 on DRAFT and restricted product details.
	if rec := env.do(http.MethodGet, "/api/v1/marketplace/products/draft-product", nil, consumer, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("consumer draft product detail: got %d, want 403", rec.Code)
	}
	if rec := env.do(http.MethodGet, "/api/v1/marketplace/products/restricted-finance-product", nil, consumer, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("consumer restricted product detail: got %d, want 403", rec.Code)
	}

	// 6. consumer@ opens public product detail: verify ALL 6 components AND ZERO sensitive/internal fields!
	detRec := env.do(http.MethodGet, "/api/v1/marketplace/products/mining-production-product", nil, consumer, nil)
	if detRec.Code != http.StatusOK {
		t.Fatalf("consumer product detail: %d %s", detRec.Code, detRec.Body.String())
	}
	rawJSON := detRec.Body.String()
	for _, forbidden := range []string{`"ddl"`, `"raw_code"`, `"compiled_code"`, `"grants"`, "SECRET_DDL_NEVER_EXPOSE", "SECRET_RAW_CODE", "SECRET_COMPILED_CODE", "RL_SECRET_GRANT"} {
		if strings.Contains(rawJSON, forbidden) {
			t.Fatalf("MarketplaceProductDetail leaked forbidden content %q!", forbidden)
		}
	}
	var det struct {
		Definition struct {
			Title         string   `json:"title"`
			Categories    []string `json:"categories"`
			BusinessNeeds []string `json:"business_needs"`
		} `json:"definition"`
		DqMetrics struct {
			OverallScorePct *float64 `json:"overall_score_pct"`
			Status          string   `json:"status"`
			ByDimension     []any    `json:"by_dimension"`
			ByAsset         []any    `json:"by_asset"`
		} `json:"dq_metrics"`
		LineageSummary struct {
			NodeCount int `json:"node_count"`
			EdgeCount int `json:"edge_count"`
		} `json:"lineage_summary"`
		SampleQueries []struct {
			Title  string `json:"title"`
			Source string `json:"source"`
		} `json:"sample_queries"`
		Dictionary []struct {
			AssetFQN string `json:"asset_fqn"`
			Columns  []struct {
				Name     string `json:"name"`
				IsMasked bool   `json:"is_masked"`
			} `json:"columns"`
		} `json:"dictionary"`
		Assets []any `json:"assets"`
	}
	if err := json.Unmarshal(detRec.Body.Bytes(), &det); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	if det.Definition.Title != "Mining Production Data Product" || len(det.Definition.Categories) != 2 {
		t.Fatalf("unexpected definition: %+v", det.Definition)
	}
	if det.DqMetrics.OverallScorePct == nil || *det.DqMetrics.OverallScorePct != 100 || len(det.DqMetrics.ByDimension) < 2 {
		t.Fatalf("unexpected dq_metrics: %+v", det.DqMetrics)
	}
	if det.LineageSummary.NodeCount < 2 || det.LineageSummary.EdgeCount < 1 {
		t.Fatalf("unexpected lineage_summary: %+v", det.LineageSummary)
	}
	if len(det.SampleQueries) != 2 {
		t.Fatalf("expected 2 sample queries (1 listing usage_example + 1 public asset query), got %d: %+v", len(det.SampleQueries), det.SampleQueries)
	}
	if len(det.Dictionary) != 2 || len(det.Assets) != 2 {
		t.Fatalf("expected 2 dictionary entries & 2 assets, got dict=%d assets=%d", len(det.Dictionary), len(det.Assets))
	}

	// 7. Lineage endpoint works for consumer@ and has no DDL/code.
	linRec := env.do(http.MethodGet, "/api/v1/marketplace/products/mining-production-product/lineage", nil, consumer, nil)
	if linRec.Code != http.StatusOK {
		t.Fatalf("consumer marketplace lineage: %d %s", linRec.Code, linRec.Body.String())
	}
	if strings.Contains(linRec.Body.String(), "SECRET_DDL_NEVER_EXPOSE") {
		t.Fatalf("marketplace lineage leaked DDL")
	}

	// 8. Sample data endpoint works for consumer@ AND enforces API-level PII/masked redaction!
	sdRec := env.do(http.MethodGet, "/api/v1/marketplace/products/mining-production-product/sample-data", nil, consumer, nil)
	if sdRec.Code != http.StatusOK {
		t.Fatalf("consumer marketplace sample-data: %d %s", sdRec.Code, sdRec.Body.String())
	}
	if strings.Contains(sdRec.Body.String(), "LEAKED_PII_NAME") {
		t.Fatalf("marketplace sample-data leaked masked column value!")
	}
	if !strings.Contains(sdRec.Body.String(), "[REDACTED]") {
		t.Fatalf("marketplace sample-data missing [REDACTED] placeholder: %s", sdRec.Body.String())
	}

	// 9. Re-ingest with finalize=true omitting M3_PROD_PUBLIC -> soft-marked stale (deleted_in_source_at IS NOT NULL), NOT hard-deleted.
	ev2 := map[string]any{
		"event_type": "COMPLETE",
		"event_time": time.Now().UTC().Format(time.RFC3339),
		"producer":   "https://lensadata.local/test-m3",
		"run_id":     "m3-run-2",
		"job":        map[string]any{"namespace": "snowflake", "name": "m3_sf_svc"},
		"metadata": map[string]any{
			"lensadata_snowflake": map[string]any{
				"batch_index":                   0,
				"batch_total":                   1,
				"is_final":                      true,
				"finalize":                      true,
				"marketplace_listings_included": true,
				"service_id":                    svcResp.ID,
				"service_name":                  "m3_sf_svc",
				"scope":                         map[string]any{"databases": []string{"M3_DB"}, "schemas": []string{}, "include_views": true},
				"assets":                        []any{},
				"edges":                         []any{},
				"column_edges":                  []any{},
				"marketplace_listings": []any{
					map[string]any{
						"global_name":       "M3_PROD_RESTRICTED",
						"listing_name":      "RESTRICTED_FINANCE_PRODUCT",
						"title":             "Restricted Finance Product",
						"source_system":     "snowflake_marketplace",
						"state":             "PUBLISHED",
						"distribution":      "ORGANIZATION",
						"visibility":        "restricted",
						"member_asset_keys": []string{assetKey1},
					},
				},
			},
		},
	}
	ingRec2 := env.do(http.MethodPost, "/api/v1/ingestion/events", ev2, nil, map[string]string{
		"Authorization": "Bearer " + env.cfg.IngestionServiceToken,
	})
	if ingRec2.Code != http.StatusAccepted {
		t.Fatalf("ingest m3 run 2: %d %s", ingRec2.Code, ingRec2.Body.String())
	}
	var staleCount int
	if err := env.pool.QueryRow(context.Background(), `SELECT COUNT(*) FROM data_products WHERE global_name = 'M3_PROD_PUBLIC' AND deleted_in_source_at IS NOT NULL`).Scan(&staleCount); err != nil {
		t.Fatalf("check stale listing: %v", err)
	}
	if staleCount != 1 {
		t.Fatalf("expected M3_PROD_PUBLIC to be soft-marked stale (deleted_in_source_at IS NOT NULL), got count=%d", staleCount)
	}
}
