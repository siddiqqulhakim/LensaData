package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
)

func cleanupFase4B(t *testing.T, env *testEnv) {
	t.Helper()
	ctx := context.Background()
	_, _ = env.pool.Exec(ctx, `DELETE FROM lineage_column_edges WHERE from_asset_id IN (SELECT id FROM catalog_assets WHERE asset_key LIKE 'testf4b%') OR to_asset_id IN (SELECT id FROM catalog_assets WHERE asset_key LIKE 'testf4b%')`)
	_, _ = env.pool.Exec(ctx, `DELETE FROM lineage_edges WHERE target_asset_id IN (SELECT id FROM catalog_assets WHERE asset_key LIKE 'testf4b%') OR source_asset_id IN (SELECT id FROM catalog_assets WHERE asset_key LIKE 'testf4b%')`)
	_, _ = env.pool.Exec(ctx, `DELETE FROM asset_classifications WHERE asset_id IN (SELECT id FROM catalog_assets WHERE asset_key LIKE 'testf4b%')`)
	_, _ = env.pool.Exec(ctx, `DELETE FROM tag_assignments WHERE asset_id IN (SELECT id FROM catalog_assets WHERE asset_key LIKE 'testf4b%')`)
	_, _ = env.pool.Exec(ctx, `DELETE FROM catalog_columns WHERE asset_id IN (SELECT id FROM catalog_assets WHERE asset_key LIKE 'testf4b%')`)
	_, _ = env.pool.Exec(ctx, `DELETE FROM catalog_assets WHERE asset_key LIKE 'testf4b%'`)
	_, _ = env.pool.Exec(ctx, `DELETE FROM ingestion_runs WHERE run_id LIKE 'sf-test-f4b-%' OR run_id LIKE 'dbt-test-f4b-%'`)
	_, _ = env.pool.Exec(ctx, `DELETE FROM services WHERE target_service_id IN (SELECT id FROM services WHERE name LIKE 'testf4b-%')`)
	_, _ = env.pool.Exec(ctx, `DELETE FROM services WHERE name LIKE 'testf4b-%'`)
}

func sfBatchWithLineage(runID, serviceID, serviceName string, assets []map[string]any, edges, colEdges []map[string]any) map[string]any {
	if edges == nil {
		edges = []map[string]any{}
	}
	if colEdges == nil {
		colEdges = []map[string]any{}
	}
	payload := sfBatch(runID, serviceID, serviceName, 0, 1, true, assets, nil)
	facet := payload["metadata"].(map[string]any)["lensadata_snowflake"].(map[string]any)
	facet["edges"] = edges
	facet["column_edges"] = colEdges
	return payload
}

func TestFase4B_SnowflakeLineageEdgesAndColumnEdges(t *testing.T) {
	env := setupEnv(t, "development")
	cleanupFase4B(t, env)
	t.Cleanup(func() { cleanupFase4B(t, env) })
	admin := env.login("admin@lensadata.local")
	ctx := context.Background()

	sfID, _ := createServiceHelper(t, env, admin, map[string]any{
		"name": "testf4b-sf", "display_name": "Test F4B SF", "platform": "snowflake",
		"connection_config": map[string]any{"account": "a", "username": "u", "auth_type": "password", "password": "pw"},
	})

	svc := "testf4b-sf"
	haulKey := "testf4b-sf.testf4b_db.sch_silver.tbl_dp_f_operation_haul"
	fuelKey := "testf4b-sf.testf4b_db.sch_silver.tbl_dp_f_fuel_volume"
	dtKey := "testf4b-sf.testf4b_db.sch_gold.dt_fuel_efficiency_by_truck"
	vwKey := "testf4b-sf.testf4b_db.sch_mart.vw_sec_executive_summary"
	truckKey := "testf4b-sf.testf4b_db.sch_gold.vw_truck_360"

	assets := []map[string]any{
		{
			"asset_key": haulKey, "database": "TESTF4B_DB", "schema": "SCH_SILVER", "name": "TBL_DP_F_OPERATION_HAUL",
			"table_type": "BASE TABLE",
			"columns":    []map[string]any{{"name": "TRUCK_NAME", "ordinal_position": 1, "data_type": "VARCHAR"}, {"name": "TONS", "ordinal_position": 2, "data_type": "NUMBER"}},
		},
		{
			"asset_key": fuelKey, "database": "TESTF4B_DB", "schema": "SCH_SILVER", "name": "TBL_DP_F_FUEL_VOLUME",
			"table_type": "BASE TABLE",
			"columns":    []map[string]any{{"name": "FUEL_LITERS", "ordinal_position": 1, "data_type": "NUMBER"}},
		},
		{
			"asset_key": dtKey, "database": "TESTF4B_DB", "schema": "SCH_GOLD", "name": "DT_FUEL_EFFICIENCY_BY_TRUCK",
			"table_type": "DYNAMIC TABLE",
			"columns": []map[string]any{
				{"name": "TRUCK_NAME", "ordinal_position": 1, "data_type": "VARCHAR"},
				{"name": "TOTAL_TONNES", "ordinal_position": 2, "data_type": "NUMBER"},
			},
		},
		{
			"asset_key": truckKey, "database": "TESTF4B_DB", "schema": "SCH_GOLD", "name": "VW_TRUCK_360",
			"table_type": "VIEW",
			"columns":    []map[string]any{{"name": "TRUCK_NAME", "ordinal_position": 1, "data_type": "VARCHAR"}},
		},
	}
	edges := []map[string]any{
		{"source_asset_key": haulKey, "target_asset_key": dtKey, "edge_source": "snowflake_ddl"},
		{"source_asset_key": fuelKey, "target_asset_key": dtKey, "edge_source": "snowflake_ddl"},
		{"source_asset_key": dtKey, "target_asset_key": truckKey, "edge_source": "snowflake_ddl"},
		{"source_asset_key": dtKey, "target_asset_key": vwKey, "edge_source": "snowflake_dependency"},
	}
	colEdges := []map[string]any{
		{"source_asset_key": haulKey, "source_column": "truck_name", "target_asset_key": dtKey, "target_column": "truck_name", "transform": "Direct", "edge_source": "snowflake_ddl"},
		{"source_asset_key": haulKey, "source_column": "tons", "target_asset_key": dtKey, "target_column": "total_tonnes", "transform": "SQL", "edge_source": "snowflake_ddl"},
		{"source_asset_key": dtKey, "source_column": "truck_name", "target_asset_key": truckKey, "target_column": "truck_name", "transform": "Direct", "edge_source": "snowflake_ddl"},
	}

	payload := sfBatchWithLineage("sf-test-f4b-1", sfID, svc, assets, edges, colEdges)
	code, body := ingestSF(env, payload)
	if code != http.StatusAccepted {
		t.Fatalf("snowflake lineage ingest: %d %v", code, body)
	}
	if body["edges_upserted"].(float64) != 4 {
		t.Fatalf("edges_upserted = %v, want 4", body["edges_upserted"])
	}
	if body["column_edges_upserted"].(float64) != 3 {
		t.Fatalf("column_edges_upserted = %v, want 3", body["column_edges_upserted"])
	}

	// Run counters persisted.
	var runEdges, runColEdges int
	_ = env.pool.QueryRow(ctx, `SELECT edges_upserted, column_edges_upserted FROM ingestion_runs WHERE run_id='sf-test-f4b-1'`).Scan(&runEdges, &runColEdges)
	if runEdges != 4 || runColEdges != 3 {
		t.Fatalf("run counters edges=%d colEdges=%d, want 4/3", runEdges, runColEdges)
	}

	// Stub asset created for out-of-scope referenced object vw_sec_executive_summary.
	var stubCount int
	_ = env.pool.QueryRow(ctx, `SELECT count(*) FROM catalog_assets WHERE asset_key=$1 AND (meta->>'stub')::bool = true`, vwKey).Scan(&stubCount)
	if stubCount != 1 {
		t.Fatalf("dependency stub %s missing", vwKey)
	}

	// Idempotent 2×.
	code, body = ingestSF(env, payload)
	if code != http.StatusAccepted {
		t.Fatalf("second ingest: %d %v", code, body)
	}
	var edgeCount, colEdgeCount int
	_ = env.pool.QueryRow(ctx, `SELECT count(*) FROM lineage_edges WHERE target_asset_id IN (SELECT id FROM catalog_assets WHERE asset_key LIKE 'testf4b%') OR source_asset_id IN (SELECT id FROM catalog_assets WHERE asset_key LIKE 'testf4b%')`).Scan(&edgeCount)
	_ = env.pool.QueryRow(ctx, `SELECT count(*) FROM lineage_column_edges WHERE to_asset_id IN (SELECT id FROM catalog_assets WHERE asset_key LIKE 'testf4b%') OR from_asset_id IN (SELECT id FROM catalog_assets WHERE asset_key LIKE 'testf4b%')`).Scan(&colEdgeCount)
	if edgeCount != 4 || colEdgeCount != 3 {
		t.Fatalf("after re-ingest: edges=%d colEdges=%d, want 4/3", edgeCount, colEdgeCount)
	}

	// Graph via by-fqn detail: upstream/downstream + column_edges + edge_source.
	rec := env.do(http.MethodGet, "/api/v1/catalog/assets/by-fqn/"+dtKey, nil, admin, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("detail by-fqn: %d %s", rec.Code, rec.Body.String())
	}
	var detail struct {
		Graph struct {
			Nodes []struct {
				AssetKey string `json:"asset_key"`
			} `json:"nodes"`
			Edges []struct {
				From       string `json:"from"`
				To         string `json:"to"`
				EdgeSource string `json:"edge_source"`
			} `json:"edges"`
			ColumnEdges []struct {
				FromColumn string `json:"from_column"`
				ToColumn   string `json:"to_column"`
				EdgeSource string `json:"edge_source"`
			} `json:"column_edges"`
		} `json:"graph"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	nodeKeys := map[string]bool{}
	for _, n := range detail.Graph.Nodes {
		nodeKeys[n.AssetKey] = true
	}
	for _, want := range []string{dtKey, haulKey, fuelKey, truckKey, vwKey} {
		if !nodeKeys[want] {
			t.Fatalf("graph missing node %s (have %v)", want, nodeKeys)
		}
	}
	foundDep := false
	for _, e := range detail.Graph.Edges {
		if e.EdgeSource == "snowflake_dependency" {
			foundDep = true
		}
		if e.EdgeSource == "" {
			t.Fatalf("graph edge missing edge_source: %+v", e)
		}
	}
	if !foundDep {
		t.Fatalf("graph missing snowflake_dependency edge_source: %+v", detail.Graph.Edges)
	}
	if len(detail.Graph.ColumnEdges) != 3 {
		t.Fatalf("graph column_edges = %d, want 3: %+v", len(detail.Graph.ColumnEdges), detail.Graph.ColumnEdges)
	}
	for _, ce := range detail.Graph.ColumnEdges {
		if ce.EdgeSource != "snowflake_ddl" {
			t.Fatalf("column edge edge_source = %q, want snowflake_ddl", ce.EdgeSource)
		}
	}

	// Impact summary is no longer zero: dt has downstream vw_truck_360 + vw_sec_executive_summary.
	rec = env.do(http.MethodGet, "/api/v1/catalog/assets/by-fqn/"+dtKey, nil, admin, nil)
	var detailID struct {
		Asset struct {
			ID string `json:"id"`
		} `json:"asset"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &detailID)
	if detailID.Asset.ID == "" {
		t.Fatalf("missing asset id in detail")
	}
	rec = env.do(http.MethodGet, "/api/v1/catalog/assets/"+detailID.Asset.ID+"/impact?depth=5", nil, admin, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("impact: %d %s", rec.Code, rec.Body.String())
	}
	var impact struct {
		TotalDownstreamAssets int `json:"total_downstream_assets"`
		MaxDepth              int `json:"max_depth"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &impact)
	if impact.TotalDownstreamAssets != 2 || impact.MaxDepth < 1 {
		t.Fatalf("impact = %+v, want 2 downstream with depth >= 1", impact)
	}
}

func TestFase4B_SnowflakeLineageNonDestructiveWithDbt(t *testing.T) {
	env := setupEnv(t, "development")
	cleanupFase4B(t, env)
	t.Cleanup(func() { cleanupFase4B(t, env) })
	admin := env.login("admin@lensadata.local")
	ctx := context.Background()

	sfID, _ := createServiceHelper(t, env, admin, map[string]any{
		"name": "testf4b-sf2", "display_name": "Test F4B SF2", "platform": "snowflake",
		"connection_config": map[string]any{"account": "a", "username": "u", "auth_type": "password", "password": "pw"},
	})
	svc := "testf4b-sf2"
	srcKey := "testf4b-sf2.testf4b_db.sch_gold.src_tbl"
	tgtKey := "testf4b-sf2.testf4b_db.sch_gold.tgt_view"

	// 1) dbt ingest: both assets + dbt edge + dbt column edge.
	dbtAssets := []map[string]any{
		{"asset_key": srcKey, "platform": "snowflake", "asset_type": "model", "columns": []map[string]any{{"name": "id", "data_type": "NUMBER"}}},
		{"asset_key": tgtKey, "platform": "snowflake", "asset_type": "model", "columns": []map[string]any{{"name": "id", "data_type": "NUMBER"}}},
	}
	dbtPayload := dbtBatch("dbt-test-f4b-1", 0, 1, true, dbtAssets, []map[string]any{{"source_asset_key": srcKey, "target_asset_key": tgtKey}})
	facet := dbtPayload["metadata"].(map[string]any)["lensadata_dbt"].(map[string]any)
	facet["column_edges"] = []map[string]any{{"source_asset_key": srcKey, "source_column": "id", "target_asset_key": tgtKey, "target_column": "id", "transform": "Direct"}}
	code, body := ingestDbt(env, dbtPayload)
	if code != http.StatusAccepted {
		t.Fatalf("dbt ingest: %d %v", code, body)
	}

	// 2) Snowflake ingest adds the same pair with snowflake_ddl.
	sfAssets := []map[string]any{
		{"asset_key": srcKey, "database": "TESTF4B_DB", "schema": "SCH_GOLD", "name": "SRC_TBL", "table_type": "BASE TABLE", "columns": []map[string]any{{"name": "ID", "ordinal_position": 1, "data_type": "NUMBER"}}},
		{"asset_key": tgtKey, "database": "TESTF4B_DB", "schema": "SCH_GOLD", "name": "TGT_VIEW", "table_type": "VIEW", "columns": []map[string]any{{"name": "ID", "ordinal_position": 1, "data_type": "NUMBER"}}},
	}
	sfEdges := []map[string]any{{"source_asset_key": srcKey, "target_asset_key": tgtKey, "edge_source": "snowflake_ddl"}}
	sfColEdges := []map[string]any{{"source_asset_key": srcKey, "source_column": "id", "target_asset_key": tgtKey, "target_column": "id", "transform": "Direct", "edge_source": "snowflake_ddl"}}
	code, body = ingestSF(env, sfBatchWithLineage("sf-test-f4b-2", sfID, svc, sfAssets, sfEdges, sfColEdges))
	if code != http.StatusAccepted {
		t.Fatalf("snowflake ingest: %d %v", code, body)
	}

	// Both dbt and snowflake edges coexist in the DB.
	var edgeSources []string
	rows, _ := env.pool.Query(ctx, `SELECT e.edge_source FROM lineage_edges e JOIN catalog_assets s ON s.id=e.source_asset_id JOIN catalog_assets t ON t.id=e.target_asset_id WHERE s.asset_key=$1 AND t.asset_key=$2 ORDER BY e.edge_source`, srcKey, tgtKey)
	for rows.Next() {
		var s string
		_ = rows.Scan(&s)
		edgeSources = append(edgeSources, s)
	}
	if len(edgeSources) != 2 || edgeSources[0] != "dbt" || edgeSources[1] != "snowflake_ddl" {
		t.Fatalf("edge sources = %v, want [dbt snowflake_ddl]", edgeSources)
	}

	// Graph dedupes the pair and prefers the dbt label.
	rec := env.do(http.MethodGet, "/api/v1/catalog/assets/by-fqn/"+tgtKey, nil, admin, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("detail: %d %s", rec.Code, rec.Body.String())
	}
	var detail struct {
		Graph struct {
			Edges []struct {
				EdgeSource string `json:"edge_source"`
			} `json:"edges"`
			ColumnEdges []struct {
				EdgeSource string `json:"edge_source"`
			} `json:"column_edges"`
		} `json:"graph"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &detail)
	if len(detail.Graph.Edges) != 1 || detail.Graph.Edges[0].EdgeSource != "dbt" {
		t.Fatalf("graph edges = %+v, want 1 with edge_source=dbt", detail.Graph.Edges)
	}
	if len(detail.Graph.ColumnEdges) != 1 || detail.Graph.ColumnEdges[0].EdgeSource != "dbt" {
		t.Fatalf("graph column_edges = %+v, want 1 with edge_source=dbt", detail.Graph.ColumnEdges)
	}
}

func TestFase4B_SnowflakeLineagePiiPropagation(t *testing.T) {
	env := setupEnv(t, "development")
	cleanupFase4B(t, env)
	t.Cleanup(func() { cleanupFase4B(t, env) })
	admin := env.login("admin@lensadata.local")
	ctx := context.Background()

	sfID, _ := createServiceHelper(t, env, admin, map[string]any{
		"name": "testf4b-sf3", "display_name": "Test F4B SF3", "platform": "snowflake",
		"connection_config": map[string]any{"account": "a", "username": "u", "auth_type": "password", "password": "pw"},
	})
	svc := "testf4b-sf3"
	upKey := "testf4b-sf3.testf4b_db.sch_silver.tbl_driver"
	downKey := "testf4b-sf3.testf4b_db.sch_gold.dt_driver_summary"

	// Ingest upstream first with manual PII asset-level classification.
	upAssets := []map[string]any{{
		"asset_key": upKey, "database": "TESTF4B_DB", "schema": "SCH_SILVER", "name": "TBL_DRIVER",
		"table_type": "BASE TABLE", "columns": []map[string]any{{"name": "NRIC", "ordinal_position": 1, "data_type": "VARCHAR"}},
	}}
	code, body := ingestSF(env, sfBatch("sf-test-f4b-3a", sfID, svc, 0, 2, false, upAssets, nil))
	if code != http.StatusAccepted {
		t.Fatalf("upstream ingest: %d %v", code, body)
	}
	var upID string
	_ = env.pool.QueryRow(ctx, `SELECT id::text FROM catalog_assets WHERE asset_key=$1`, upKey).Scan(&upID)
	if _, err := env.pool.Exec(ctx, `INSERT INTO asset_classifications (asset_id, column_name, classification_id, source)
		SELECT $1::uuid, NULL, id, 'manual' FROM classifications WHERE code='pii'`, upID); err != nil {
		t.Fatalf("insert manual PII: %v", err)
	}

	// Ingest downstream dynamic table + edge in the final batch -> reconcile propagates PII.
	downAssets := []map[string]any{{
		"asset_key": downKey, "database": "TESTF4B_DB", "schema": "SCH_GOLD", "name": "DT_DRIVER_SUMMARY",
		"table_type": "DYNAMIC TABLE", "columns": []map[string]any{{"name": "NRIC", "ordinal_position": 1, "data_type": "VARCHAR"}},
	}}
	edges := []map[string]any{{"source_asset_key": upKey, "target_asset_key": downKey, "edge_source": "snowflake_ddl"}}
	colEdges := []map[string]any{{"source_asset_key": upKey, "source_column": "nric", "target_asset_key": downKey, "target_column": "nric", "transform": "Direct", "edge_source": "snowflake_ddl"}}
	code, body = ingestSF(env, sfBatchWithLineage("sf-test-f4b-3b", sfID, svc, downAssets, edges, colEdges))
	if code != http.StatusAccepted {
		t.Fatalf("downstream ingest: %d %v", code, body)
	}

	var propCount int
	_ = env.pool.QueryRow(ctx, `SELECT count(*) FROM asset_classifications ac JOIN classifications cl ON cl.id=ac.classification_id JOIN catalog_assets a ON a.id=ac.asset_id
		WHERE a.asset_key=$1 AND cl.code='pii' AND ac.source='propagated' AND ac.propagated_from_asset_id=$2::uuid AND ac.column_name IS NULL`, downKey, upID).Scan(&propCount)
	if propCount != 1 {
		t.Fatalf("propagated PII classification count = %d, want 1", propCount)
	}
	var auditCount int
	_ = env.pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action='classification.propagated' AND resource_id=(SELECT id::text FROM catalog_assets WHERE asset_key=$1)`, downKey).Scan(&auditCount)
	if auditCount < 1 {
		t.Fatalf("expected classification.propagated audit for downstream, got %d", auditCount)
	}
}

func TestFase4B_ServiceTestResultPersisted(t *testing.T) {
	env := setupEnv(t, "development")
	cleanupFase4B(t, env)
	t.Cleanup(func() { cleanupFase4B(t, env) })
	admin := env.login("admin@lensadata.local")
	ctx := context.Background()

	sfID, _ := createServiceHelper(t, env, admin, map[string]any{
		"name": "testf4b-sf4", "display_name": "Test F4B SF4", "platform": "snowflake",
		"connection_config": map[string]any{"account": "a", "username": "u", "auth_type": "password", "password": "pw"},
	})

	// Persist a last_test_result directly (worker is unreachable in tests) and verify GET exposes it.
	raw := `{"ok":true,"message":"Connected","capabilities":{"object_dependencies":true,"get_ddl_accessible":true}}`
	if _, err := env.pool.Exec(ctx, `UPDATE services SET last_test_status='ok', last_test_result=$1::jsonb WHERE id=$2::uuid`, raw, sfID); err != nil {
		t.Fatalf("update last_test_result: %v", err)
	}
	rec := env.do(http.MethodGet, "/api/v1/services/"+sfID, nil, admin, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get service: %d %s", rec.Code, rec.Body.String())
	}
	var detail struct {
		LastTestResult map[string]any `json:"last_test_result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if detail.LastTestResult == nil {
		t.Fatalf("last_test_result missing from service detail: %s", rec.Body.String())
	}
	caps, _ := detail.LastTestResult["capabilities"].(map[string]any)
	if caps["object_dependencies"] != true {
		t.Fatalf("last_test_result.capabilities.object_dependencies = %v, want true", caps["object_dependencies"])
	}
}
