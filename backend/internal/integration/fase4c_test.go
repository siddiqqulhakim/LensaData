package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
)

func cleanupFase4C(t *testing.T, env *testEnv) {
	t.Helper()
	ctx := context.Background()
	_, _ = env.pool.Exec(ctx, `DELETE FROM ingestion_run_logs WHERE run_id LIKE 'test-f4c-%'`)
	_, _ = env.pool.Exec(ctx, `DELETE FROM catalog_assets WHERE asset_key LIKE 'testf4c.%'`)
	_, _ = env.pool.Exec(ctx, `DELETE FROM services WHERE name LIKE 'testf4c-%'`)
}

func TestFase4C_RunLogsPostAndList(t *testing.T) {
	env := setupEnv(t, "development")
	cleanupFase4C(t, env)
	t.Cleanup(func() { cleanupFase4C(t, env) })
	admin := env.login("admin@lensadata.local")
	viewer := env.login("viewer@lensadata.local")
	norole := env.login("norole@lensadata.local")
	runID := "test-f4c-run-1"

	// Session auth is rejected on POST (service token only).
	if rec := env.do(http.MethodPost, "/api/v1/ingestion/runs/"+runID+"/logs", map[string]any{
		"entries": []map[string]any{{"level": "info", "message": "x"}},
	}, admin, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("session POST run logs: %d, want 401", rec.Code)
	}
	// Wrong service token -> 401.
	if rec := env.do(http.MethodPost, "/api/v1/ingestion/runs/"+runID+"/logs", map[string]any{
		"entries": []map[string]any{{"level": "info", "message": "x"}},
	}, nil, map[string]string{"Authorization": "Bearer wrong-token"}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad token POST run logs: %d, want 401", rec.Code)
	}

	// Valid service-token POST stores entries.
	entries := map[string]any{"entries": []map[string]any{
		{"level": "info", "logger": "metadata_worker", "message": "snowflake_run_started", "extra": map[string]any{"service": "svc"}},
		{"level": "debug", "logger": "metadata_worker.snowflake", "message": "sql_query", "extra": map[string]any{"sql": "SELECT 1"}},
		{"level": "warning", "logger": "metadata_worker.snowflake", "message": "sql_error", "extra": map[string]any{"error": "denied"}},
		{"level": "bogus", "logger": "x", "message": "normalized"},
	}}
	rec := env.do(http.MethodPost, "/api/v1/ingestion/runs/"+runID+"/logs", entries, nil, map[string]string{
		"Authorization": "Bearer " + testServiceToken,
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST run logs: %d %s", rec.Code, rec.Body.String())
	}
	var postResp struct {
		Accepted int `json:"accepted"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &postResp)
	if postResp.Accepted != 4 {
		t.Fatalf("accepted = %d, want 4", postResp.Accepted)
	}

	// GET requires session + ingestion:run/admin:manage.
	if rec := env.do(http.MethodGet, "/api/v1/ingestion/runs/"+runID+"/logs", nil, viewer, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer GET run logs: %d, want 403", rec.Code)
	}
	if rec := env.do(http.MethodGet, "/api/v1/ingestion/runs/"+runID+"/logs", nil, norole, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("norole GET run logs: %d, want 403", rec.Code)
	}
	rec = env.do(http.MethodGet, "/api/v1/ingestion/runs/"+runID+"/logs", nil, admin, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin GET run logs: %d %s", rec.Code, rec.Body.String())
	}
	var list struct {
		RunID string `json:"run_id"`
		Total int    `json:"total"`
		Logs  []struct {
			ID      int64          `json:"id"`
			Level   string         `json:"level"`
			Logger  string         `json:"logger"`
			Message string         `json:"message"`
			Extra   map[string]any `json:"extra"`
		} `json:"logs"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if list.RunID != runID || list.Total != 4 || len(list.Logs) != 4 {
		t.Fatalf("unexpected list: %+v", list)
	}
	if list.Logs[1].Level != "debug" || list.Logs[1].Message != "sql_query" || list.Logs[1].Extra["sql"] != "SELECT 1" {
		t.Fatalf("debug sql entry mismatch: %+v", list.Logs[1])
	}
	if list.Logs[3].Level != "info" {
		t.Fatalf("bogus level normalized to %q, want info", list.Logs[3].Level)
	}

	// after_id pagination.
	rec = env.do(http.MethodGet, "/api/v1/ingestion/runs/"+runID+"/logs?after_id="+jsonInt(list.Logs[1].ID), nil, admin, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("after_id GET: %d", rec.Code)
	}
	var tail struct {
		Logs []struct {
			ID int64 `json:"id"`
		} `json:"logs"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &tail)
	if len(tail.Logs) != 2 {
		t.Fatalf("after_id logs = %d, want 2", len(tail.Logs))
	}

	// tail=true returns the latest N entries (oldest first) and ignores after_id.
	rec = env.do(http.MethodGet, "/api/v1/ingestion/runs/"+runID+"/logs?tail=true&limit=2&after_id=0", nil, admin, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("tail GET: %d %s", rec.Code, rec.Body.String())
	}
	var tailLatest struct {
		Total int `json:"total"`
		Logs  []struct {
			ID int64 `json:"id"`
		} `json:"logs"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &tailLatest)
	if tailLatest.Total != 4 || len(tailLatest.Logs) != 2 {
		t.Fatalf("tail logs = %+v, want 2 of 4", tailLatest)
	}
	if tailLatest.Logs[0].ID != list.Logs[2].ID || tailLatest.Logs[1].ID != list.Logs[3].ID {
		t.Fatalf("tail ids = %v, want last two %v", tailLatest.Logs, []int64{list.Logs[2].ID, list.Logs[3].ID})
	}
}

func TestFase4C_IngestionEventAppendsApiRunLog(t *testing.T) {
	env := setupEnv(t, "development")
	cleanupFase4C(t, env)
	cleanupFase4A(t, env)
	t.Cleanup(func() { cleanupFase4C(t, env); cleanupFase4A(t, env) })
	admin := env.login("admin@lensadata.local")
	runID := "test-f4c-sf-run"

	svcID, _ := createServiceHelper(t, env, admin, map[string]any{
		"name": "testf4c-sf", "display_name": "Test F4C SF", "platform": "snowflake",
		"connection_config": map[string]any{
			"account": "a", "username": "u", "auth_type": "password", "password": "pw",
		},
	})
	payload := sfBatch(runID, svcID, "testf4c-sf", 0, 1, true, []map[string]any{
		{
			"asset_key": "testf4c.svc_db.sch.tbl", "database": "testf4c_db", "schema": "sch", "name": "tbl",
			"table_type": "BASE TABLE", "asset_type": "table", "columns": []map[string]any{}, "object_tags": []map[string]any{},
		},
	}, nil)
	code, body := ingestSF(env, payload)
	if code != http.StatusAccepted {
		t.Fatalf("ingest: %d %v", code, body)
	}
	rec := env.do(http.MethodGet, "/api/v1/ingestion/runs/"+runID+"/logs", nil, admin, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get logs: %d %s", rec.Code, rec.Body.String())
	}
	var list struct {
		Total int `json:"total"`
		Logs  []struct {
			Logger  string         `json:"logger"`
			Message string         `json:"message"`
			Extra   map[string]any `json:"extra"`
		} `json:"logs"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	if list.Total != 1 || list.Logs[0].Message != "api_event_processed" {
		t.Fatalf("expected 1 api_event_processed log, got %+v", list)
	}
	if list.Logs[0].Logger != "api.ingestion" || list.Logs[0].Extra["facet"] != "snowflake" {
		t.Fatalf("unexpected api log entry: %+v", list.Logs[0])
	}
	cleanupCtx := context.Background()
	_, _ = env.pool.Exec(cleanupCtx, `DELETE FROM catalog_assets WHERE asset_key LIKE 'testf4c.%'`)
}

func jsonInt(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}
