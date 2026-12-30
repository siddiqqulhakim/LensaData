package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func cleanupFase4CFix(t *testing.T, env *testEnv) {
	t.Helper()
	ctx := context.Background()
	_, _ = env.pool.Exec(ctx, `DELETE FROM lineage_column_edges WHERE from_asset_id IN (SELECT id FROM catalog_assets WHERE asset_key LIKE 'testf4cfix%') OR to_asset_id IN (SELECT id FROM catalog_assets WHERE asset_key LIKE 'testf4cfix%')`)
	_, _ = env.pool.Exec(ctx, `DELETE FROM lineage_edges WHERE source_asset_id IN (SELECT id FROM catalog_assets WHERE asset_key LIKE 'testf4cfix%') OR target_asset_id IN (SELECT id FROM catalog_assets WHERE asset_key LIKE 'testf4cfix%')`)
	_, _ = env.pool.Exec(ctx, `DELETE FROM catalog_columns WHERE asset_id IN (SELECT id FROM catalog_assets WHERE asset_key LIKE 'testf4cfix%')`)
	_, _ = env.pool.Exec(ctx, `DELETE FROM catalog_assets WHERE asset_key LIKE 'testf4cfix%'`)
	_, _ = env.pool.Exec(ctx, `DELETE FROM ingestion_runs WHERE run_id LIKE 'query-f4cfix-%' OR run_id LIKE 'sf-f4cfix-%' OR run_id LIKE 'dbt-f4cfix-%'`)
}

// Query-history ingestion must not mark its targets as dbt origin: only real
// dbt ingestion (dbt facet) sets source_origin 'dbt'.
func TestFase4CFix_QueryHistoryDoesNotSetDbtOrigin(t *testing.T) {
	env := setupEnv(t, "development")
	cleanupFase4CFix(t, env)
	t.Cleanup(func() { cleanupFase4CFix(t, env) })

	targetKey := "testf4cfix.svc_db.sch.target_table"
	upstreamKey := "testf4cfix.svc_db.sch.upstream_table"
	payload := map[string]any{
		"event_type": "COMPLETE",
		"event_time": "2026-12-29T00:00:00Z",
		"producer":   "https://lensadata.local/ingestion-worker",
		"run_id":     "query-f4cfix-q1",
		"job":        map[string]any{"namespace": "query_history", "name": "f4cfix-q1"},
		"metadata": map[string]any{
			"lensadata_queries": map[string]any{
				"batch_index": 0, "batch_total": 1, "is_final": true,
				"queries": []map[string]any{
					{
						"query_id":         "f4cfix-q1",
						"dialect":          "snowflake",
						"target_asset_key": targetKey,
						"target_asset": map[string]any{
							"asset_key": targetKey, "platform": "snowflake",
							"database": "svc_db", "schema": "sch", "name": "target_table",
							"asset_type": "table",
							"columns":    []map[string]any{{"name": "id"}},
						},
						"table_edges": []map[string]any{
							{"source_asset_key": upstreamKey, "target_asset_key": targetKey},
						},
						"column_edges": []map[string]any{},
					},
				},
			},
		},
	}
	rec := env.do(http.MethodPost, "/api/v1/ingestion/events", payload, nil, map[string]string{
		"Authorization": "Bearer " + testServiceToken,
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("ingest query event: %d %s", rec.Code, rec.Body.String())
	}

	ctx := context.Background()
	var targetOrigin, stubOrigin []string
	if err := env.pool.QueryRow(ctx, `SELECT source_origin FROM catalog_assets WHERE asset_key=$1`, targetKey).Scan(&targetOrigin); err != nil {
		t.Fatalf("target asset not found: %v", err)
	}
	if err := env.pool.QueryRow(ctx, `SELECT source_origin FROM catalog_assets WHERE asset_key=$1`, upstreamKey).Scan(&stubOrigin); err != nil {
		t.Fatalf("stub upstream not found: %v", err)
	}
	contains := func(list []string, want string) bool {
		for _, s := range list {
			if s == want {
				return true
			}
		}
		return false
	}
	if contains(targetOrigin, "dbt") {
		t.Fatalf("query-history target source_origin = %v, must not include dbt", targetOrigin)
	}
	if contains(stubOrigin, "dbt") {
		t.Fatalf("query-history stub source_origin = %v, must not include dbt", stubOrigin)
	}

	// A real dbt ingest afterwards still adds 'dbt' to the same asset.
	dbtPayload := map[string]any{
		"event_type": "COMPLETE",
		"event_time": "2026-12-29T00:00:00Z",
		"producer":   "https://lensadata.local/ingestion-worker",
		"run_id":     "dbt-f4cfix-r1",
		"job":        map[string]any{"namespace": "dbt", "name": "ingest"},
		"metadata": map[string]any{
			"lensadata_dbt": map[string]any{
				"batch_index": 0, "batch_total": 1, "is_final": true,
				"assets": []map[string]any{
					{
						"asset_key": targetKey, "asset_type": "model", "platform": "snowflake",
						"database": "svc_db", "schema": "sch", "name": "target_table",
						"dbt_unique_id": "model.pkg.target_table",
					},
				},
				"edges": []map[string]any{},
			},
		},
	}
	rec = env.do(http.MethodPost, "/api/v1/ingestion/events", dbtPayload, nil, map[string]string{
		"Authorization": "Bearer " + testServiceToken,
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("ingest dbt event: %d %s", rec.Code, rec.Body.String())
	}
	if err := env.pool.QueryRow(ctx, `SELECT source_origin FROM catalog_assets WHERE asset_key=$1`, targetKey).Scan(&targetOrigin); err != nil {
		t.Fatalf("target asset reload: %v", err)
	}
	if !contains(targetOrigin, "dbt") {
		t.Fatalf("after dbt ingest source_origin = %v, want dbt included", targetOrigin)
	}
	var raw string
	_ = env.pool.QueryRow(ctx, `SELECT json_build_object('origin', source_origin)::text FROM catalog_assets WHERE asset_key=$1`, targetKey).Scan(&raw)
	_ = json.Unmarshal([]byte(raw), &struct{}{})
}

// Fase 4E: query-history batches with the parent Snowflake run_id fold into that
// run (no separate query_history row, parent status untouched) and tmp objects
// are filtered out by the parser.
func TestFase4E_QueryHistoryFoldsIntoParentRun(t *testing.T) {
	env := setupEnv(t, "development")
	cleanupFase4CFix(t, env)
	t.Cleanup(func() { cleanupFase4CFix(t, env) })
	ctx := context.Background()

	parentRun := "sf-f4cfix-parent"
	if _, err := env.pool.Exec(ctx, `INSERT INTO ingestion_runs (source_type, run_id, producer, status, summary, started_at)
		VALUES ('snowflake', $1, 'lensadata-ui', 'running', '{}'::jsonb, now())`, parentRun); err != nil {
		t.Fatalf("seed parent run: %v", err)
	}

	targetKey := "testf4cfix.svc_db.sch.target_table"
	upstreamKey := "testf4cfix.svc_db.sch.upstream_table"
	payload := map[string]any{
		"event_type": "COMPLETE",
		"event_time": "2026-12-29T00:00:00Z",
		"producer":   "https://lensadata.local/ingestion-worker",
		"run_id":     parentRun,
		"job":        map[string]any{"namespace": "query_history", "name": "f4cfix-q1"},
		"metadata": map[string]any{
			"lensadata_queries": map[string]any{
				"batch_index": 0, "batch_total": 1, "is_final": true,
				"queries": []map[string]any{
					{
						"query_id": "f4cfix-q1", "dialect": "snowflake",
						"target_asset_key": targetKey,
						"target_asset": map[string]any{
							"asset_key": targetKey, "platform": "snowflake",
							"database": "svc_db", "schema": "sch", "name": "target_table",
							"asset_type": "table",
							"columns":    []map[string]any{{"name": "id"}},
						},
						"table_edges": []map[string]any{
							{"source_asset_key": upstreamKey, "target_asset_key": targetKey},
						},
						"column_edges": []map[string]any{},
					},
				},
			},
		},
	}
	rec := env.do(http.MethodPost, "/api/v1/ingestion/events", payload, nil, map[string]string{
		"Authorization": "Bearer " + testServiceToken,
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("ingest query event: %d %s", rec.Code, rec.Body.String())
	}

	var count int
	if err := env.pool.QueryRow(ctx, `SELECT count(*) FROM ingestion_runs WHERE run_id = $1`, parentRun).Scan(&count); err != nil {
		t.Fatalf("count parent runs: %v", err)
	}
	if count != 1 {
		t.Fatalf("parent run rows = %d, want 1", count)
	}
	if err := env.pool.QueryRow(ctx, `SELECT count(*) FROM ingestion_runs WHERE source_type='query_history' AND run_id = $1`, parentRun).Scan(&count); err != nil {
		t.Fatalf("count query_history rows: %v", err)
	}
	if count != 0 {
		t.Fatalf("query_history run rows = %d, want 0", count)
	}
	var status string
	var edges, colEdges int
	var summary string
	if err := env.pool.QueryRow(ctx, `SELECT status, edges_upserted, column_edges_upserted, summary::text FROM ingestion_runs WHERE run_id=$1`, parentRun).Scan(&status, &edges, &colEdges, &summary); err != nil {
		t.Fatalf("reload parent run: %v", err)
	}
	if status != "running" {
		t.Fatalf("parent status changed to %q, want running", status)
	}
	if edges != 1 {
		t.Fatalf("parent edges_upserted = %d, want 1", edges)
	}
	if !strings.Contains(summary, `"query_history"`) {
		t.Fatalf("parent summary missing query_history stats: %s", summary)
	}
}
