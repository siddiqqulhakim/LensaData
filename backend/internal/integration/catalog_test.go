package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// dbtBatch builds a realistic dbt ingestion event payload.
func dbtBatch(runID string, batchIndex, batchTotal int, isFinal bool, assets []map[string]any, edges []map[string]any) map[string]any {
	if edges == nil {
		edges = []map[string]any{}
	}
	if assets == nil {
		assets = []map[string]any{}
	}
	return map[string]any{
		"event_type": "COMPLETE",
		"event_time": "2026-12-28T00:00:00Z",
		"producer":   "https://lensadata.local/ingestion-worker",
		"run_id":     runID,
		"job":        map[string]any{"namespace": "dbt", "name": "ingest"},
		"metadata": map[string]any{
			"lensadata_dbt": map[string]any{
				"batch_index": batchIndex,
				"batch_total": batchTotal,
				"is_final":    isFinal,
				"assets":      assets,
				"edges":       edges,
			},
		},
	}
}

func ingestDbt(env *testEnv, payload map[string]any) (int, map[string]any) {
	rec := env.do(http.MethodPost, "/api/v1/ingestion/events", payload, nil, map[string]string{"Authorization": "Bearer " + testServiceToken})
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return rec.Code, body
}

func cleanupCatalog(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	_, _ = pool.Exec(ctx, `DELETE FROM lineage_edges WHERE target_asset_id IN (SELECT id FROM catalog_assets WHERE asset_key LIKE 'test.%') OR source_asset_id IN (SELECT id FROM catalog_assets WHERE asset_key LIKE 'test.%')`)
	_, _ = pool.Exec(ctx, `DELETE FROM catalog_assets WHERE asset_key LIKE 'test.%'`)
	_, _ = pool.Exec(ctx, `DELETE FROM ingestion_runs WHERE run_id LIKE 'dbt-test-%'`)
}

func TestCatalogIngest_ValidAndQueries(t *testing.T) {
	env := setupEnv(t, "development")
	cleanupCatalog(t, env.pool.Pool)
	t.Cleanup(func() { cleanupCatalog(t, env.pool.Pool) })

	runID := "dbt-test-valid"
	assets := []map[string]any{
		{
			"asset_key":     "test.warehouse.raw.raw_orders",
			"platform":      "test",
			"asset_type":    "source",
			"description":   "Raw orders source",
			"domain_slug":   "mining",
			"dbt_unique_id": "source.pkg.raw.raw_orders",
			"columns": []map[string]any{
				{"name": "order_id", "ordinal_position": 1, "data_type": "NUMBER", "description": "Order id"},
			},
		},
		{
			"asset_key":       "test.warehouse.mart.fct_orders",
			"platform":        "test",
			"asset_type":      "model",
			"description":     "Orders fact table",
			"domain_slug":     "mining",
			"dbt_unique_id":   "model.pkg.fct_orders",
			"materialization": "table",
			"tags":            []string{"orders", "mart"},
			"columns": []map[string]any{
				{"name": "order_id", "ordinal_position": 1, "data_type": "NUMBER", "description": "Order id"},
				{"name": "order_amount", "ordinal_position": 2, "data_type": "NUMBER", "description": "Amount", "tags": []string{"measure"}},
			},
			"run_status": map[string]any{
				"status":       "success",
				"duration_ms":  1250.5,
				"completed_at": "2026-12-28T00:00:51Z",
				"message":      "CREATE TABLE (3 rows)",
			},
		},
	}
	edges := []map[string]any{
		{"source_asset_key": "test.warehouse.raw.raw_orders", "target_asset_key": "test.warehouse.mart.fct_orders"},
	}

	code, body := ingestDbt(env, dbtBatch(runID, 0, 1, true, assets, edges))
	if code != http.StatusAccepted {
		t.Fatalf("ingest status = %d, want 202 (body %v)", code, body)
	}
	if body["assets_upserted"].(float64) != 2 || body["edges_upserted"].(float64) != 1 {
		t.Fatalf("unexpected counts: %v", body)
	}

	ctx := context.Background()
	var assetCount, columnCount, edgeCount, runCount int
	_ = env.pool.QueryRow(ctx, `SELECT count(*) FROM catalog_assets WHERE asset_key LIKE 'test.%'`).Scan(&assetCount)
	_ = env.pool.QueryRow(ctx, `SELECT count(*) FROM catalog_columns c JOIN catalog_assets a ON a.id = c.asset_id WHERE a.asset_key LIKE 'test.%'`).Scan(&columnCount)
	_ = env.pool.QueryRow(ctx, `SELECT count(*) FROM lineage_edges e JOIN catalog_assets a ON a.id = e.target_asset_id WHERE a.asset_key LIKE 'test.%'`).Scan(&edgeCount)
	_ = env.pool.QueryRow(ctx, `SELECT count(*) FROM ingestion_runs WHERE run_id = $1 AND status = 'completed'`, runID).Scan(&runCount)
	if assetCount != 2 || columnCount != 3 || edgeCount != 1 || runCount != 1 {
		t.Fatalf("counts assets=%d columns=%d edges=%d runs=%d, want 2/3/1/1", assetCount, columnCount, edgeCount, runCount)
	}

	// API read: viewer (global metadata:read) sees the asset.
	viewer := env.login("viewer@lensadata.local")
	rec := env.do(http.MethodGet, "/api/v1/catalog/assets?q=fct_orders&limit=10&offset=0", nil, viewer, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("catalog list: %d %s", rec.Code, rec.Body.String())
	}
	var list struct {
		Assets []struct {
			ID          string `json:"id"`
			AssetKey    string `json:"asset_key"`
			ColumnCount int    `json:"column_count"`
			DomainSlug  string `json:"domain_slug"`
		} `json:"assets"`
		Total int `json:"total"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	if list.Total < 1 {
		t.Fatalf("expected at least 1 asset in search, got %+v", list)
	}
	var fctID string
	for _, a := range list.Assets {
		if a.AssetKey == "test.warehouse.mart.fct_orders" {
			fctID = a.ID
			if a.ColumnCount != 2 {
				t.Errorf("column_count = %d, want 2", a.ColumnCount)
			}
		}
	}
	if fctID == "" {
		t.Fatalf("fct_orders not found in list: %+v", list.Assets)
	}

	// Detail: columns ordered + upstream/downstream one hop.
	rec = env.do(http.MethodGet, "/api/v1/catalog/assets/"+fctID+"?depth=2", nil, viewer, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("catalog detail: %d %s", rec.Code, rec.Body.String())
	}
	var detail struct {
		Columns []struct {
			Name     string `json:"name"`
			DataType string `json:"data_type"`
		} `json:"columns"`
		Upstream []struct {
			AssetKey string `json:"asset_key"`
			Level    int    `json:"level"`
		} `json:"upstream"`
		Downstream []struct {
			AssetKey string `json:"asset_key"`
		} `json:"downstream"`
		Depth int `json:"depth"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &detail)
	if len(detail.Columns) != 2 || detail.Columns[0].Name != "order_id" || detail.Columns[0].DataType != "NUMBER" {
		t.Fatalf("columns = %+v", detail.Columns)
	}
	if len(detail.Upstream) != 1 || detail.Upstream[0].AssetKey != "test.warehouse.raw.raw_orders" || detail.Upstream[0].Level != 1 {
		t.Fatalf("upstream = %+v", detail.Upstream)
	}

	// Summary visible for global reader.
	rec = env.do(http.MethodGet, "/api/v1/catalog/summary", nil, viewer, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("catalog summary: %d %s", rec.Code, rec.Body.String())
	}
}

func TestCatalogIngest_Idempotent(t *testing.T) {
	env := setupEnv(t, "development")
	cleanupCatalog(t, env.pool.Pool)
	t.Cleanup(func() { cleanupCatalog(t, env.pool.Pool) })

	runID := "dbt-test-idem"
	assets := []map[string]any{
		{
			"asset_key":   "test.warehouse.staging.stg_items",
			"platform":    "test",
			"asset_type":  "model",
			"description": "Staging items",
			"domain_slug": "mining",
			"columns": []map[string]any{
				{"name": "item_id", "ordinal_position": 1, "data_type": "NUMBER", "description": "Item id"},
			},
		},
		{
			"asset_key":   "test.warehouse.mart.fct_items",
			"platform":    "test",
			"asset_type":  "model",
			"description": "Items fact",
			"domain_slug": "mining",
			"columns": []map[string]any{
				{"name": "item_id", "ordinal_position": 1, "data_type": "NUMBER", "description": "Item id"},
			},
		},
	}
	edges := []map[string]any{
		{"source_asset_key": "test.warehouse.staging.stg_items", "target_asset_key": "test.warehouse.mart.fct_items"},
	}

	for i := 0; i < 2; i++ {
		code, body := ingestDbt(env, dbtBatch(runID, 0, 1, true, assets, edges))
		if code != http.StatusAccepted {
			t.Fatalf("ingest #%d status = %d (%v)", i+1, code, body)
		}
	}

	ctx := context.Background()
	var assetCount, columnCount, edgeCount, runCount int
	_ = env.pool.QueryRow(ctx, `SELECT count(*) FROM catalog_assets WHERE asset_key LIKE 'test.%'`).Scan(&assetCount)
	_ = env.pool.QueryRow(ctx, `SELECT count(*) FROM catalog_columns c JOIN catalog_assets a ON a.id = c.asset_id WHERE a.asset_key LIKE 'test.%'`).Scan(&columnCount)
	_ = env.pool.QueryRow(ctx, `SELECT count(*) FROM lineage_edges e JOIN catalog_assets a ON a.id = e.target_asset_id WHERE a.asset_key LIKE 'test.%'`).Scan(&edgeCount)
	_ = env.pool.QueryRow(ctx, `SELECT count(*) FROM ingestion_runs WHERE run_id = $1`, runID).Scan(&runCount)
	if assetCount != 2 || columnCount != 2 || edgeCount != 1 || runCount != 1 {
		t.Fatalf("after 2x ingest: assets=%d columns=%d edges=%d runs=%d, want 2/2/1/1", assetCount, columnCount, edgeCount, runCount)
	}
}

func TestCatalogIngest_NonDestructiveMerge(t *testing.T) {
	env := setupEnv(t, "development")
	cleanupCatalog(t, env.pool.Pool)
	t.Cleanup(func() { cleanupCatalog(t, env.pool.Pool) })

	runID := "dbt-test-merge"
	// First ingest: description + column description + run status + tags.
	first := []map[string]any{{
		"asset_key":       "test.warehouse.mart.fct_keep",
		"platform":        "test",
		"asset_type":      "model",
		"description":     "Original description",
		"domain_slug":     "mining",
		"tags":            []string{"orders"},
		"materialization": "table",
		"columns": []map[string]any{
			{"name": "id", "ordinal_position": 1, "data_type": "NUMBER", "description": "Original col desc", "tags": []string{"pk"}},
		},
		"run_status": map[string]any{"status": "success", "duration_ms": 500.0, "completed_at": "2026-12-28T00:00:51Z"},
	}}
	if code, body := ingestDbt(env, dbtBatch(runID, 0, 1, true, first, nil)); code != http.StatusAccepted {
		t.Fatalf("first ingest: %d %v", code, body)
	}

	// Second ingest: empty description, no column description, no data_type, new tag.
	second := []map[string]any{{
		"asset_key":   "test.warehouse.mart.fct_keep",
		"platform":    "test",
		"asset_type":  "model",
		"description": "",
		"domain_slug": "mining",
		"tags":        []string{"finance"},
		"columns": []map[string]any{
			{"name": "id", "ordinal_position": 1},
		},
	}}
	if code, body := ingestDbt(env, dbtBatch(runID, 0, 1, true, second, nil)); code != http.StatusAccepted {
		t.Fatalf("second ingest: %d %v", code, body)
	}

	ctx := context.Background()
	var desc, materialization, colDesc, colType string
	var tags, cols, origin []string
	err := env.pool.QueryRow(ctx, `
		SELECT a.description, a.materialization, a.tags, a.source_origin,
		       c.description, c.data_type, c.tags
		FROM catalog_assets a JOIN catalog_columns c ON c.asset_id = a.id
		WHERE a.asset_key = 'test.warehouse.mart.fct_keep' AND c.name = 'id'
	`).Scan(&desc, &materialization, &tags, &origin, &colDesc, &colType, &cols)
	if err != nil {
		t.Fatalf("query merged asset: %v", err)
	}
	if desc != "Original description" {
		t.Errorf("description = %q, want preserved 'Original description'", desc)
	}
	if colDesc != "Original col desc" {
		t.Errorf("column description = %q, want preserved", colDesc)
	}
	if colType != "NUMBER" {
		t.Errorf("column data_type = %q, want preserved NUMBER", colType)
	}
	if materialization != "table" {
		t.Errorf("materialization = %q, want preserved table", materialization)
	}
	if len(tags) != 2 || tags[0] != "finance" || tags[1] != "orders" {
		t.Errorf("tags = %v, want union [finance orders]", tags)
	}
}

func TestCatalogRBAC_DomainScoping(t *testing.T) {
	env := setupEnv(t, "development")
	cleanupCatalog(t, env.pool.Pool)
	t.Cleanup(func() { cleanupCatalog(t, env.pool.Pool) })

	runID := "dbt-test-rbac"
	assets := []map[string]any{
		{"asset_key": "test.warehouse.mining.tbl_mining", "platform": "test", "asset_type": "model", "domain_slug": "mining", "description": "Mining only"},
		{"asset_key": "test.warehouse.processing.tbl_processing", "platform": "test", "asset_type": "model", "domain_slug": "processing", "description": "Processing only"},
	}
	if code, body := ingestDbt(env, dbtBatch(runID, 0, 1, true, assets, nil)); code != http.StatusAccepted {
		t.Fatalf("ingest: %d %v", code, body)
	}

	// norole -> 403 on every catalog endpoint.
	norole := env.login("norole@lensadata.local")
	for _, path := range []string{"/api/v1/catalog/assets", "/api/v1/catalog/summary"} {
		rec := env.do(http.MethodGet, path, nil, norole, nil)
		if rec.Code != http.StatusForbidden {
			t.Errorf("norole GET %s = %d, want 403", path, rec.Code)
		}
	}

	// steward (data_steward scoped to mining) sees only mining assets.
	steward := env.login("steward@lensadata.local")
	rec := env.do(http.MethodGet, "/api/v1/catalog/assets?limit=100&offset=0&q=test.warehouse", nil, steward, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("steward list: %d %s", rec.Code, rec.Body.String())
	}
	var list struct {
		Assets []struct {
			ID         string `json:"id"`
			AssetKey   string `json:"asset_key"`
			DomainSlug string `json:"domain_slug"`
		} `json:"assets"`
		Total int `json:"total"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	if len(list.Assets) == 0 {
		t.Fatal("steward should see at least the mining asset")
	}
	var miningID, processingID string
	for _, a := range list.Assets {
		if a.AssetKey == "test.warehouse.processing.tbl_processing" {
			t.Errorf("steward must not see processing asset, got %+v", a)
		}
		if a.AssetKey == "test.warehouse.mining.tbl_mining" {
			miningID = a.ID
		}
	}
	if miningID == "" {
		t.Fatal("steward should see mining asset")
	}

	// steward detail for a processing asset -> 403.
	rec = env.do(http.MethodGet, "/api/v1/catalog/assets/"+miningID, nil, steward, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("steward detail mining: %d %s", rec.Code, rec.Body.String())
	}

	// admin (global) sees both domains.
	admin := env.login("admin@lensadata.local")
	rec = env.do(http.MethodGet, "/api/v1/catalog/assets?limit=100&offset=0&q=test.warehouse", nil, admin, nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	for _, a := range list.Assets {
		if a.AssetKey == "test.warehouse.processing.tbl_processing" {
			processingID = a.ID
		}
	}
	if processingID == "" {
		t.Fatal("admin should see processing asset")
	}
	// steward asking for processing detail -> 403
	rec = env.do(http.MethodGet, "/api/v1/catalog/assets/"+processingID, nil, steward, nil)
	if rec.Code != http.StatusForbidden {
		t.Errorf("steward detail processing: got %d, want 403", rec.Code)
	}
}

func TestCatalogIngest_EdgeStubCreated(t *testing.T) {
	env := setupEnv(t, "development")
	cleanupCatalog(t, env.pool.Pool)
	t.Cleanup(func() { cleanupCatalog(t, env.pool.Pool) })

	runID := "dbt-test-stub"
	assets := []map[string]any{
		{"asset_key": "test.warehouse.mart.tbl_down", "platform": "test", "asset_type": "model", "domain_slug": "mining", "description": "Downstream"},
	}
	edges := []map[string]any{
		{"source_asset_key": "test.warehouse.raw.tbl_unknown_upstream", "target_asset_key": "test.warehouse.mart.tbl_down"},
	}
	code, body := ingestDbt(env, dbtBatch(runID, 0, 1, true, assets, edges))
	if code != http.StatusAccepted {
		t.Fatalf("ingest: %d %v", code, body)
	}
	ctx := context.Background()
	var count int
	_ = env.pool.QueryRow(ctx, `
		SELECT count(*) FROM catalog_assets
		WHERE asset_key = 'test.warehouse.raw.tbl_unknown_upstream' AND meta->>'stub' = 'true' AND asset_type = 'source'
	`).Scan(&count)
	if count != 1 {
		t.Fatalf("stub asset not created (count=%d)", count)
	}
	_ = time.Now()
}

func TestCatalogIngest_ColumnEdgesAndGraph(t *testing.T) {
	env := setupEnv(t, "development")
	cleanupCatalog(t, env.pool.Pool)
	t.Cleanup(func() { cleanupCatalog(t, env.pool.Pool) })

	runID := "dbt-test-cols"
	assets := []map[string]any{
		{
			"asset_key": "test.warehouse.raw.raw_src", "platform": "test", "asset_type": "source", "domain_slug": "mining",
			"columns": []map[string]any{
				{"name": "id", "ordinal_position": 1, "data_type": "NUMBER"},
				{"name": "name", "ordinal_position": 2, "data_type": "TEXT"},
				{"name": "amount", "ordinal_position": 3, "data_type": "NUMBER"},
			},
		},
		{
			"asset_key": "test.warehouse.mart.fct_calc", "platform": "test", "asset_type": "model", "domain_slug": "mining",
			"columns": []map[string]any{
				{"name": "id", "ordinal_position": 1, "data_type": "NUMBER"},
				{"name": "name", "ordinal_position": 2, "data_type": "TEXT"},
				{"name": "amount", "ordinal_position": 3, "data_type": "NUMBER"},
			},
		},
	}
	edges := []map[string]any{
		{"source_asset_key": "test.warehouse.raw.raw_src", "target_asset_key": "test.warehouse.mart.fct_calc"},
	}
	colEdges := []map[string]any{
		{"source_asset_key": "test.warehouse.raw.raw_src", "source_column": "id", "target_asset_key": "test.warehouse.mart.fct_calc", "target_column": "id", "transform": "SQL"},
		{"source_asset_key": "test.warehouse.raw.raw_src", "source_column": "name", "target_asset_key": "test.warehouse.mart.fct_calc", "target_column": "name", "transform": "Direct"},
		{"source_asset_key": "test.warehouse.raw.raw_src", "source_column": "amount", "target_asset_key": "test.warehouse.mart.fct_calc", "target_column": "amount", "transform": "Derived"},
		{"source_asset_key": "test.warehouse.raw.raw_src", "source_column": "id", "target_asset_key": "test.warehouse.mart.fct_calc", "target_column": "id", "transform": "Direct"},
	}
	payload := dbtBatch(runID, 0, 1, true, assets, edges)
	payload["metadata"].(map[string]any)["lensadata_dbt"].(map[string]any)["column_edges"] = colEdges

	// Ingest twice to verify idempotency.
	for i := 0; i < 2; i++ {
		code, body := ingestDbt(env, payload)
		if code != http.StatusAccepted {
			t.Fatalf("ingest #%d: %d %v", i+1, code, body)
		}
		if body["column_edges_upserted"].(float64) != 4 {
			t.Fatalf("column_edges_upserted = %v, want 4", body["column_edges_upserted"])
		}
	}

	ctx := context.Background()
	var colEdgeCount int
	_ = env.pool.QueryRow(ctx, `
		SELECT count(*) FROM lineage_column_edges e
		JOIN catalog_assets a ON a.id = e.to_asset_id
		WHERE a.asset_key = 'test.warehouse.mart.fct_calc'
	`).Scan(&colEdgeCount)
	if colEdgeCount != 3 {
		t.Fatalf("column edges count = %d, want 3 (one transform wins on conflict)", colEdgeCount)
	}

	viewer := env.login("viewer@lensadata.local")
	rec := env.do(http.MethodGet, "/api/v1/catalog/assets?q=fct_calc&limit=10", nil, viewer, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list: %d %s", rec.Code, rec.Body.String())
	}
	var list struct {
		Assets []struct{ ID string `json:"id"` } `json:"assets"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	if len(list.Assets) == 0 {
		t.Fatal("fct_calc not found")
	}
	rec = env.do(http.MethodGet, "/api/v1/catalog/assets/"+list.Assets[0].ID+"?depth=3", nil, viewer, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("detail: %d %s", rec.Code, rec.Body.String())
	}
	var detail struct {
		Graph struct {
			Nodes []struct {
				ID      string `json:"id"`
				AssetKey string `json:"asset_key"`
				Level   int    `json:"level"`
				Columns []struct{ Name string `json:"name"` } `json:"columns"`
			} `json:"nodes"`
			Edges       []struct{ From, To string } `json:"edges"`
			ColumnEdges []struct {
				From      string `json:"from"`
				FromColumn string `json:"from_column"`
				To        string `json:"to"`
				ToColumn  string `json:"to_column"`
				Transform string `json:"transform"`
			} `json:"column_edges"`
			Truncated bool `json:"truncated"`
		} `json:"graph"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	if len(detail.Graph.Nodes) != 2 {
		t.Fatalf("graph nodes = %d, want 2", len(detail.Graph.Nodes))
	}
	if len(detail.Graph.Edges) != 1 {
		t.Fatalf("graph edges = %d, want 1", len(detail.Graph.Edges))
	}
	if len(detail.Graph.ColumnEdges) != 3 {
		t.Fatalf("graph column_edges = %d, want 3", len(detail.Graph.ColumnEdges))
	}
	for _, n := range detail.Graph.Nodes {
		if len(n.Columns) != 3 {
			t.Errorf("node %s columns = %d, want 3", n.AssetKey, len(n.Columns))
		}
	}
	if detail.Graph.Truncated {
		t.Errorf("truncated = true, want false")
	}
}
