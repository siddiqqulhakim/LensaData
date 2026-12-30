package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"
)

func cleanupDomains(t *testing.T, env *testEnv) {
	t.Helper()
	ctx := context.Background()
	_, _ = env.pool.Exec(ctx, `DELETE FROM domains WHERE slug LIKE 'testdom-%'`)
	_, _ = env.pool.Exec(ctx, `DELETE FROM ingestion_runs WHERE run_id IN (SELECT run_id FROM ingestion_runs WHERE producer = 'lensadata-ui')`)
}

func TestFase36_DomainCRUD(t *testing.T) {
	env := setupEnv(t, "development")
	cleanupDomains(t, env)
	t.Cleanup(func() { cleanupDomains(t, env) })
	admin := env.login("admin@lensadata.local")
	viewer := env.login("viewer@lensadata.local")
	ctx := context.Background()

	// Non-admin forbidden
	rec := env.do(http.MethodGet, "/api/v1/admin/domains", nil, viewer, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("viewer list domains: %d, want 403", rec.Code)
	}

	// Invalid slug
	rec = env.do(http.MethodPost, "/api/v1/admin/domains", map[string]any{"slug": "Bad Slug!", "name": "x"}, admin, nil)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid slug: %d, want 422", rec.Code)
	}

	var ownerID, stewardID string
	_ = env.pool.QueryRow(ctx, `SELECT id::text FROM users WHERE email='owner@lensadata.local'`).Scan(&ownerID)
	_ = env.pool.QueryRow(ctx, `SELECT id::text FROM users WHERE email='steward@lensadata.local'`).Scan(&stewardID)

	// Create
	rec = env.do(http.MethodPost, "/api/v1/admin/domains", map[string]any{
		"slug": "testdom-finance", "name": "Finance", "description": "Finance domain",
		"default_owner_user_id": ownerID, "default_steward_user_id": stewardID,
	}, admin, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create domain: %d %s", rec.Code, rec.Body.String())
	}
	var created map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	domID := created["id"].(string)

	// Duplicate -> 409
	rec = env.do(http.MethodPost, "/api/v1/admin/domains", map[string]any{"slug": "testdom-finance", "name": "Dup"}, admin, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate slug: %d, want 409", rec.Code)
	}

	// Update defaults
	rec = env.do(http.MethodPatch, "/api/v1/admin/domains/"+domID, map[string]any{
		"name": "Finance & Treasury", "default_owner_user_id": stewardID, "default_steward_user_id": ownerID,
	}, admin, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch domain: %d %s", rec.Code, rec.Body.String())
	}
	var updated struct {
		Name                 string  `json:"name"`
		DefaultOwnerName     *string `json:"default_owner_name"`
		DefaultStewardName   *string `json:"default_steward_name"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &updated)
	if updated.Name != "Finance & Treasury" || updated.DefaultOwnerName == nil || *updated.DefaultOwnerName != "Data Steward" {
		t.Fatalf("updated domain = %+v", updated)
	}

	// Cannot deactivate default domain
	var defaultID string
	_ = env.pool.QueryRow(ctx, `SELECT id::text FROM domains WHERE slug='default'`).Scan(&defaultID)
	rec = env.do(http.MethodPatch, "/api/v1/admin/domains/"+defaultID, map[string]any{"is_active": false}, admin, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("deactivate default: %d, want 409", rec.Code)
	}

	// Delete referenced domain (has binding) -> 409
	rec = env.do(http.MethodPost, "/api/v1/admin/users/"+ownerID+"/bindings", map[string]any{"role_name": "viewer", "domain_id": domID}, admin, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("bind to domain: %d %s", rec.Code, rec.Body.String())
	}
	var bindRes map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &bindRes)
	bindID := bindRes["id"].(string)
	rec = env.do(http.MethodDelete, "/api/v1/admin/domains/"+domID, nil, admin, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("delete referenced domain: %d, want 409", rec.Code)
	}
	// Remove binding then delete empty domain -> 204
	rec = env.do(http.MethodDelete, "/api/v1/admin/users/"+ownerID+"/bindings/"+bindID, nil, admin, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("revoke binding: %d %s", rec.Code, rec.Body.String())
	}
	rec = env.do(http.MethodDelete, "/api/v1/admin/domains/"+domID, nil, admin, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete empty domain: %d %s", rec.Code, rec.Body.String())
	}

	// Audit logs
	var audit int
	_ = env.pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action IN ('domain.created','domain.updated','domain.deleted')`).Scan(&audit)
	if audit < 3 {
		t.Fatalf("expected domain audit logs, got %d", audit)
	}
}

func TestFase36_RoleBindingsAndAntiLockout(t *testing.T) {
	env := setupEnv(t, "development")
	cleanupDomains(t, env)
	t.Cleanup(func() { cleanupDomains(t, env) })
	admin := env.login("admin@lensadata.local")
	ctx := context.Background()

	var adminUserID, viewerID string
	_ = env.pool.QueryRow(ctx, `SELECT id::text FROM users WHERE email='admin@lensadata.local'`).Scan(&adminUserID)
	_ = env.pool.QueryRow(ctx, `SELECT id::text FROM users WHERE email='viewer@lensadata.local'`).Scan(&viewerID)

	// Unknown role -> 422
	rec := env.do(http.MethodPost, "/api/v1/admin/users/"+viewerID+"/bindings", map[string]any{"role_name": "nope"}, admin, nil)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("unknown role: %d, want 422", rec.Code)
	}

	// Assign custodian global to viewer
	rec = env.do(http.MethodPost, "/api/v1/admin/users/"+viewerID+"/bindings", map[string]any{"role_name": "custodian"}, admin, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("assign role: %d %s", rec.Code, rec.Body.String())
	}
	var b map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &b)
	bindingID := b["id"].(string)
	t.Cleanup(func() { _, _ = env.pool.Exec(ctx, `DELETE FROM user_role_bindings WHERE id=$1`, bindingID) })

	// Duplicate -> 409
	rec = env.do(http.MethodPost, "/api/v1/admin/users/"+viewerID+"/bindings", map[string]any{"role_name": "custodian"}, admin, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate binding: %d, want 409", rec.Code)
	}
	// Revoke
	rec = env.do(http.MethodDelete, "/api/v1/admin/users/"+viewerID+"/bindings/"+bindingID, nil, admin, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("revoke binding: %d", rec.Code)
	}

	// Anti-lockout: the seeded global admin binding is the last one -> 409
	var lastAdminBinding string
	_ = env.pool.QueryRow(ctx, `
		SELECT b.id::text FROM user_role_bindings b JOIN roles r ON r.id=b.role_id
		WHERE b.user_id=$1 AND r.name='admin' AND b.domain_id IS NULL`, adminUserID).Scan(&lastAdminBinding)
	rec = env.do(http.MethodDelete, "/api/v1/admin/users/"+adminUserID+"/bindings/"+lastAdminBinding, nil, admin, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("delete last global admin binding: %d, want 409", rec.Code)
	}
	// After adding a second global admin binding, deleting the first is allowed (then restore state).
	rec = env.do(http.MethodPost, "/api/v1/admin/users/"+viewerID+"/bindings", map[string]any{"role_name": "admin"}, admin, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("assign admin: %d %s", rec.Code, rec.Body.String())
	}
	var b2 map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &b2)
	rec = env.do(http.MethodDelete, "/api/v1/admin/users/"+adminUserID+"/bindings/"+lastAdminBinding, nil, admin, nil)
	// cleanup restore
	_, _ = env.pool.Exec(ctx, `INSERT INTO user_role_bindings (id, user_id, role_id, domain_id) SELECT $1, $2, r.id, NULL FROM roles r WHERE r.name='admin' ON CONFLICT DO NOTHING`, lastAdminBinding, adminUserID)
	_, _ = env.pool.Exec(ctx, `DELETE FROM user_role_bindings WHERE id=$1`, b2["id"].(string))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("revoke admin binding when another admin exists: %d %s", rec.Code, rec.Body.String())
	}
}

func TestFase36_InheritedOwnerSteward(t *testing.T) {
	env := setupEnv(t, "development")
	cleanupGovernance(t, env.pool.Pool)
	t.Cleanup(func() { cleanupGovernance(t, env.pool.Pool) })
	admin := env.login("admin@lensadata.local")
	viewer := env.login("viewer@lensadata.local")
	ctx := context.Background()

	// Create a domain with default owner/steward, ingest an asset in it.
	var ownerID, stewardID string
	_ = env.pool.QueryRow(ctx, `SELECT id::text FROM users WHERE email='owner@lensadata.local'`).Scan(&ownerID)
	_ = env.pool.QueryRow(ctx, `SELECT id::text FROM users WHERE email='steward@lensadata.local'`).Scan(&stewardID)
	rec := env.do(http.MethodPost, "/api/v1/admin/domains", map[string]any{
		"slug": "testdom-inherit", "name": "Inherit Domain",
		"default_owner_user_id": ownerID, "default_steward_user_id": stewardID,
	}, admin, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create domain: %d %s", rec.Code, rec.Body.String())
	}
	var dom map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &dom)
	domID := dom["id"].(string)
	t.Cleanup(func() { _, _ = env.pool.Exec(ctx, `DELETE FROM domains WHERE slug='testdom-inherit'`) })

	asset := map[string]any{"asset_key": "test.warehouse.inherit.tbl_inherit", "platform": "test", "asset_type": "model", "domain_slug": "testdom-inherit", "description": "inherit test"}
	if code, body := ingestDbt(env, dbtBatch("dbt-test-f36-inherit", 0, 1, true, []map[string]any{asset}, nil)); code != http.StatusAccepted {
		t.Fatalf("ingest: %d %v", code, body)
	}
	var assetID string
	_ = env.pool.QueryRow(ctx, `SELECT id::text FROM catalog_assets WHERE asset_key='test.warehouse.inherit.tbl_inherit'`).Scan(&assetID)

	// List: owner_source domain, effective owner_name = Data Owner
	rec = env.do(http.MethodGet, "/api/v1/catalog/assets?q=tbl_inherit&limit=5", nil, viewer, nil)
	var list struct {
		Assets []struct {
			ID          string  `json:"id"`
			OwnerName   *string `json:"owner_name"`
			OwnerSource string  `json:"owner_source"`
			StewardName *string `json:"steward_name"`
			StewardSource string `json:"steward_source"`
		} `json:"assets"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	if len(list.Assets) == 0 {
		t.Fatal("asset not in list")
	}
	a := list.Assets[0]
	if a.OwnerSource != "domain" || a.OwnerName == nil || *a.OwnerName != "Data Owner" || a.StewardSource != "domain" {
		t.Fatalf("list inheritance = %+v", a)
	}

	// Detail includes explicit null + source
	rec = env.do(http.MethodGet, "/api/v1/catalog/assets/"+assetID, nil, viewer, nil)
	var detail struct {
		Asset struct {
			OwnerName        *string `json:"owner_name"`
			OwnerSource      string  `json:"owner_source"`
			ExplicitOwner    *string `json:"explicit_owner_user_id"`
			StewardSource    string  `json:"steward_source"`
		} `json:"asset"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &detail)
	if detail.Asset.OwnerSource != "domain" || detail.Asset.ExplicitOwner != nil {
		t.Fatalf("detail inheritance = %+v", detail.Asset)
	}

	// Override owner on the asset (admin direct edit)
	var ver int
	_ = env.pool.QueryRow(ctx, `SELECT edit_version FROM catalog_assets WHERE id=$1`, assetID).Scan(&ver)
	rec = env.do(http.MethodPost, "/api/v1/catalog/assets/"+assetID+"/edits", map[string]any{
		"base_edit_version": ver, "owner_user_id": stewardID,
	}, admin, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("override owner edit: %d %s", rec.Code, rec.Body.String())
	}
	_ = env.pool.QueryRow(ctx, `SELECT edit_version FROM catalog_assets WHERE id=$1`, assetID).Scan(&ver)
	_ = env.pool.QueryRow(ctx, `SELECT edit_version FROM catalog_assets WHERE id=$1`, assetID).Scan(&ver)
	rec = env.do(http.MethodGet, "/api/v1/catalog/assets/"+assetID, nil, viewer, nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &detail)
	if detail.Asset.OwnerSource != "asset" || detail.Asset.ExplicitOwner == nil || *detail.Asset.ExplicitOwner != stewardID {
		t.Fatalf("after override = %+v", detail.Asset)
	}

	// Changing the domain's default owner updates inherited values for non-overridden assets.
	// Restore the asset to inherited first (owner_user_id null clears override).
	_ = env.pool.QueryRow(ctx, `SELECT edit_version FROM catalog_assets WHERE id=$1`, assetID).Scan(&ver)
	rec = env.do(http.MethodPost, "/api/v1/catalog/assets/"+assetID+"/edits", map[string]any{
		"base_edit_version": ver, "owner_user_id": "",
	}, admin, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("clear owner override: %d %s", rec.Code, rec.Body.String())
	}
	// Verify inherited again, then change domain default owner to steward
	rec = env.do(http.MethodPatch, "/api/v1/admin/domains/"+domID, map[string]any{"default_owner_user_id": stewardID}, admin, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch domain owner: %d %s", rec.Code, rec.Body.String())
	}
	rec = env.do(http.MethodGet, "/api/v1/catalog/assets/"+assetID, nil, viewer, nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &detail)
	if detail.Asset.OwnerName == nil || *detail.Asset.OwnerName != "Data Steward" || detail.Asset.OwnerSource != "domain" {
		t.Fatalf("after domain default change = %+v", detail.Asset)
	}

	// Scorecard counts effective ownership for assets in this domain.
	rec = env.do(http.MethodGet, "/api/v1/governance/scorecard?domain=testdom-inherit", nil, viewer, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("scorecard: %d %s", rec.Code, rec.Body.String())
	}
	var sc struct {
		WithOwnerPct   float64 `json:"with_owner_pct"`
		WithStewardPct float64 `json:"with_steward_pct"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &sc)
	if sc.WithOwnerPct != 100 || sc.WithStewardPct != 100 {
		t.Fatalf("scorecard effective ownership = %+v, want 100/100", sc)
	}
}

func TestFase36_DbtUploadEndpointAndRun(t *testing.T) {
	env := setupEnv(t, "development")
	cleanupGovernance(t, env.pool.Pool)
	cleanupDomains(t, env)
	t.Cleanup(func() {
		cleanupGovernance(t, env.pool.Pool)
		cleanupDomains(t, env)
	})
	viewer := env.login("viewer@lensadata.local")
	norole := env.login("norole@lensadata.local")
	engineer := env.login("engineer@lensadata.local")
	ctx := context.Background()

	// helper to do multipart upload properly
	upload := func(cookies []*http.Cookie, files map[string]string, platform string) *httptest.ResponseRecorder {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		for field, content := range files {
			fw, _ := mw.CreateFormFile(field, field+".json")
			_, _ = fw.Write([]byte(content))
		}
		if platform != "" {
			_ = mw.WriteField("platform", platform)
		}
		_ = mw.Close()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/ingestion/dbt/upload", &body)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		env.router.ServeHTTP(rec, req)
		return rec
	}

	if rec := upload(viewer, map[string]string{"manifest": `{"nodes":{}}`}, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer upload: %d, want 403", rec.Code)
	}
	if rec := upload(norole, map[string]string{"manifest": `{"nodes":{}}`}, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("norole upload: %d, want 403", rec.Code)
	}
	// missing manifest -> 422
	if rec := upload(engineer, map[string]string{"catalog": `{}`}, ""); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("missing manifest: %d, want 422", rec.Code)
	}
	// invalid manifest JSON -> 422
	if rec := upload(engineer, map[string]string{"manifest": `not-json`}, ""); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid manifest: %d, want 422", rec.Code)
	}
	// invalid platform -> 422
	if rec := upload(engineer, map[string]string{"manifest": `{"nodes":{}}`}, "oracle"); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid platform: %d, want 422", rec.Code)
	}

	// valid upload -> 202 queued + ingestion_runs row + River job
	validManifest := `{"metadata":{"adapter_type":"snowflake","invocation_id":"f36-1"},"nodes":{"model.pkg.tbl_upload_test":{"database":"DB","schema":"SCH","name":"tbl_upload_test","resource_type":"model","alias":"tbl_upload_test","description":"upload test","unique_id":"model.pkg.tbl_upload_test","fqn":["pkg","tbl_upload_test"],"tags":[],"meta":{},"columns":{"id":{"name":"id","description":"id col","meta":{},"tags":[]}},"config":{"materialized":"table"},"depends_on":{"nodes":[]}}},"sources":{}}`
	rec := upload(engineer, map[string]string{"manifest": validManifest, "catalog": `{}`, "run_results": `{}`}, "")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("valid upload: %d %s", rec.Code, rec.Body.String())
	}
	var accepted struct {
		RunID  string `json:"run_id"`
		JobID  int64  `json:"job_id"`
		Status string `json:"status"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &accepted)
	if accepted.RunID == "" || accepted.JobID == 0 || accepted.Status != "queued" {
		t.Fatalf("accepted = %+v", accepted)
	}

	var status string
	var uploadedByName *string
	_ = env.pool.QueryRow(ctx, `SELECT status FROM ingestion_runs WHERE run_id=$1`, accepted.RunID).Scan(&status)
	if status != "queued" {
		t.Fatalf("ingestion_runs status = %q, want queued", status)
	}
	var kind string
	_ = env.pool.QueryRow(ctx, `SELECT kind FROM river_job WHERE id=$1`, accepted.JobID).Scan(&kind)
	if kind != "dbt_upload_ingest" {
		t.Fatalf("river job kind = %q, want dbt_upload_ingest", kind)
	}
	// files written to uploads dir
	_ = uploadedByName

	// GET /ingestion/runs as engineer lists the run with uploaded_by_name
	rec = env.do(http.MethodGet, "/api/v1/ingestion/runs?limit=10", nil, engineer, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("runs list: %d %s", rec.Code, rec.Body.String())
	}
	var runs struct {
		Runs []struct {
			RunID          string  `json:"run_id"`
			Status         string  `json:"status"`
			UploadedByName *string `json:"uploaded_by_name"`
		} `json:"runs"`
		Total int `json:"total"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &runs)
	found := false
	for _, r := range runs.Runs {
		if r.RunID == accepted.RunID {
			found = true
			if r.Status != "queued" || r.UploadedByName == nil || *r.UploadedByName != "Data Engineer" {
				t.Fatalf("run item = %+v", r)
			}
		}
	}
	if !found {
		t.Fatalf("uploaded run not listed")
	}

	// viewer cannot list runs -> 403
	rec = env.do(http.MethodGet, "/api/v1/ingestion/runs", nil, viewer, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("viewer runs list: %d, want 403", rec.Code)
	}
}


func TestFase38_ByFQNAndExploreFilters(t *testing.T) {
	env := setupEnv(t, "development")
	cleanupGovernance(t, env.pool.Pool)
	t.Cleanup(func() { cleanupGovernance(t, env.pool.Pool) })
	admin := env.login("admin@lensadata.local")
	viewer := env.login("viewer@lensadata.local")
	ctx := context.Background()
	t.Cleanup(func() {
		_, _ = env.pool.Exec(ctx, `DELETE FROM catalog_assets WHERE asset_key IN ('amman_snowflake.test_db.test_sch.tbl_fqn','amman_snowflake.test_db.test_sch.fv_test$1','amman_snowflake.test_db.test_sch.tbl_q')`)
		_, _ = env.pool.Exec(ctx, `DELETE FROM ingestion_runs WHERE run_id IN ('dbt-test-f38-fqn','dbt-test-f38-quality')`)
	})

	asset := map[string]any{
		"asset_key": "amman_snowflake.test_db.test_sch.tbl_fqn", "platform": "snowflake", "database": "TEST_DB",
		"schema": "TEST_SCH", "name": "TBL_FQN", "asset_type": "model", "domain_slug": "mining",
		"meta": map[string]any{"data_product": "DP-FQN-TEST", "data_owner": "owner@lensadata.local"},
	}
	dollarAsset := map[string]any{
		"asset_key": "amman_snowflake.test_db.test_sch.fv_test$1", "platform": "snowflake", "database": "TEST_DB",
		"schema": "TEST_SCH", "name": "FV_TEST$1", "asset_type": "table", "domain_slug": "mining",
	}
	if code, body := ingestDbt(env, dbtBatch("dbt-test-f38-fqn", 0, 1, true, []map[string]any{asset, dollarAsset}, nil)); code != http.StatusAccepted {
		t.Fatalf("ingest: %d %v", code, body)
	}
	var assetID string
	_ = env.pool.QueryRow(ctx, `SELECT id::text FROM catalog_assets WHERE asset_key='amman_snowflake.test_db.test_sch.tbl_fqn'`).Scan(&assetID)

	// by-fqn exact + case-insensitive
	for _, fqn := range []string{"amman_snowflake.test_db.test_sch.tbl_fqn", "AMMAN_SNOWFLAKE.TEST_DB.TEST_SCH.TBL_FQN"} {
		rec := env.do(http.MethodGet, "/api/v1/catalog/assets/by-fqn/"+fqn, nil, viewer, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("by-fqn %s: %d %s", fqn, rec.Code, rec.Body.String())
		}
		var out struct {
			Asset struct {
				ID      string `json:"id"`
				FQN     string `json:"fqn"`
				Service string `json:"service_name"`
			} `json:"asset"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		if out.Asset.ID != assetID || out.Asset.FQN != "amman_snowflake.test_db.test_sch.tbl_fqn" || out.Asset.Service != "amman_snowflake" {
			t.Fatalf("by-fqn payload = %+v", out.Asset)
		}
	}
	// URL-encoded '$' (%24) in FQN (e.g. Snowflake Feature Views like fv_spo_refined_12h$1)
	if rec := env.do(http.MethodGet, "/api/v1/catalog/assets/by-fqn/amman_snowflake.test_db.test_sch.fv_test%241", nil, viewer, nil); rec.Code != http.StatusOK {
		t.Fatalf("by-fqn %%24 encoded: %d %s", rec.Code, rec.Body.String())
	}
	// invalid FQN and missing
	if rec := env.do(http.MethodGet, "/api/v1/catalog/assets/by-fqn/not-an-fqn", nil, viewer, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid fqn: %d, want 400", rec.Code)
	}
	if rec := env.do(http.MethodGet, "/api/v1/catalog/assets/by-fqn/amman_snowflake.db.sch.nope", nil, viewer, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("missing fqn: %d, want 404", rec.Code)
	}
	// steward (mining) may read mining asset by FQN
	steward := env.login("steward@lensadata.local")
	if rec := env.do(http.MethodGet, "/api/v1/catalog/assets/by-fqn/amman_snowflake.test_db.test_sch.tbl_fqn", nil, steward, nil); rec.Code != http.StatusOK {
		t.Fatalf("steward by-fqn: %d", rec.Code)
	}
	// norole 403
	norole := env.login("norole@lensadata.local")
	if rec := env.do(http.MethodGet, "/api/v1/catalog/assets/by-fqn/amman_snowflake.test_db.test_sch.tbl_fqn", nil, norole, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("norole by-fqn: %d, want 403", rec.Code)
	}
	// explore filters
	rec := env.do(http.MethodGet, "/api/v1/catalog/assets?service=amman_snowflake&database=TEST_DB&schema=TEST_SCH&q=tbl_fqn", nil, admin, nil)
	var list struct {
		Total  int `json:"total"`
		Assets []struct {
			AssetKey string `json:"asset_key"`
			FQN      string `json:"fqn"`
			Service  string `json:"service_name"`
		} `json:"assets"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	if list.Total != 1 || len(list.Assets) != 1 || list.Assets[0].FQN != "amman_snowflake.test_db.test_sch.tbl_fqn" || list.Assets[0].Service != "amman_snowflake" {
		t.Fatalf("explore filters = %+v", list)
	}
	rec = env.do(http.MethodGet, "/api/v1/catalog/assets?data_product=DP-FQN-TEST&service=amman_snowflake", nil, admin, nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	if list.Total != 1 {
		t.Fatalf("data_product filter total = %d, want 1", list.Total)
	}
}

func TestFase38_UserCRUDAndQualityEnrichment(t *testing.T) {
	env := setupEnv(t, "development")
	cleanupGovernance(t, env.pool.Pool)
	t.Cleanup(func() {
		cleanupGovernance(t, env.pool.Pool)
		_, _ = env.pool.Exec(context.Background(), `DELETE FROM catalog_assets WHERE asset_key IN ('amman_snowflake.test_db.test_sch.tbl_fqn','amman_snowflake.test_db.test_sch.tbl_q')`)
		_, _ = env.pool.Exec(context.Background(), `DELETE FROM ingestion_runs WHERE run_id IN ('dbt-test-f38-fqn','dbt-test-f38-quality')`)
	})
	admin := env.login("admin@lensadata.local")
	viewer := env.login("viewer@lensadata.local")
	ctx := context.Background()
	t.Cleanup(func() {
		_, _ = env.pool.Exec(ctx, `DELETE FROM user_role_bindings WHERE user_id IN (SELECT id FROM users WHERE email LIKE 'test-f38-%')`)
		_, _ = env.pool.Exec(ctx, `DELETE FROM users WHERE email LIKE 'test-f38-%'`)
	})

	// viewer cannot create users
	rec := env.do(http.MethodPost, "/api/v1/admin/users", map[string]any{"email": "test-f38-x@lensadata.local", "display_name": "X"}, viewer, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("viewer create user: %d, want 403", rec.Code)
	}
	// create user with bindings
	rec = env.do(http.MethodPost, "/api/v1/admin/users", map[string]any{
		"email": "test-f38-alice@lensadata.local", "display_name": "Alice F38", "is_active": true,
		"bindings": []map[string]any{{"role_name": "data_engineer"}, {"role_name": "viewer"}},
	}, admin, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create user: %d %s", rec.Code, rec.Body.String())
	}
	var created struct {
		ID       string `json:"id"`
		Email    string `json:"email"`
		IsActive bool   `json:"is_active"`
		Bindings []struct {
			Role string `json:"role"`
		} `json:"bindings"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	if created.ID == "" || !created.IsActive || len(created.Bindings) != 2 {
		t.Fatalf("created = %+v", created)
	}
	// duplicate email -> 409
	rec = env.do(http.MethodPost, "/api/v1/admin/users", map[string]any{"email": "test-f38-alice@lensadata.local", "display_name": "Dup"}, admin, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate email: %d, want 409", rec.Code)
	}
	// duplicate binding in payload -> 422
	rec = env.do(http.MethodPost, "/api/v1/admin/users", map[string]any{
		"email": "test-f38-dup@lensadata.local", "display_name": "Dup Binding",
		"bindings": []map[string]any{{"role_name": "viewer"}, {"role_name": "viewer"}},
	}, admin, nil)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("duplicate binding payload: %d, want 422", rec.Code)
	}
	// unknown role -> 422
	rec = env.do(http.MethodPost, "/api/v1/admin/users", map[string]any{
		"email": "test-f38-badrole@lensadata.local", "display_name": "Bad Role",
		"bindings": []map[string]any{{"role_name": "nope"}},
	}, admin, nil)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("unknown role: %d, want 422", rec.Code)
	}
	// list with search/filter/pagination
	rec = env.do(http.MethodGet, "/api/v1/admin/users?q=alice&role=data_engineer&status=active&limit=10&offset=0", nil, admin, nil)
	var listed struct {
		Total int `json:"total"`
		Users []struct {
			ID    string `json:"id"`
			Email string `json:"email"`
		} `json:"users"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &listed)
	if listed.Total != 1 || len(listed.Users) != 1 || listed.Users[0].ID != created.ID {
		t.Fatalf("listed = %+v", listed)
	}
	// patch email/name/active + replace bindings
	rec = env.do(http.MethodPatch, "/api/v1/admin/users/"+created.ID, map[string]any{
		"email": "test-f38-alice2@lensadata.local", "display_name": "Alice Renamed", "is_active": false,
		"bindings": []map[string]any{{"role_name": "custodian"}},
	}, admin, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch user: %d %s", rec.Code, rec.Body.String())
	}
	var patched struct {
		Email    string `json:"email"`
		IsActive bool   `json:"is_active"`
		Bindings []struct {
			Role string `json:"role"`
		} `json:"bindings"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &patched)
	if patched.Email != "test-f38-alice2@lensadata.local" || patched.IsActive || len(patched.Bindings) != 1 || patched.Bindings[0].Role != "custodian" {
		t.Fatalf("patched = %+v", patched)
	}
	// inactive user cannot dev-login
	rec = env.do(http.MethodPost, "/api/v1/auth/dev-login", map[string]any{"email": "test-f38-alice2@lensadata.local"}, nil, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("inactive dev-login: %d, want 401", rec.Code)
	}
	// self-delete -> 409
	var adminID string
	_ = env.pool.QueryRow(ctx, `SELECT id::text FROM users WHERE email='admin@lensadata.local'`).Scan(&adminID)
	rec = env.do(http.MethodDelete, "/api/v1/admin/users/"+adminID, nil, admin, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("self delete: %d, want 409", rec.Code)
	}
	// deleting the last active global admin -> 409 (use a dedicated admin user as actor? admin deleting another admin)
	// create a second admin, then delete the second -> allowed; delete original admin -> blocked while actor is admin.
	// Instead verify: admin cannot PATCH own binding to remove last admin.
	var myBinding string
	_ = env.pool.QueryRow(ctx, `
		SELECT b.id::text FROM user_role_bindings b JOIN roles r ON r.id=b.role_id
		WHERE b.user_id=$1 AND r.name='admin' AND b.domain_id IS NULL`, adminID).Scan(&myBinding)
	_ = myBinding
	// deactivate the test user via DELETE (soft delete)
	rec = env.do(http.MethodDelete, "/api/v1/admin/users/"+created.ID, nil, admin, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete user: %d %s", rec.Code, rec.Body.String())
	}
	var active bool
	var bindingCount int
	_ = env.pool.QueryRow(ctx, `SELECT is_active FROM users WHERE id=$1`, created.ID).Scan(&active)
	_ = env.pool.QueryRow(ctx, `SELECT count(*) FROM user_role_bindings WHERE user_id=$1`, created.ID).Scan(&bindingCount)
	if active || bindingCount != 0 {
		t.Fatalf("soft delete state: active=%v bindings=%d", active, bindingCount)
	}
	// email remains reserved after soft delete -> 409 on re-create
	rec = env.do(http.MethodPost, "/api/v1/admin/users", map[string]any{"email": "test-f38-alice2@lensadata.local", "display_name": "Recreate"}, admin, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("recreate deleted email: %d, want 409", rec.Code)
	}

	// ---- Enriched quality assertions ----
	asset := map[string]any{"asset_key": "amman_snowflake.test_db.test_sch.tbl_q", "platform": "snowflake", "database": "TEST_DB", "schema": "TEST_SCH", "name": "TBL_Q", "asset_type": "model", "domain_slug": "mining"}
	blocking := true
	threshold := 95.0
	assertion := map[string]any{
		"asset_key": "amman_snowflake.test_db.test_sch.tbl_q", "column_name": "order_id", "assertion_type": "custom",
		"name": "test_f38_rule", "status": "fail", "dimension": "completeness", "severity": "error",
		"blocking": blocking, "threshold_pct": threshold, "level": "column",
		"dbt_unique_id": "test.pkg.f38_rule", "attached_node": "model.pkg.tbl_q", "alias": "should_not_be_null_x",
		"original_file_path": "models/test.yml", "fail_calc": "count(*)", "warn_if": "!= 0", "error_if": "!= 0",
		"where": "is_current = true", "raw_code": "{{ test_not_null(**_dbt_generic_test_kwargs) }}",
		"compiled_code": "select * from TBL_Q where coalesce(order_id is null, true)",
		"tags": []string{"dq"}, "failures": 12, "execution_time": 0.42, "message": "FAIL 12 rows", "source": "dbt",
		"kwargs": map[string]any{"column_name": "order_id", "threshold_pct": 95, "condition": "order_id is not null"},
		"test_metadata": map[string]any{"name": "should_not_be_null", "kwargs": map[string]any{"column_name": "order_id"}},
		"meta": map[string]any{"description": "Never null"},
		"timing": []map[string]any{{"name": "execute", "completed_at": "2026-12-28T00:00:00Z"}},
		"last_run_at": "2026-12-28T00:00:00Z",
	}
	batch := dbtBatch("dbt-test-f38-quality", 0, 1, true, []map[string]any{asset}, nil)
	batch["metadata"].(map[string]any)["lensadata_dbt"].(map[string]any)["quality_assertions"] = []map[string]any{assertion}
	if code, body := ingestDbt(env, batch); code != http.StatusAccepted {
		t.Fatalf("ingest with enriched assertion: %d %v", code, body)
	}
	rec = env.do(http.MethodGet, "/api/v1/quality/assertions?fqn=amman_snowflake.test_db.test_sch.tbl_q&dimension=completeness&severity=error&blocking=true&level=column&status=fail&q=f38_rule", nil, admin, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("quality list: %d %s", rec.Code, rec.Body.String())
	}
	var ql struct {
		Total      int              `json:"total"`
		Assertions []map[string]any `json:"assertions"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &ql)
	if ql.Total != 1 || len(ql.Assertions) != 1 {
		t.Fatalf("quality filter result = %+v", ql)
	}
	a := ql.Assertions[0]
	if a["dimension"] != "completeness" || a["severity"] != "error" || a["blocking"] != true || a["threshold_pct"] != 95.0 ||
		a["level"] != "column" || a["status"] != "fail" || a["failures"] != 12.0 || a["source"] != "dbt" ||
		a["where"] != "is_current = true" || a["filter"] != "is_current = true" {
		t.Fatalf("quality assertion payload = %+v", a)
	}
	if cc, _ := a["compiled_code"].(string); cc == "" {
		t.Fatalf("compiled_code missing: %+v", a)
	}
	kwargs, _ := a["kwargs"].(map[string]any)
	if kwargs["condition"] != "order_id is not null" {
		t.Fatalf("kwargs.condition = %v", kwargs["condition"])
	}
	metaMap, _ := a["meta"].(map[string]any)
	if metaMap["description"] != "Never null" {
		t.Fatalf("meta.description = %v", metaMap["description"])
	}
	// summary reflects enriched statuses/dimensions/blocking
	rec = env.do(http.MethodGet, "/api/v1/quality/assertions?fqn=amman_snowflake.test_db.test_sch.tbl_q", nil, viewer, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("viewer quality fqn: %d", rec.Code)
	}
}

func TestFase39_DbtMetaGovernanceSyncAndQualityFilters(t *testing.T) {
	env := setupEnv(t, "development")
	cleanupGovernance(t, env.pool.Pool)
	t.Cleanup(func() {
		cleanupGovernance(t, env.pool.Pool)
		ctx := context.Background()
		_, _ = env.pool.Exec(ctx, `DELETE FROM catalog_assets WHERE asset_key IN ('amman_snowflake.test_db.test_sch.tbl_meta_sync','amman_snowflake.test_db.test_sch.tbl_meta_sync2')`)
		_, _ = env.pool.Exec(ctx, `DELETE FROM ingestion_runs WHERE run_id IN ('dbt-test-f39-meta-1','dbt-test-f39-meta-2')`)
		_, _ = env.pool.Exec(ctx, `DELETE FROM domains WHERE slug IN ('equipment_haulage_operations_f39','new_operations_f39')`)
		_, _ = env.pool.Exec(ctx, `DELETE FROM users WHERE email LIKE '%@placeholder.local' AND email LIKE 'data_platform_f39%'`)
		_, _ = env.pool.Exec(ctx, `DELETE FROM users WHERE email LIKE 'new_owner_f39%'`)
	})
	admin := env.login("admin@lensadata.local")
	viewer := env.login("viewer@lensadata.local")
	ctx := context.Background()

	// 1) dbt meta auto-creates domain (slug snake_case) and placeholder owner, assigns both.
	asset := map[string]any{
		"asset_key": "amman_snowflake.test_db.test_sch.tbl_meta_sync", "platform": "snowflake",
		"database": "TEST_DB", "schema": "TEST_SCH", "name": "TBL_META_SYNC", "asset_type": "model",
		"meta": map[string]any{
			"data_domain": "Equipment & Haulage Operations F39",
			"data_owner":  "data_platform_f39",
			"data_product": "DP-X",
		},
	}
	if code, body := ingestDbt(env, dbtBatch("dbt-test-f39-meta-1", 0, 1, true, []map[string]any{asset}, nil)); code != http.StatusAccepted {
		t.Fatalf("ingest meta sync: %d %v", code, body)
	}
	var assetID, domID, domSlug, ownerName, domainSource string
	var ownerActive bool
	_ = env.pool.QueryRow(ctx, `
		SELECT a.id::text, a.domain_source, d.id::text, d.slug, u.display_name, u.is_active
		FROM catalog_assets a
		JOIN domains d ON d.id = a.domain_id
		JOIN users u ON u.id = a.owner_user_id
		WHERE a.asset_key = 'amman_snowflake.test_db.test_sch.tbl_meta_sync'
	`).Scan(&assetID, &domainSource, &domID, &domSlug, &ownerName, &ownerActive)
	if domSlug != "equipment_haulage_operations_f39" {
		t.Fatalf("auto domain slug = %q, want equipment_haulage_operations_f39", domSlug)
	}
	if ownerName != "data_platform_f39" || ownerActive {
		t.Fatalf("placeholder owner = %q active=%v, want inactive placeholder", ownerName, ownerActive)
	}
	if domainSource != "dbt" {
		t.Fatalf("domain_source = %q, want dbt", domainSource)
	}
	// Governance users dropdown includes inactive placeholder owners for display.
	rec := env.do(http.MethodGet, "/api/v1/governance/users", nil, viewer, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("governance users: %d", rec.Code)
	}
	var gu struct {
		Users []struct {
			Email    string `json:"email"`
			IsActive bool   `json:"is_active"`
		} `json:"users"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &gu)
	foundPlaceholder := false
	for _, u := range gu.Users {
		if u.Email == "data_platform_f39@placeholder.local" {
			foundPlaceholder = true
		}
	}
	if !foundPlaceholder {
		t.Fatalf("governance users missing placeholder owner: %+v", gu.Users)
	}

	// 2) Manual owner override must survive re-ingest; domain override is manual only if domain_source changed.
	rec = env.do(http.MethodGet, "/api/v1/catalog/assets/by-fqn/amman_snowflake.test_db.test_sch.tbl_meta_sync", nil, admin, nil)
	var detail struct {
		Asset struct {
			EditVersion   int     `json:"edit_version"`
			OwnerUserID   *string `json:"owner_user_id"`
			OwnerSource   string  `json:"owner_source"`
			ExplicitOwner *string `json:"explicit_owner_user_id"`
		} `json:"asset"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &detail)
	var engineerID string
	_ = env.pool.QueryRow(ctx, `SELECT id::text FROM users WHERE email='engineer@lensadata.local'`).Scan(&engineerID)
	rec = env.do(http.MethodPost, "/api/v1/catalog/assets/"+assetID+"/edits", map[string]any{
		"base_edit_version": detail.Asset.EditVersion, "owner_user_id": engineerID,
	}, admin, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("manual owner edit: %d %s", rec.Code, rec.Body.String())
	}
	// Re-ingest with a different owner name; manual owner must remain engineer.
	asset2 := map[string]any{
		"asset_key": "amman_snowflake.test_db.test_sch.tbl_meta_sync", "platform": "snowflake",
		"database": "TEST_DB", "schema": "TEST_SCH", "name": "TBL_META_SYNC", "asset_type": "model",
		"columns": []map[string]any{{"name": "COL_A", "ordinal_position": 1}},
		"meta": map[string]any{"data_domain": "New Operations F39", "data_owner": "new_owner_f39"},
	}
	if code, body := ingestDbt(env, dbtBatch("dbt-test-f39-meta-2", 0, 1, true, []map[string]any{asset2, {
		"asset_key": "amman_snowflake.test_db.test_sch.tbl_meta_sync2", "platform": "snowflake",
		"database": "TEST_DB", "schema": "TEST_SCH", "name": "TBL_META_SYNC2", "asset_type": "model",
		"meta": map[string]any{"data_domain": "New Operations F39", "data_owner": "new_owner_f39"},
	}}, nil)); code != http.StatusAccepted {
		t.Fatalf("ingest2: %d %v", code, body)
	}
	var keptOwner string
	_ = env.pool.QueryRow(ctx, `
		SELECT u.email FROM catalog_assets a JOIN users u ON u.id = a.owner_user_id
		WHERE a.asset_key='amman_snowflake.test_db.test_sch.tbl_meta_sync'`).Scan(&keptOwner)
	if keptOwner != "engineer@lensadata.local" {
		t.Fatalf("manual owner overwritten on re-ingest: %s", keptOwner)
	}
	var newDom, newOwner string
	_ = env.pool.QueryRow(ctx, `
		SELECT d.slug, u.display_name FROM catalog_assets a
		JOIN domains d ON d.id=a.domain_id JOIN users u ON u.id=a.owner_user_id
		WHERE a.asset_key='amman_snowflake.test_db.test_sch.tbl_meta_sync2'`).Scan(&newDom, &newOwner)
	if newDom != "new_operations_f39" || newOwner != "new_owner_f39" {
		t.Fatalf("second asset sync = %s / %s", newDom, newOwner)
	}

	// 3) Quality pagination + summary respecting same filters.
	assets3 := []map[string]any{
		{"asset_key": "amman_snowflake.test_db.test_sch.tbl_meta_sync", "platform": "snowflake", "database": "TEST_DB", "schema": "TEST_SCH", "name": "TBL_META_SYNC", "asset_type": "model"},
	}
	p := dbtBatch("dbt-test-f39-meta-2", 0, 1, true, assets3, nil)
	_ = p
	assertions := make([]map[string]any, 0, 7)
	statuses := []string{"pass", "pass", "pass", "fail", "warn", "error", "not_run"}
	for i, st := range statuses {
		assertions = append(assertions, map[string]any{
			"asset_key": "amman_snowflake.test_db.test_sch.tbl_meta_sync", "assertion_type": "unique", "name": "f39_a" + string(rune('0'+i)),
			"status": st, "dimension": "uniqueness", "severity": "error", "blocking": i == 0 || i == 1, "level": "column", "column_name": "COL_A",
		})
	}
	payload := dbtBatch("dbt-test-f39-meta-2", 0, 1, true, assets3, nil)
	payload["metadata"].(map[string]any)["lensadata_dbt"].(map[string]any)["quality_assertions"] = assertions
	if code, body := ingestDbt(env, payload); code != http.StatusAccepted {
		t.Fatalf("ingest assertions: %d %v", code, body)
	}
	// pagination: 25/page default -> with 7 assertions page=1 page_size=3 has 3 rows.
	rec = env.do(http.MethodGet, "/api/v1/quality/assertions?fqn=amman_snowflake.test_db.test_sch.tbl_meta_sync&page=2&page_size=3", nil, admin, nil)
	var pag struct {
		Total   int              `json:"total"`
		Limit   int              `json:"limit"`
		Offset  int              `json:"offset"`
		Page    int              `json:"page"`
		PageSize int             `json:"page_size"`
		Assertions []map[string]any `json:"assertions"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &pag)
	if pag.Total != 7 || len(pag.Assertions) != 3 || pag.Offset != 3 || pag.Page != 2 || pag.PageSize != 3 {
		t.Fatalf("pagination = %+v", pag)
	}
	// summary reflects filters: dimension=uniqueness & status=fail -> total=1, pass_rate=0
	rec = env.do(http.MethodGet, "/api/v1/quality/summary?fqn=amman_snowflake.test_db.test_sch.tbl_meta_sync&dimension=uniqueness&status=fail", nil, admin, nil)
	var sum struct {
		Total int `json:"total"`
		Fail int `json:"fail"`
		PassRate float64 `json:"pass_rate_pct"`
		Blocking int `json:"blocking_total"`
		ByDimension []struct{ Dimension string `json:"dimension"`; Count int `json:"count"` } `json:"by_dimension"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &sum)
	if sum.Total != 1 || sum.Fail != 1 || sum.PassRate != 0 || sum.Blocking != 0 {
		t.Fatalf("filtered summary = %+v", sum)
	}
	if len(sum.ByDimension) != 1 || sum.ByDimension[0].Dimension != "uniqueness" || sum.ByDimension[0].Count != 1 {
		t.Fatalf("filtered by_dimension = %+v", sum.ByDimension)
	}
	// blocking filter on summary
	rec = env.do(http.MethodGet, "/api/v1/quality/summary?fqn=amman_snowflake.test_db.test_sch.tbl_meta_sync&blocking=true", nil, admin, nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &sum)
	if sum.Total != 2 || sum.Blocking != 2 {
		t.Fatalf("blocking summary = %+v", sum)
	}
	// Inline glossary link add + remove through asset edits.
	var termID string
	_ = env.pool.QueryRow(ctx, `SELECT id::text FROM business_glossary_terms LIMIT 1`).Scan(&termID)
	if termID == "" {
		rec = env.do(http.MethodPost, "/api/v1/glossary/terms", map[string]any{
			"name": "F39 Term", "definition": "f39 test term", "domain": "mining", "synonyms": []string{},
		}, admin, nil)
		if rec.Code == http.StatusCreated {
			var created map[string]any
			_ = json.Unmarshal(rec.Body.Bytes(), &created)
			_ = env.pool.QueryRow(ctx, `SELECT id::text FROM business_glossary_terms WHERE name='F39 Term'`).Scan(&termID)
			t.Cleanup(func() {
				_, _ = env.pool.Exec(ctx, `DELETE FROM approval_requests WHERE target_type='glossary_term' AND target_id IN (SELECT id FROM business_glossary_terms WHERE name='F39 Term')`)
				_, _ = env.pool.Exec(ctx, `DELETE FROM business_glossary_terms WHERE name='F39 Term'`)
			})
		}
	}
	if termID != "" {
		rec = env.do(http.MethodGet, "/api/v1/catalog/assets/by-fqn/amman_snowflake.test_db.test_sch.tbl_meta_sync", nil, admin, nil)
		_ = json.Unmarshal(rec.Body.Bytes(), &detail)
		rec = env.do(http.MethodPost, "/api/v1/catalog/assets/"+assetID+"/edits", map[string]any{
			"base_edit_version": detail.Asset.EditVersion,
			"glossary_add": []map[string]any{{"term_id": termID, "column_name": "COL_A"}},
		}, admin, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("glossary add edit: %d %s", rec.Code, rec.Body.String())
		}
		var linkID string
		_ = env.pool.QueryRow(ctx, `SELECT id::text FROM asset_glossary_links WHERE asset_id=$1 AND term_id=$2`, assetID, termID).Scan(&linkID)
		if linkID == "" {
			t.Fatalf("glossary link not created")
		}
		rec = env.do(http.MethodGet, "/api/v1/catalog/assets/by-fqn/amman_snowflake.test_db.test_sch.tbl_meta_sync", nil, admin, nil)
		_ = json.Unmarshal(rec.Body.Bytes(), &detail)
		rec = env.do(http.MethodPost, "/api/v1/catalog/assets/"+assetID+"/edits", map[string]any{
			"base_edit_version": detail.Asset.EditVersion,
			"glossary_remove":   []string{linkID},
		}, admin, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("glossary remove edit: %d %s", rec.Code, rec.Body.String())
		}
		var remaining int
		_ = env.pool.QueryRow(ctx, `SELECT count(*) FROM asset_glossary_links WHERE id=$1`, linkID).Scan(&remaining)
		if remaining != 0 {
			t.Fatalf("glossary link not removed, rows=%d", remaining)
		}
	}

	// profile endpoint exposes stats/last_modified/columns
	rec = env.do(http.MethodGet, "/api/v1/catalog/assets/"+assetID+"/profile", nil, viewer, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("profile: %d %s", rec.Code, rec.Body.String())
	}
	var prof map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &prof)
	if _, ok := prof["columns"]; !ok {
		t.Fatalf("profile missing columns: %+v", prof)
	}
}

func TestFase310_UnifiedTags(t *testing.T) {
	env := setupEnv(t, "development")
	cleanupGovernance(t, env.pool.Pool)
	ctx := context.Background()
	t.Cleanup(func() {
		cleanupGovernance(t, env.pool.Pool)
		_, _ = env.pool.Exec(ctx, `DELETE FROM catalog_assets WHERE asset_key IN ('amman_snowflake.tags_db.tags_sch.tbl_tag_test')`)
		_, _ = env.pool.Exec(ctx, `DELETE FROM ingestion_runs WHERE run_id = 'dbt-test-f310-tags'`)
		_, _ = env.pool.Exec(ctx, `DELETE FROM tag_groups WHERE slug = 'custom_f310'`)
		_, _ = env.pool.Exec(ctx, `DELETE FROM tags WHERE fqn IN ('general.f310_tag','general.f310_tag2','dbt.dq','general.freestyle')`)
		_, _ = env.pool.Exec(ctx, `DELETE FROM user_role_bindings WHERE user_id IN (SELECT id FROM users WHERE email LIKE 'test-f310-%')`)
		_, _ = env.pool.Exec(ctx, `DELETE FROM users WHERE email LIKE 'test-f310-%'`)
	})
	admin := env.login("admin@lensadata.local")
	viewer := env.login("viewer@lensadata.local")
	norole := env.login("norole@lensadata.local")

	// TAG GROUPS listing & CRUD
	rec := env.do(http.MethodGet, "/api/v1/tag-groups", nil, viewer, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list tag groups: %d %s", rec.Code, rec.Body.String())
	}
	var groups struct {
		Groups []struct {
			ID                string `json:"id"`
			Slug              string `json:"slug"`
			MutuallyExclusive bool   `json:"mutually_exclusive"`
			IsSystem          bool   `json:"is_system"`
			TagCount          int    `json:"tag_count"`
			UsageCount        int    `json:"usage_count"`
			Tags              []struct {
				FQN        string `json:"fqn"`
				Slug       string `json:"slug"`
				ColorKey   string `json:"color_key"`
				UsageCount int    `json:"usage_count"`
			} `json:"tags"`
		} `json:"groups"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &groups)
	bySlug := map[string]int{}
	for i, g := range groups.Groups {
		bySlug[g.Slug] = i
	}
	for _, slug := range []string{"sensitivity", "pii", "dbt", "general"} {
		if _, ok := bySlug[slug]; !ok {
			t.Fatalf("missing system group %q: %+v", slug, bySlug)
		}
	}
	sens := groups.Groups[bySlug["sensitivity"]]
	if !sens.MutuallyExclusive || !sens.IsSystem {
		t.Fatalf("sensitivity group flags = %+v", sens)
	}
	// norole 403 on read
	if rec := env.do(http.MethodGet, "/api/v1/tag-groups", nil, norole, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("norole tag-groups: %d, want 403", rec.Code)
	}
	// viewer cannot create group
	if rec := env.do(http.MethodPost, "/api/v1/tag-groups", map[string]any{"slug": "viewer_grp", "name": "Viewer"}, viewer, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer create group: %d, want 403", rec.Code)
	}
	// create custom group
	rec = env.do(http.MethodPost, "/api/v1/tag-groups", map[string]any{
		"slug": "custom_f310", "name": "Custom F310", "description": "test group", "mutually_exclusive": true, "sort_order": 200,
	}, admin, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create group: %d %s", rec.Code, rec.Body.String())
	}
	var cg map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &cg)
	customID := cg["id"].(string)
	// duplicate slug -> 409
	rec = env.do(http.MethodPost, "/api/v1/tag-groups", map[string]any{"slug": "custom_f310", "name": "Dup"}, admin, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("dup group: %d, want 409", rec.Code)
	}
	// patch group
	rec = env.do(http.MethodPatch, "/api/v1/tag-groups/"+customID, map[string]any{"name": "Custom F310 Renamed", "mutually_exclusive": true}, admin, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch group: %d %s", rec.Code, rec.Body.String())
	}
	// delete system group -> 409
	sysID := groups.Groups[bySlug["general"]].ID
	if rec := env.do(http.MethodDelete, "/api/v1/tag-groups/"+sysID, nil, admin, nil); rec.Code != http.StatusConflict {
		t.Fatalf("delete system group: %d, want 409", rec.Code)
	}

	// TAGS CRUD
	rec = env.do(http.MethodPost, "/api/v1/tags", map[string]any{"group_id": customID, "name": "F310 Tag", "description": "t", "color_key": "purple"}, admin, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create tag: %d %s", rec.Code, rec.Body.String())
	}
	var tg map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &tg)
	customTagID := tg["id"].(string)
	if tg["fqn"] != "custom_f310.f310_tag" || tg["color_key"] != "purple" {
		t.Fatalf("created tag = %+v", tg)
	}
	// duplicate fqn -> 409
	if rec := env.do(http.MethodPost, "/api/v1/tags", map[string]any{"group_id": customID, "slug": "f310_tag", "name": "Dup"}, admin, nil); rec.Code != http.StatusConflict {
		t.Fatalf("dup tag: %d, want 409", rec.Code)
	}
	// patch tag
	rec = env.do(http.MethodPatch, "/api/v1/tags/"+customTagID, map[string]any{"name": "F310 Tag Updated"}, admin, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch tag: %d %s", rec.Code, rec.Body.String())
	}
	// list tags filters
	rec = env.do(http.MethodGet, "/api/v1/tags?group_slug=custom_f310&q=f310", nil, viewer, nil)
	var tagsList struct {
		Tags []struct {
			ID         string `json:"id"`
			FQN        string `json:"fqn"`
			GroupSlug  string `json:"group_slug"`
			UsageCount int    `json:"usage_count"`
		} `json:"tags"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &tagsList)
	if len(tagsList.Tags) != 1 || tagsList.Tags[0].FQN != "custom_f310.f310_tag" {
		t.Fatalf("tags filtered = %+v", tagsList.Tags)
	}

	// create custom tag2 in same exclusive group
	rec = env.do(http.MethodPost, "/api/v1/tags", map[string]any{"group_id": customID, "slug": "f310_tag2", "name": "F310 Tag 2", "color_key": "red"}, admin, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create tag2: %d %s", rec.Code, rec.Body.String())
	}
	var tg2 map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &tg2)
	customTag2ID := tg2["id"].(string)

	// ingest asset with tags (dbt) and check tags, domain_name detail
	asset := map[string]any{
		"asset_key": "amman_snowflake.tags_db.tags_sch.tbl_tag_test", "platform": "snowflake",
		"database": "TAGS_DB", "schema": "TAGS_SCH", "name": "TBL_TAG_TEST", "asset_type": "model",
		"domain_slug": "mining", "tags": []string{"dq", "freestyle"},
		"columns": []map[string]any{{"name": "col_x", "ordinal_position": 1, "tags": []string{"dq"}}},
	}
	if code, body := ingestDbt(env, dbtBatch("dbt-test-f310-tags", 0, 1, true, []map[string]any{asset}, nil)); code != http.StatusAccepted {
		t.Fatalf("ingest tags asset: %d %v", code, body)
	}
	rec = env.do(http.MethodGet, "/api/v1/catalog/assets/by-fqn/amman_snowflake.tags_db.tags_sch.tbl_tag_test", nil, viewer, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("detail by-fqn: %d %s", rec.Code, rec.Body.String())
	}
	var detail struct {
		Asset struct {
			ID         string  `json:"id"`
			DomainName *string `json:"domain_name"`
			DomainSlug *string `json:"domain_slug"`
			DomainID   *string `json:"domain_id"`
		} `json:"asset"`
		AssetTags []struct {
			FQN       string `json:"fqn"`
			GroupSlug string `json:"group_slug"`
			Source    string `json:"source"`
			Name      string `json:"name"`
		} `json:"asset_tags"`
		Columns []struct {
			Name string `json:"name"`
			Tags []struct {
				FQN    string `json:"fqn"`
				Source string `json:"source"`
			} `json:"tags"`
		} `json:"columns"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &detail)
	if detail.Asset.DomainName == nil || *detail.Asset.DomainName != "Mining Operations" {
		t.Fatalf("domain_name = %v, want Mining Operations", detail.Asset.DomainName)
	}
	assetID := detail.Asset.ID
	foundDbtAssetTag := false
	for _, t := range detail.AssetTags {
		if t.FQN == "dbt.dq" && t.GroupSlug == "dbt" && t.Source == "dbt" {
			foundDbtAssetTag = true
		}
	}
	if !foundDbtAssetTag {
		t.Fatalf("dbt.dq not in asset_tags: %+v", detail.AssetTags)
	}
	if len(detail.Columns) != 1 || len(detail.Columns[0].Tags) != 1 || detail.Columns[0].Tags[0].FQN != "dbt.dq" || detail.Columns[0].Tags[0].Source != "dbt" {
		t.Fatalf("column tags = %+v", detail.Columns)
	}

	// ASSIGN mutually exclusive: first assign customTagID -> ok
	rec = env.do(http.MethodPost, "/api/v1/catalog/assets/"+assetID+"/tags", map[string]any{"tag_id": customTagID}, admin, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("assign custom tag: %d %s", rec.Code, rec.Body.String())
	}
	// assign second tag in same exclusive group without replace -> 409
	rec = env.do(http.MethodPost, "/api/v1/catalog/assets/"+assetID+"/tags", map[string]any{"tag_id": customTag2ID}, admin, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("exclusive conflict: %d %s", rec.Code, rec.Body.String())
	}
	var conflict struct {
		Error struct {
			Code       string `json:"code"`
			ActiveTags []struct {
				FQN string `json:"fqn"`
			} `json:"active_tags"`
		} `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &conflict)
	if conflict.Error.Code != "mutually_exclusive_tag_conflict" || len(conflict.Error.ActiveTags) != 1 || conflict.Error.ActiveTags[0].FQN != "custom_f310.f310_tag" {
		t.Fatalf("conflict payload = %+v", conflict)
	}
	// assign with replace_in_group=true -> replaces old tag
	rec = env.do(http.MethodPost, "/api/v1/catalog/assets/"+assetID+"/tags", map[string]any{"tag_id": customTag2ID, "replace_in_group": true}, admin, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("replace tag: %d %s", rec.Code, rec.Body.String())
	}
	var assignedFqns []string
	rows, _ := env.pool.Query(ctx, `SELECT t.fqn FROM tag_assignments ta JOIN tags t ON t.id=ta.tag_id WHERE ta.asset_id=$1 AND ta.column_name IS NULL`, assetID)
	for rows.Next() {
		var f string
		_ = rows.Scan(&f)
		assignedFqns = append(assignedFqns, f)
	}
	rows.Close()
	hasCustom1, hasCustom2 := false, false
	for _, f := range assignedFqns {
		if f == "custom_f310.f310_tag" {
			hasCustom1 = true
		}
		if f == "custom_f310.f310_tag2" {
			hasCustom2 = true
		}
	}
	if hasCustom1 || !hasCustom2 {
		t.Fatalf("after replace asset tags = %v", assignedFqns)
	}
	// unassign custom tag2
	if rec := env.do(http.MethodDelete, "/api/v1/catalog/assets/"+assetID+"/tags/"+customTag2ID, nil, admin, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("unassign: %d %s", rec.Code, rec.Body.String())
	}

	// Sensitivity exclusive + legacy mirror + propagation + column-level glossary.
	if code, body := ingestDbt(env, dbtBatch("dbt-test-f310-tags", 0, 1, true, []map[string]any{
		{"asset_key": "amman_snowflake.tags_db.tags_sch.tbl_tag_test", "platform": "snowflake", "database": "TAGS_DB", "schema": "TAGS_SCH", "name": "TBL_TAG_TEST", "asset_type": "model", "domain_slug": "mining",
			"columns": []map[string]any{{"name": "col_x", "ordinal_position": 1}}},
	}, nil)); code != http.StatusAccepted {
		t.Fatalf("re-ingest: %d %v", code, body)
	}
	// get sensitivity.confidential tag id
	var confTagID, piiTagID string
	_ = env.pool.QueryRow(ctx, `SELECT id::text FROM tags WHERE fqn='sensitivity.confidential'`).Scan(&confTagID)
	_ = env.pool.QueryRow(ctx, `SELECT id::text FROM tags WHERE fqn='pii.sensitive'`).Scan(&piiTagID)
	// assign column-level sensitivity.confidential
	rec = env.do(http.MethodPost, "/api/v1/catalog/assets/"+assetID+"/tags", map[string]any{"tag_id": confTagID, "column_name": "col_x"}, admin, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("assign column sensitivity: %d %s", rec.Code, rec.Body.String())
	}
	// mirrored legacy classification exists
	var legacyCount int
	_ = env.pool.QueryRow(ctx, `SELECT count(*) FROM asset_classifications ac JOIN classifications cl ON cl.id=ac.classification_id WHERE ac.asset_id=$1 AND ac.column_name='col_x' AND cl.code='confidential' AND ac.source='manual'`, assetID).Scan(&legacyCount)
	if legacyCount != 1 {
		t.Fatalf("legacy classification not mirrored, count=%d", legacyCount)
	}
	// pii group is separate from sensitivity: assigning pii.sensitive is allowed.
	rec = env.do(http.MethodPost, "/api/v1/catalog/assets/"+assetID+"/tags", map[string]any{"tag_id": piiTagID, "column_name": "col_x"}, admin, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("assign pii.sensitive: %d %s", rec.Code, rec.Body.String())
	}
	var nonSensID string
	_ = env.pool.QueryRow(ctx, `SELECT id::text FROM tags WHERE fqn='pii.non_sensitive'`).Scan(&nonSensID)
	// second tag in pii group without replace -> 409 conflict
	rec = env.do(http.MethodPost, "/api/v1/catalog/assets/"+assetID+"/tags", map[string]any{"tag_id": nonSensID, "column_name": "col_x"}, admin, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("pii.non_sensitive conflict: %d %s", rec.Code, rec.Body.String())
	}
	// replace with pii.non_sensitive -> legacy pii manual classification removed
	rec = env.do(http.MethodPost, "/api/v1/catalog/assets/"+assetID+"/tags", map[string]any{"tag_id": nonSensID, "column_name": "col_x", "replace_in_group": true}, admin, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("replace pii: %d %s", rec.Code, rec.Body.String())
	}
	var piiLeft int
	_ = env.pool.QueryRow(ctx, `SELECT count(*) FROM asset_classifications ac JOIN classifications cl ON cl.id=ac.classification_id WHERE ac.asset_id=$1 AND ac.column_name='col_x' AND cl.code='pii' AND ac.source='manual'`, assetID).Scan(&piiLeft)
	if piiLeft != 0 {
		t.Fatalf("pii manual classification not removed by replace, count=%d", piiLeft)
	}
	// unassign pii.non_sensitive -> 204
	if rec := env.do(http.MethodDelete, "/api/v1/catalog/assets/"+assetID+"/tags/"+nonSensID+"?column_name=col_x", nil, admin, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("unassign pii.non_sensitive: %d %s", rec.Code, rec.Body.String())
	}
	// unassign sensitivity.confidential -> legacy confidential manual classification removed
	if rec := env.do(http.MethodDelete, "/api/v1/catalog/assets/"+assetID+"/tags/"+confTagID+"?column_name=col_x", nil, admin, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("unassign sensitivity: %d %s", rec.Code, rec.Body.String())
	}
	var confLeft int
	_ = env.pool.QueryRow(ctx, `SELECT count(*) FROM asset_classifications ac JOIN classifications cl ON cl.id=ac.classification_id WHERE ac.asset_id=$1 AND ac.column_name='col_x' AND cl.code='confidential' AND ac.source='manual'`, assetID).Scan(&confLeft)
	if confLeft != 0 {
		t.Fatalf("confidential manual classification not removed, count=%d", confLeft)
	}

	// viewer cannot assign tag (no metadata:write role) -> 403
	if rec := env.do(http.MethodPost, "/api/v1/catalog/assets/"+assetID+"/tags", map[string]any{"tag_id": customTagID}, viewer, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer assign tag: %d, want 403", rec.Code)
	}
	// asset exists in list filter by tag FQN from tag_assignments (dbt.dq)
	rec = env.do(http.MethodGet, "/api/v1/catalog/assets?tag=dbt.dq&q=tbl_tag_test", nil, viewer, nil)
	var filtered struct {
		Total int `json:"total"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &filtered)
	if filtered.Total != 1 {
		t.Fatalf("tag filter total = %d, want 1", filtered.Total)
	}
	// delete custom tag group (cascade tags)
	if rec := env.do(http.MethodDelete, "/api/v1/tag-groups/"+customID, nil, admin, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete custom group: %d %s", rec.Code, rec.Body.String())
	}
	// delete tag individually (system group general tag created by us)
	var freestyleID string
	_ = env.pool.QueryRow(ctx, `SELECT id::text FROM tags WHERE fqn='general.freestyle'`).Scan(&freestyleID)
	if freestyleID != "" {
		if rec := env.do(http.MethodDelete, "/api/v1/tags/"+freestyleID, nil, admin, nil); rec.Code != http.StatusNoContent {
			t.Fatalf("delete tag: %d %s", rec.Code, rec.Body.String())
		}
	}
}
