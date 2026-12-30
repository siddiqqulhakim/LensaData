package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func cleanupFase4A(t *testing.T, env *testEnv) {
	t.Helper()
	ctx := context.Background()
	_, _ = env.pool.Exec(ctx, `DELETE FROM lineage_edges WHERE target_asset_id IN (SELECT id FROM catalog_assets WHERE asset_key LIKE 'testf4a%') OR source_asset_id IN (SELECT id FROM catalog_assets WHERE asset_key LIKE 'testf4a%')`)
	_, _ = env.pool.Exec(ctx, `DELETE FROM catalog_assets WHERE asset_key LIKE 'testf4a%'`)
	_, _ = env.pool.Exec(ctx, `DELETE FROM ingestion_runs WHERE run_id LIKE 'sf-test-%' OR run_id LIKE 'dbt-test-f4a-%'`)
	_, _ = env.pool.Exec(ctx, `DELETE FROM tags WHERE fqn LIKE 'snowflake.test_tag%'`)
	_, _ = env.pool.Exec(ctx, `DELETE FROM services WHERE target_service_id IN (SELECT id FROM services WHERE name LIKE 'testf4a-%' OR name LIKE 'testf4f-%')`)
	_, _ = env.pool.Exec(ctx, `DELETE FROM services WHERE name LIKE 'testf4a-%' OR name LIKE 'testf4f-%'`)
}

func sfBasePayload(runID string) map[string]any {
	return map[string]any{
		"event_type": "COMPLETE",
		"event_time": "2026-12-29T00:00:00Z",
		"producer":   "https://lensadata.local/ingestion-worker",
		"run_id":     runID,
		"job":        map[string]any{"namespace": "snowflake", "name": "ingest"},
	}
}

func sfBatch(runID, serviceID, serviceName string, batchIndex, batchTotal int, finalize bool, assets []map[string]any, warnings []string) map[string]any {
	if warnings == nil {
		warnings = []string{}
	}
	if assets == nil {
		assets = []map[string]any{}
	}
	payload := sfBasePayload(runID)
	payload["metadata"] = map[string]any{
		"lensadata_snowflake": map[string]any{
			"batch_index":  batchIndex,
			"batch_total":  batchTotal,
			"is_final":     finalize,
			"finalize":     finalize,
			"service_id":   serviceID,
			"service_name": serviceName,
			"scope": map[string]any{
				"databases":     []string{"testf4a_db"},
				"schemas":       []string{},
				"include_views": true,
			},
			"assets":   assets,
			"warnings": warnings,
		},
	}
	return payload
}

func ingestSF(env *testEnv, payload map[string]any) (int, map[string]any) {
	rec := env.do(http.MethodPost, "/api/v1/ingestion/events", payload, nil, map[string]string{"Authorization": "Bearer " + testServiceToken})
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return rec.Code, body
}

func createServiceHelper(t *testing.T, env *testEnv, admin []*http.Cookie, body map[string]any) (string, map[string]any) {
	t.Helper()
	rec := env.do(http.MethodPost, "/api/v1/services", body, admin, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create service %v: %d %s", body["name"], rec.Code, rec.Body.String())
	}
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return out["id"].(string), out
}

func TestFase4A_ServiceCRUDAndSecretMasking(t *testing.T) {
	env := setupEnv(t, "development")
	cleanupFase4A(t, env)
	t.Cleanup(func() { cleanupFase4A(t, env) })
	admin := env.login("admin@lensadata.local")
	viewer := env.login("viewer@lensadata.local")
	norole := env.login("norole@lensadata.local")

	// viewer can list (metadata:read) but cannot create (needs ingestion:run/admin).
	createBody := map[string]any{
		"name": "testf4a-sf", "display_name": "Test SF", "platform": "snowflake",
		"connection_config": map[string]any{
			"account": "acct.example", "username": "SVC_X", "auth_type": "password",
			"password": "pw", "role": "R", "warehouse": "W",
			"databases_include": []string{"TESTF4A_DB"},
		},
	}
	if rec := env.do(http.MethodPost, "/api/v1/services", createBody, viewer, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer create service: %d, want 403", rec.Code)
	}
	if rec := env.do(http.MethodGet, "/api/v1/services", nil, norole, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("norole list services: %d, want 403", rec.Code)
	}
	if rec := env.do(http.MethodGet, "/api/v1/services", nil, viewer, nil); rec.Code != http.StatusOK {
		t.Fatalf("viewer list services: %d, want 200", rec.Code)
	}

	// Validation: invalid name / platform / missing credentials.
	if rec := env.do(http.MethodPost, "/api/v1/services", map[string]any{"name": "Bad Name", "platform": "snowflake"}, admin, nil); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid name: %d, want 422", rec.Code)
	}
	if rec := env.do(http.MethodPost, "/api/v1/services", map[string]any{"name": "testf4a-bad", "platform": "oracle"}, admin, nil); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid platform: %d, want 422", rec.Code)
	}
	badCfg := map[string]any{"name": "testf4a-bad", "platform": "snowflake", "connection_config": map[string]any{"account": "a", "username": "u"}}
	if rec := env.do(http.MethodPost, "/api/v1/services", badCfg, admin, nil); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("missing auth_type: %d, want 422", rec.Code)
	}

	// Create valid Snowflake service with a typed password: it must be stored
	// encrypted (secrets_enc) and never returned in connection_config.
	createBody["connection_config"].(map[string]any)["password"] = "PLAINTEXT_SHOULD_NOT_PERSIST"
	sfID, created := createServiceHelper(t, env, admin, createBody)
	cfgStr, _ := json.Marshal(created["connection_config"])
	var cfgMap map[string]any
	_ = json.Unmarshal(cfgStr, &cfgMap)
	if _, exists := cfgMap["password"]; exists {
		t.Fatalf("plaintext password leaked into stored connection_config: %s", cfgStr)
	}
	if _, exists := cfgMap["password_env"]; exists {
		t.Fatalf("legacy password_env should not be stored: %s", cfgStr)
	}
	if _, leaked := created["pLensadata"]; leaked {
		t.Fatalf("unexpected field")
	}
	// Raw DB blob must be encrypted (not contain the plaintext).
	var secretsBlob []byte
	if err := env.pool.QueryRow(context.Background(), `SELECT secrets_enc FROM services WHERE id=$1::uuid`, sfID).Scan(&secretsBlob); err != nil {
		t.Fatalf("read secrets_enc: %v", err)
	}
	if len(secretsBlob) == 0 || strings.Contains(string(secretsBlob), "PLAINTEXT_SHOULD_NOT_PERSIST") {
		t.Fatalf("secrets_enc missing or plaintext: %v", secretsBlob)
	}

	// Duplicate name -> 409.
	if rec := env.do(http.MethodPost, "/api/v1/services", createBody, admin, nil); rec.Code != http.StatusConflict {
		t.Fatalf("duplicate service: %d, want 409", rec.Code)
	}

	// Detail reports credential flags (password configured, never the value).
	rec := env.do(http.MethodGet, "/api/v1/services/"+sfID, nil, admin, nil)
	var detail map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &detail)
	cc, _ := detail["credentials_configured"].(map[string]any)
	if cc["password"] != true {
		t.Fatalf("credentials_configured.password = %v, want true (%v)", cc["password"], detail["credentials_configured"])
	}
	if _, exists := detail["connection_config"].(map[string]any)["password"]; exists {
		t.Fatalf("password must never be returned: %v", detail["connection_config"])
	}

	// Missing typed password -> 422.
	if rec := env.do(http.MethodPost, "/api/v1/services", map[string]any{
		"name": "testf4a-nopw", "platform": "snowflake",
		"connection_config": map[string]any{"account": "a", "username": "u", "auth_type": "password"},
	}, admin, nil); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("missing password: %d, want 422", rec.Code)
	}
	// Key-pair without private_key -> 422.
	if rec := env.do(http.MethodPost, "/api/v1/services", map[string]any{
		"name": "testf4a-nokey", "platform": "snowflake",
		"connection_config": map[string]any{"account": "a", "username": "u", "auth_type": "key_pair"},
	}, admin, nil); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("missing private_key: %d, want 422", rec.Code)
	}

	// Patch service.
	rec = env.do(http.MethodPatch, "/api/v1/services/"+sfID, map[string]any{"display_name": "Test SF Updated", "description": "d"}, admin, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch service: %d %s", rec.Code, rec.Body.String())
	}

	// Create dbt service targeting the Snowflake service.
	dbtID, dbtCreated := createServiceHelper(t, env, admin, map[string]any{
		"name": "testf4a-dbt", "display_name": "Test dbt", "platform": "dbt", "target_service_id": sfID,
	})
	if dbtCreated["target_service_name"] != "testf4a-sf" {
		t.Fatalf("dbt target_service_name = %v, want testf4a-sf", dbtCreated["target_service_name"])
	}

	// Delete Snowflake service blocked (409) while referenced as target.
	if rec := env.do(http.MethodDelete, "/api/v1/services/"+sfID, nil, admin, nil); rec.Code != http.StatusConflict {
		t.Fatalf("delete referenced service: %d, want 409", rec.Code)
	}
	// Delete dbt then snowflake -> 200.
	if rec := env.do(http.MethodDelete, "/api/v1/services/"+dbtID, nil, admin, nil); rec.Code != http.StatusOK {
		t.Fatalf("delete dbt service: %d %s", rec.Code, rec.Body.String())
	}
	if rec := env.do(http.MethodDelete, "/api/v1/services/"+sfID, nil, admin, nil); rec.Code != http.StatusOK {
		t.Fatalf("delete snowflake service: %d %s", rec.Code, rec.Body.String())
	}

	// Audit logs written.
	var audits int
	_ = env.pool.QueryRow(context.Background(), `SELECT count(*) FROM audit_logs WHERE action IN ('service.created','service.updated','service.deleted') AND resource_id IN ($1,$2)`, sfID, dbtID).Scan(&audits)
	if audits < 4 {
		t.Fatalf("expected >=4 service audit logs, got %d", audits)
	}
}

func TestFase4A_TestServiceConfigDoesNotPersist(t *testing.T) {
	env := setupEnv(t, "development")
	cleanupFase4A(t, env)
	t.Cleanup(func() { cleanupFase4A(t, env) })
	admin := env.login("admin@lensadata.local")
	viewer := env.login("viewer@lensadata.local")
	ctx := context.Background()

	cfg := map[string]any{
		"account": "acct.example", "username": "SVC_X", "auth_type": "password",
		"password": "pw", "role": "R", "warehouse": "W",
	}
	// viewer cannot test (needs ingestion:run/admin).
	if rec := env.do(http.MethodPost, "/api/v1/services/test", map[string]any{"platform": "snowflake", "connection_config": cfg}, viewer, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer test config: %d, want 403", rec.Code)
	}
	// invalid config -> 422.
	bad := map[string]any{"account": "a", "username": "u"}
	if rec := env.do(http.MethodPost, "/api/v1/services/test", map[string]any{"platform": "snowflake", "connection_config": bad}, admin, nil); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid config test: %d, want 422", rec.Code)
	}
	if rec := env.do(http.MethodPost, "/api/v1/services/test", map[string]any{"platform": "dbt", "connection_config": cfg}, admin, nil); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("dbt test config: %d, want 422", rec.Code)
	}

	var before int
	_ = env.pool.QueryRow(ctx, `SELECT count(*) FROM services WHERE name = 'testf4a-ephemeral'`).Scan(&before)
	rec := env.do(http.MethodPost, "/api/v1/services/test", map[string]any{
		"name": "testf4a-ephemeral", "platform": "snowflake", "connection_config": cfg,
	}, admin, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("test config: %d %s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out["ok"] != false {
		t.Fatalf("expected ok=false when worker unreachable, got %v", out)
	}

	// Nothing persisted: no service row, no service.tested audit.
	var after int
	_ = env.pool.QueryRow(ctx, `SELECT count(*) FROM services WHERE name = 'testf4a-ephemeral'`).Scan(&after)
	if after != before {
		t.Fatalf("services count changed after config test: before=%d after=%d", before, after)
	}
	var audits int
	_ = env.pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action = 'service.tested' AND metadata->>'name' = 'testf4a-ephemeral'`).Scan(&audits)
	if audits != 0 {
		t.Fatalf("unexpected service.tested audit for ephemeral config test: %d", audits)
	}
}

func TestFase4A_ZeroDataLossMergeContract(t *testing.T) {
	env := setupEnv(t, "development")
	cleanupFase4A(t, env)
	t.Cleanup(func() { cleanupFase4A(t, env) })
	admin := env.login("admin@lensadata.local")
	ctx := context.Background()

	// Snowflake service used as FQN prefix target.
	sfID, _ := createServiceHelper(t, env, admin, map[string]any{
		"name": "testf4a-sf", "display_name": "Test SF", "platform": "snowflake",
		"connection_config": map[string]any{"account": "a", "username": "u", "auth_type": "password", "password": "pw"},
	})

	assetKey := "testf4a-sf.testf4a_db.testf4a_sch.tbl_merge"
	dbtAsset := map[string]any{
		"asset_key":       assetKey,
		"platform":        "snowflake",
		"asset_type":      "model",
		"description":     "DBT owned description",
		"domain_slug":     "mining",
		"materialization": "table",
		"meta": map[string]any{
			"data_domain": "Mining Operations",
			"data_owner":  "data_engineer",
			"dbt": map[string]any{
				"raw_code":      "select id from x",
				"compiled_code": "select id from x",
			},
		},
		"columns": []map[string]any{
			{"name": "id", "ordinal_position": 1, "data_type": "NUMBER", "description": "DBT col desc"},
			{"name": "amount", "ordinal_position": 2, "data_type": "NUMBER", "description": "Amount from dbt"},
		},
		"run_status": map[string]any{"status": "success", "duration_ms": 100.0},
	}
	// 1) dbt ingest first.
	code, body := ingestDbt(env, dbtBatch("dbt-test-f4a-1", 0, 1, true, []map[string]any{dbtAsset}, nil))
	if code != http.StatusAccepted {
		t.Fatalf("dbt ingest: %d %v", code, body)
	}

	// Snowflake ingest: uppercase names must NOT duplicate columns; type/DDL/PK/FK/tags added.
	sfAsset := map[string]any{
		"asset_key": assetKey,
		"database":  "TESTF4A_DB", "schema": "TESTF4A_SCH", "name": "TBL_MERGE",
		"table_type": "BASE TABLE", "description": "Snowflake table comment",
		"row_count": 2500, "bytes": 4096, "last_altered_at": "2026-12-29T01:02:03Z",
		"ddl": "create table tbl_merge(id number primary key)",
		"columns": []map[string]any{
			{"name": "ID", "ordinal_position": 1, "data_type": "NUMBER(38,0)", "is_nullable": false, "comment": "Snowflake comment", "is_primary_key": true},
			{"name": "AMOUNT", "ordinal_position": 2, "data_type": "NUMBER(12,2)", "is_nullable": true, "comment": "Snowflake amount comment"},
			{"name": "extra_col", "ordinal_position": 3, "data_type": "VARCHAR", "is_nullable": true, "is_foreign_key": true, "foreign_key_ref": map[string]any{"database": "TESTF4A_DB", "schema": "TESTF4A_SCH", "table": "TBL_OTHER", "column": "ID"}},
		},
		"object_tags": []map[string]any{
			{"tag_name": "TAG_DATA_PRODUCT", "tag_value": "DP01-F01", "level": "TABLE"},
			{"tag_name": "TAG_PII_CLASSIFICATION", "tag_value": "CONFIDENTIAL", "level": "TABLE"},
		},
	}
	payload := sfBatch("sf-test-merge-1", sfID, "testf4a-sf", 0, 1, true, []map[string]any{sfAsset}, []string{"GET_DDL skipped for x"})
	code, body = ingestSF(env, payload)
	if code != http.StatusAccepted {
		t.Fatalf("snowflake ingest: %d %v", code, body)
	}
	if body["assets_upserted"].(float64) != 1 {
		t.Fatalf("assets_upserted = %v", body["assets_upserted"])
	}

	// Verify merge preserved dbt data and added Snowflake data.
	var origin []string
	var desc, ddl, tableType string
	var meta []byte
	var domainSource string
	var ownerValid bool
	err := env.pool.QueryRow(ctx, `SELECT source_origin, description, COALESCE(ddl,''), COALESCE(table_type,''), meta, domain_source, owner_user_id IS NOT NULL FROM catalog_assets WHERE asset_key=$1`, assetKey).Scan(&origin, &desc, &ddl, &tableType, &meta, &domainSource, &ownerValid)
	if err != nil {
		t.Fatalf("query merged asset: %v", err)
	}
	if desc != "DBT owned description" {
		t.Fatalf("description overwritten by snowflake: %q", desc)
	}
	if ddl == "" || tableType != "BASE TABLE" {
		t.Fatalf("snowflake ddl/table_type missing: ddl=%q type=%q", ddl, tableType)
	}
	if len(origin) != 2 {
		t.Fatalf("source_origin = %v, want [dbt snowflake]", origin)
	}
	var metaMap map[string]any
	_ = json.Unmarshal(meta, &metaMap)
	for _, k := range []string{"dbt", "snowflake"} {
		if _, ok := metaMap[k]; !ok {
			t.Fatalf("meta missing namespace %q: %v", k, metaMap)
		}
	}
	if domainSource != "dbt" || !ownerValid {
		t.Fatalf("domain_source=%q ownerValid=%v (snowflake must not touch governance)", domainSource, ownerValid)
	}
	// raw_code must still exist.
	dbtMeta, _ := metaMap["dbt"].(map[string]any)
	if dbtMeta["raw_code"] != "select id from x" {
		t.Fatalf("meta.dbt.raw_code lost: %v", dbtMeta["raw_code"])
	}

	// Columns: exactly 3 (id, amount, extra_col), no uppercase duplicates.
	rows, err := env.pool.Query(ctx, `SELECT lower(name), data_type, description, is_primary_key, is_foreign_key, foreign_key_ref IS NOT NULL, is_nullable FROM catalog_columns WHERE asset_id=(SELECT id FROM catalog_assets WHERE asset_key=$1) ORDER BY lower(name)`, assetKey)
	if err != nil {
		t.Fatalf("query columns: %v", err)
	}
	type colInfo struct {
		name, dtype, desc string
		pk, fk, fkRef     bool
		nullable          *bool
	}
	cols := map[string]colInfo{}
	for rows.Next() {
		var ci colInfo
		var nullable *bool
		if err := rows.Scan(&ci.name, &ci.dtype, &ci.desc, &ci.pk, &ci.fk, &ci.fkRef, &nullable); err != nil {
			t.Fatalf("scan col: %v", err)
		}
		cols[ci.name] = ci
	}
	if len(cols) != 3 {
		t.Fatalf("expected 3 columns, got %d: %v", len(cols), cols)
	}
	// dbt description wins over non-empty snowflake comment.
	if cols["id"].desc != "DBT col desc" || cols["amount"].desc != "Amount from dbt" {
		t.Fatalf("column description overwritten: %+v", cols)
	}
	if !cols["id"].pk || !cols["extra_col"].fk || !cols["extra_col"].fkRef {
		t.Fatalf("PK/FK flags missing: %+v", cols)
	}
	if cols["extra_col"].dtype != "VARCHAR" {
		t.Fatalf("extra_col data_type = %q", cols["extra_col"].dtype)
	}

	// Snowflake tag group assignments exist with values.
	var tagAssignments int
	_ = env.pool.QueryRow(ctx, `SELECT count(*) FROM tag_assignments ta JOIN tags t ON t.id=ta.tag_id JOIN tag_groups g ON g.id=t.group_id JOIN catalog_assets a ON a.id=ta.asset_id WHERE a.asset_key=$1 AND g.slug='snowflake' AND ta.source='snowflake'`, assetKey).Scan(&tagAssignments)
	if tagAssignments != 2 {
		t.Fatalf("snowflake tag assignments = %d, want 2", tagAssignments)
	}

	// Stats -> asset_profiles.
	var rowCount int64
	_ = env.pool.QueryRow(ctx, `SELECT COALESCE(row_count,0) FROM asset_profiles WHERE asset_id=(SELECT id FROM catalog_assets WHERE asset_key=$1)`, assetKey).Scan(&rowCount)
	if rowCount != 2500 {
		t.Fatalf("profile row_count = %d, want 2500", rowCount)
	}

	// Run recorded with warnings.
	var runStatus string
	var runAssets, runStale int
	var runWarnings []byte
	_ = env.pool.QueryRow(ctx, `SELECT status, assets_upserted, assets_stale, warnings FROM ingestion_runs WHERE run_id='sf-test-merge-1'`).Scan(&runStatus, &runAssets, &runStale, &runWarnings)
	if runStatus != "completed" || runAssets != 1 {
		t.Fatalf("run = %s assets=%d", runStatus, runAssets)
	}
	if len(runWarnings) == 0 || string(runWarnings) == "[]" {
		t.Fatalf("run warnings not persisted: %s", runWarnings)
	}

	// 2) Reverse order: Snowflake ingest first into a fresh key, then dbt ingest.
	key2 := "testf4a-sf.testf4a_db.testf4a_sch.tbl_merge2"
	sfAsset2 := map[string]any{
		"asset_key": key2, "database": "TESTF4A_DB", "schema": "TESTF4A_SCH", "name": "TBL_MERGE2",
		"table_type": "BASE TABLE", "description": "Snowflake only description",
		"row_count": 7, "bytes": 100, "ddl": "create table tbl_merge2(x int)",
		"columns": []map[string]any{
			{"name": "X", "ordinal_position": 1, "data_type": "NUMBER(38,0)", "is_nullable": true, "comment": ""},
		},
	}
	code, body = ingestSF(env, sfBatch("sf-test-merge-2", sfID, "testf4a-sf", 0, 1, true, []map[string]any{sfAsset2}, nil))
	if code != http.StatusAccepted {
		t.Fatalf("snowflake first ingest: %d %v", code, body)
	}
	dbtAsset2 := map[string]any{
		"asset_key": key2, "platform": "snowflake", "asset_type": "model",
		"description": "", "domain_slug": "mining",
		"meta": map[string]any{"dbt": map[string]any{"raw_code": "select x from y"}},
		"columns": []map[string]any{
			{"name": "x", "ordinal_position": 1, "data_type": "", "description": "dbt x description"},
		},
	}
	code, body = ingestDbt(env, dbtBatch("dbt-test-f4a-2", 0, 1, true, []map[string]any{dbtAsset2}, nil))
	if code != http.StatusAccepted {
		t.Fatalf("dbt second ingest: %d %v", code, body)
	}
	var desc2, ddl2 string
	var origin2 []string
	var colDesc2, colType2 string
	_ = env.pool.QueryRow(ctx, `SELECT description, COALESCE(ddl,''), source_origin FROM catalog_assets WHERE asset_key=$1`, key2).Scan(&desc2, &ddl2, &origin2)
	if ddl2 == "" || desc2 != "Snowflake only description" {
		t.Fatalf("dbt ingest clobbered snowflake fields: desc=%q ddl=%q", desc2, ddl2)
	}
	if len(origin2) != 2 {
		t.Fatalf("origin2 = %v", origin2)
	}
	_ = env.pool.QueryRow(ctx, `SELECT description, data_type FROM catalog_columns WHERE asset_id=(SELECT id FROM catalog_assets WHERE asset_key=$1) AND lower(name)='x'`, key2).Scan(&colDesc2, &colType2)
	if colDesc2 != "dbt x description" || colType2 != "NUMBER(38,0)" {
		t.Fatalf("column merge: desc=%q type=%q (dbt desc should enrich, snowflake physical type kept)", colDesc2, colType2)
	}
}

func TestFase4A_ManualOverrideAndStale(t *testing.T) {
	env := setupEnv(t, "development")
	cleanupFase4A(t, env)
	t.Cleanup(func() { cleanupFase4A(t, env) })
	admin := env.login("admin@lensadata.local")
	ctx := context.Background()

	sfID, _ := createServiceHelper(t, env, admin, map[string]any{
		"name": "testf4a-sf", "display_name": "Test SF", "platform": "snowflake",
		"connection_config": map[string]any{"account": "a", "username": "u", "auth_type": "password", "password": "pw"},
	})
	keyA := "testf4a-sf.testf4a_db.testf4a_sch.tbl_manual"
	keyB := "testf4a-sf.testf4a_db.testf4a_sch.tbl_stale"
	assets := []map[string]any{
		{
			"asset_key": keyA, "database": "TESTF4A_DB", "schema": "TESTF4A_SCH", "name": "TBL_MANUAL",
			"table_type": "BASE TABLE", "description": "Snowflake desc", "ddl": "create A",
			"columns": []map[string]any{{"name": "id", "ordinal_position": 1, "data_type": "NUMBER", "comment": "Snowflake col comment"}},
		},
		{
			"asset_key": keyB, "database": "TESTF4A_DB", "schema": "TESTF4A_SCH", "name": "TBL_STALE",
			"table_type": "BASE TABLE", "description": "Will go stale", "ddl": "create B",
			"columns": []map[string]any{{"name": "id", "ordinal_position": 1, "data_type": "NUMBER"}},
		},
	}
	code, body := ingestSF(env, sfBatch("sf-test-manual-1", sfID, "testf4a-sf", 0, 1, true, assets, nil))
	if code != http.StatusAccepted {
		t.Fatalf("initial snowflake ingest: %d %v", code, body)
	}

	// Fetch asset id + edit_version via admin API.
	rec := env.do(http.MethodGet, "/api/v1/catalog/assets/by-fqn/"+keyA, nil, admin, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("asset detail: %d %s", rec.Code, rec.Body.String())
	}
	var detail struct {
		Asset struct {
			ID          string `json:"id"`
			EditVersion int    `json:"edit_version"`
		} `json:"asset"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &detail)
	if rec := env.do(http.MethodPost, "/api/v1/catalog/assets/"+detail.Asset.ID+"/edits", map[string]any{
		"base_edit_version": detail.Asset.EditVersion,
		"description":       "Manual steward description",
		"columns":           []map[string]any{{"name": "id", "description": "Manual col desc"}},
	}, admin, nil); rec.Code != http.StatusOK {
		t.Fatalf("inline edit: %d %s", rec.Code, rec.Body.String())
	}

	// Re-ingest Snowflake with different description/comment: manual must win.
	assets[0]["description"] = "Snowflake changed desc"
	assets[0]["columns"] = []map[string]any{{"name": "id", "ordinal_position": 1, "data_type": "NUMBER(38,0)", "comment": "Snowflake changed comment"}}
	code, body = ingestSF(env, sfBatch("sf-test-manual-2", sfID, "testf4a-sf", 0, 1, true, assets[:1], nil))
	if code != http.StatusAccepted {
		t.Fatalf("second snowflake ingest: %d %v", code, body)
	}
	var desc, colDesc, dataType string
	var overrides []string
	_ = env.pool.QueryRow(ctx, `SELECT description, manual_overrides FROM catalog_assets WHERE asset_key=$1`, keyA).Scan(&desc, &overrides)
	_ = env.pool.QueryRow(ctx, `SELECT description, data_type FROM catalog_columns WHERE asset_id=(SELECT id FROM catalog_assets WHERE asset_key=$1) AND lower(name)='id'`, keyA).Scan(&colDesc, &dataType)
	if desc != "Manual steward description" {
		t.Fatalf("manual description overwritten: %q", desc)
	}
	if colDesc != "Manual col desc" {
		t.Fatalf("manual column description overwritten: %q", colDesc)
	}
	if dataType != "NUMBER(38,0)" {
		t.Fatalf("snowflake physical type not updated: %q", dataType)
	}
	if len(overrides) < 2 {
		t.Fatalf("manual_overrides not recorded: %v", overrides)
	}

	// Stale: asset B was not in the second run's scope finalize -> marked stale.
	var staleB bool
	_ = env.pool.QueryRow(ctx, `SELECT deleted_in_source_at IS NOT NULL FROM catalog_assets WHERE asset_key=$1`, keyB).Scan(&staleB)
	if !staleB {
		t.Fatalf("asset B should be marked stale (deleted_in_source_at set)")
	}
	var runStale int
	_ = env.pool.QueryRow(ctx, `SELECT assets_stale FROM ingestion_runs WHERE run_id='sf-test-manual-2'`).Scan(&runStale)
	if runStale != 1 {
		t.Fatalf("run assets_stale = %d, want 1", runStale)
	}
	// Asset A (seen in run) must not be stale; row still exists (no hard delete).
	var staleA bool
	var countB int
	_ = env.pool.QueryRow(ctx, `SELECT deleted_in_source_at IS NOT NULL FROM catalog_assets WHERE asset_key=$1`, keyA).Scan(&staleA)
	_ = env.pool.QueryRow(ctx, `SELECT count(*) FROM catalog_assets WHERE asset_key=$1`, keyB).Scan(&countB)
	if staleA || countB != 1 {
		t.Fatalf("staleA=%v countB=%d", staleA, countB)
	}

	// Seeing asset B again clears stale.
	code, _ = ingestSF(env, sfBatch("sf-test-manual-3", sfID, "testf4a-sf", 0, 1, true, assets, nil))
	if code != http.StatusAccepted {
		t.Fatalf("third snowflake ingest: %d", code)
	}
	_ = env.pool.QueryRow(ctx, `SELECT deleted_in_source_at IS NOT NULL FROM catalog_assets WHERE asset_key=$1`, keyB).Scan(&staleB)
	if staleB {
		t.Fatalf("asset B should no longer be stale after being seen again")
	}

	// Detail exposes manual_overrides and deleted_in_source_at field.
	rec = env.do(http.MethodGet, "/api/v1/catalog/assets/by-fqn/"+keyA, nil, admin, nil)
	var detail2 map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &detail2)
	asset2 := detail2["asset"].(map[string]any)
	if _, ok := asset2["manual_overrides"]; !ok {
		t.Fatalf("detail missing manual_overrides")
	}
	if _, ok := asset2["deleted_in_source_at"]; !ok {
		t.Fatalf("detail missing deleted_in_source_at")
	}

	_ = fmt.Sprintf("")
}

// Fase 4D: single-flight per service + stateful progress/resume endpoints.
func TestFase4D_RunProgressAndResume(t *testing.T) {
	env := setupEnv(t, "development")
	cleanupFase4A(t, env)
	t.Cleanup(func() { cleanupFase4A(t, env) })
	admin := env.login("admin@lensadata.local")
	engineer := env.login("engineer@lensadata.local")
	viewer := env.login("viewer@lensadata.local")

	svcID, _ := createServiceHelper(t, env, admin, map[string]any{
		"name": "testf4a-sf", "display_name": "Test SF", "platform": "snowflake",
		"connection_config": map[string]any{
			"account": "acct.example", "username": "SVC_X", "auth_type": "password",
			"password": "pw", "role": "R", "warehouse": "W",
			"databases_include": []string{"TESTF4A_DB"},
		},
	})

	// Seed a failed Snowflake run with a checkpoint path for the service.
	ctx := context.Background()
	runID := "sf-test-resume-1"
	if _, err := env.pool.Exec(ctx, `INSERT INTO ingestion_runs (source_type, run_id, producer, status, service_id, error_message, started_at, finished_at)
		VALUES ('snowflake', $1, 'lensadata-ui', 'failed', $2::uuid, 'context deadline exceeded', now(), now())`, runID, svcID); err != nil {
		t.Fatalf("seed failed run: %v", err)
	}

	// Progress POST requires the service token; GET requires ingestion:run.
	if rec := env.do(http.MethodPost, "/api/v1/ingestion/runs/"+runID+"/progress", map[string]any{
		"progress": map[string]any{"phase": "query_history", "query_history": map[string]any{"fetched": 250, "limit": 1000}},
	}, nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("progress without token: %d, want 401", rec.Code)
	}
	rec := env.do(http.MethodPost, "/api/v1/ingestion/runs/"+runID+"/progress", map[string]any{
		"progress":        map[string]any{"phase": "query_history", "query_history": map[string]any{"fetched": 250, "limit": 1000}},
		"checkpoint_path": "/data/uploads/checkpoints/" + runID + "/state.json",
	}, nil, map[string]string{"Authorization": "Bearer " + testServiceToken})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("progress post: %d %s", rec.Code, rec.Body.String())
	}
	if rec := env.do(http.MethodGet, "/api/v1/ingestion/runs/"+runID+"/progress", nil, viewer, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer progress get: %d, want 403", rec.Code)
	}
	rec = env.do(http.MethodGet, "/api/v1/ingestion/runs/"+runID+"/progress", nil, engineer, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("engineer progress get: %d %s", rec.Code, rec.Body.String())
	}
	var prog map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &prog)
	if prog["checkpoint_path"] == nil {
		t.Fatalf("checkpoint_path missing: %v", prog)
	}
	p, _ := prog["progress"].(map[string]any)
	if p["phase"] != "query_history" {
		t.Fatalf("progress phase = %v, want query_history", p["phase"])
	}

	// Resume via retry: re-queues the same run_id and resets status to running.
	rec = env.do(http.MethodPost, "/api/v1/ingestion/runs/"+runID+"/retry", nil, engineer, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("retry: %d %s", rec.Code, rec.Body.String())
	}
	var retried map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &retried)
	if retried["resumed"] != true || retried["run_id"] != runID {
		t.Fatalf("retry body = %v", retried)
	}
	var status string
	var progRaw []byte
	if err := env.pool.QueryRow(ctx, `SELECT status, progress FROM ingestion_runs WHERE run_id=$1`, runID).Scan(&status, &progRaw); err != nil {
		t.Fatalf("reload run: %v", err)
	}
	if status != "running" {
		t.Fatalf("status after retry = %q, want running", status)
	}
	var progAfter map[string]any
	_ = json.Unmarshal(progRaw, &progAfter)
	if len(progAfter) != 0 {
		t.Fatalf("progress should reset on retry, got %v", progAfter)
	}

	// Single-flight: a second retry while the run is queued/running -> 409.
	if rec := env.do(http.MethodPost, "/api/v1/ingestion/runs/"+runID+"/retry", nil, engineer, nil); rec.Code != http.StatusConflict {
		t.Fatalf("second retry: %d, want 409", rec.Code)
	}
	if rec := env.do(http.MethodPost, "/api/v1/services/"+svcID+"/run", map[string]any{}, engineer, nil); rec.Code != http.StatusConflict {
		t.Fatalf("run while active: %d, want 409", rec.Code)
	}

	// Partial status from the worker sets finished_at + error_message.
	rec = env.do(http.MethodPost, "/api/v1/ingestion/runs/"+runID+"/progress", map[string]any{
		"progress": map[string]any{"phase": "send_failed", "error": "one or more chunks failed"},
		"status":   "failed",
	}, nil, map[string]string{"Authorization": "Bearer " + testServiceToken})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("progress terminal: %d %s", rec.Code, rec.Body.String())
	}
	var em *string
	var fin *time.Time
	if err := env.pool.QueryRow(ctx, `SELECT error_message, finished_at FROM ingestion_runs WHERE run_id=$1`, runID).Scan(&em, &fin); err != nil {
		t.Fatalf("reload terminal run: %v", err)
	}
	if em == nil || *em != "one or more chunks failed" || fin == nil {
		t.Fatalf("terminal update: error=%v finished=%v", em, fin)
	}

	// The run list exposes progress for the UI.
	rec = env.do(http.MethodGet, "/api/v1/ingestion/runs?service_id="+svcID, nil, engineer, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list runs: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"progress"`) {
		t.Fatalf("run list missing progress: %s", rec.Body.String())
	}
}


// Fase 4F: query/access history watermarks persist on the service and are
// injected into the worker connection_config on the next run.
func TestFase4F_HistoryWatermarks(t *testing.T) {
	env := setupEnv(t, "development")
	cleanupFase4A(t, env)
	t.Cleanup(func() { cleanupFase4A(t, env) })
	admin := env.login("admin@lensadata.local")
	engineer := env.login("engineer@lensadata.local")

	svcID, _ := createServiceHelper(t, env, admin, map[string]any{
		"name": "testf4f-sf", "display_name": "Test SF 4F", "platform": "snowflake",
		"connection_config": map[string]any{
			"account": "acct.example", "username": "SVC_X", "auth_type": "password",
			"password": "pw", "role": "R", "warehouse": "W",
			"databases_include": []string{"TESTF4F_DB"},
			"include_query_history": true, "include_access_history": true,
		},
	})
	ctx := context.Background()
	runID := "sf-test-wm-1"
	if _, err := env.pool.Exec(ctx, `INSERT INTO ingestion_runs (source_type, run_id, producer, status, service_id, started_at)
		VALUES ('snowflake', $1, 'lensadata-ui', 'running', $2::uuid, now())`, runID, svcID); err != nil {
		t.Fatalf("seed run: %v", err)
	}
	rec := env.do(http.MethodPost, "/api/v1/ingestion/runs/"+runID+"/progress", map[string]any{
		"progress":                map[string]any{"phase": "query_history"},
		"query_history_watermark": "2026-12-30T10:00:00Z",
		"access_history_watermark": "2026-12-30T09:00:00Z",
	}, nil, map[string]string{"Authorization": "Bearer " + testServiceToken})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("progress post: %d %s", rec.Code, rec.Body.String())
	}
	var qwm, awm *time.Time
	if err := env.pool.QueryRow(ctx,
		`SELECT query_history_watermark, access_history_watermark FROM services WHERE id=$1::uuid`, svcID,
	).Scan(&qwm, &awm); err != nil {
		t.Fatalf("load watermarks: %v", err)
	}
	if qwm == nil || awm == nil || qwm.UTC().Format(time.RFC3339) != "2026-12-30T10:00:00Z" || awm.UTC().Format(time.RFC3339) != "2026-12-30T09:00:00Z" {
		t.Fatalf("watermarks not persisted: q=%v a=%v", qwm, awm)
	}
	// Clear the active run so Run Now can enqueue, then verify the queued job
	// carries the watermarks in its connection_config.
	if _, err := env.pool.Exec(ctx, `UPDATE ingestion_runs SET status='failed' WHERE run_id=$1`, runID); err != nil {
		t.Fatalf("reset run: %v", err)
	}
	rec = env.do(http.MethodPost, "/api/v1/services/"+svcID+"/run", map[string]any{}, engineer, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("run: %d %s", rec.Code, rec.Body.String())
	}
	var argsRaw []byte
	if err := env.pool.QueryRow(ctx,
		`SELECT args FROM river_job WHERE kind='snowflake_ingest' ORDER BY id DESC LIMIT 1`,
	).Scan(&argsRaw); err != nil {
		t.Fatalf("load river args: %v", err)
	}
	var args struct {
		Config map[string]any `json:"connection_config"`
	}
	if err := json.Unmarshal(argsRaw, &args); err != nil {
		t.Fatalf("decode args: %v", err)
	}
	if args.Config["query_history_watermark"] != "2026-12-30T10:00:00Z" || args.Config["access_history_watermark"] != "2026-12-30T09:00:00Z" {
		t.Fatalf("job config missing watermarks: %v", args.Config)
	}
}
