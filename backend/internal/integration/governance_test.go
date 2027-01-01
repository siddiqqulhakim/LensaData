package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func cleanupGovernance(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	// Remove glossary terms and dependent rows created by governance tests.
	_, _ = pool.Exec(ctx, `DELETE FROM approval_requests WHERE target_type = 'glossary_term' AND target_id IN (SELECT id FROM business_glossary_terms WHERE slug LIKE 'test-%')`)
	_, _ = pool.Exec(ctx, `DELETE FROM business_glossary_terms WHERE slug LIKE 'test-%'`)
	_, _ = pool.Exec(ctx, `DELETE FROM approval_requests WHERE target_type = 'catalog_asset' AND target_id IN (SELECT id FROM catalog_assets WHERE asset_key LIKE 'test.%')`)
	cleanupCatalog(t, pool)
}

func createTerm(env *testEnv, cookies []*http.Cookie, body map[string]any) (int, map[string]any) {
	rec := env.do(http.MethodPost, "/api/v1/glossary/terms", body, cookies, nil)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func approve(env *testEnv, cookies []*http.Cookie, requestID, decision, comment string) (int, map[string]any) {
	rec := env.do(http.MethodPost, "/api/v1/approvals/"+requestID+"/decision", map[string]any{"decision": decision, "comment": comment}, cookies, nil)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func TestGlossary_FullApprovalFlow(t *testing.T) {
	env := setupEnv(t, "development")
	cleanupGovernance(t, env.pool.Pool)
	t.Cleanup(func() { cleanupGovernance(t, env.pool.Pool) })

	engineer := env.login("engineer@lensadata.local")
	steward := env.login("steward@lensadata.local")
	owner := env.login("owner@lensadata.local")
	viewer := env.login("viewer@lensadata.local")
	norole := env.login("norole@lensadata.local")

	// Validation: empty name/definition -> 422
	code, _ := createTerm(env, engineer, map[string]any{"name": "", "definition": "", "domain": "mining"})
	if code != http.StatusUnprocessableEntity {
		t.Fatalf("empty term: got %d, want 422", code)
	}

	// engineer (global metadata:write) creates term in mining.
	code, created := createTerm(env, engineer, map[string]any{
		"name": "Test Order Value", "definition": "Total monetary value of an order", "domain": "mining",
		"synonyms": []string{"order amount"},
	})
	if code != http.StatusCreated {
		t.Fatalf("create term: got %d (%v), want 201", code, created)
	}
	termID := created["term_id"].(string)
	reqID := created["request_id"].(string)

	// viewer (no metadata:write) and norole cannot create terms (403).
	code, _ = createTerm(env, viewer, map[string]any{"name": "Test Viewer Term", "definition": "x", "domain": "mining"})
	if code != http.StatusForbidden {
		t.Fatalf("viewer create: got %d, want 403", code)
	}
	code, _ = createTerm(env, norole, map[string]any{"name": "Test Norole Term", "definition": "x", "domain": "mining"})
	if code != http.StatusForbidden {
		t.Fatalf("norole create: got %d, want 403", code)
	}

	// Duplicate slug -> 422
	code, _ = createTerm(env, engineer, map[string]any{"name": "Test Order Value", "definition": "dup", "domain": "mining"})
	if code != http.StatusUnprocessableEntity {
		t.Fatalf("duplicate slug: got %d, want 422", code)
	}

	// viewer / norole cannot decide step 1 (403).
	code, _ = approve(env, viewer, reqID, "approve", "")
	if code != http.StatusForbidden {
		t.Fatalf("viewer approve: got %d, want 403", code)
	}
	code, _ = approve(env, norole, reqID, "approve", "")
	if code != http.StatusForbidden {
		t.Fatalf("norole approve: got %d, want 403", code)
	}

	// steward@ (mining data_steward) approves step 1 -> pending_owner.
	code, body := approve(env, steward, reqID, "approve", "looks good")
	if code != http.StatusOK || body["status"] != "pending_owner" {
		t.Fatalf("steward step1: got %d %v, want 200 pending_owner", code, body)
	}

	// steward@ cannot approve step 2 (needs data_owner) -> 403.
	code, _ = approve(env, steward, reqID, "approve", "")
	if code != http.StatusForbidden {
		t.Fatalf("steward step2: got %d, want 403", code)
	}

	// owner@ (mining data_owner) approves step 2 -> approved.
	code, body = approve(env, owner, reqID, "approve", "approved")
	if code != http.StatusOK || body["status"] != "approved" {
		t.Fatalf("owner step2: got %d %v, want 200 approved", code, body)
	}

	// Term now approved and listed.
	rec := env.do(http.MethodGet, "/api/v1/glossary/terms?q=Test+Order+Value&limit=10", nil, viewer, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("glossary list: %d %s", rec.Code, rec.Body.String())
	}
	var list struct {
		Terms []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
			Version int   `json:"version"`
		} `json:"terms"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	found := false
	for _, term := range list.Terms {
		if term.ID == termID {
			found = true
			if term.Status != "approved" {
				t.Errorf("term status = %q, want approved", term.Status)
			}
			if term.Version != 1 {
				t.Errorf("term version = %d, want 1", term.Version)
			}
		}
	}
	if !found {
		t.Fatalf("approved term not listed: %s", rec.Body.String())
	}

	// Approving an already-approved request -> 409.
	code, _ = approve(env, owner, reqID, "approve", "")
	if code != http.StatusConflict {
		t.Fatalf("approve closed request: got %d, want 409", code)
	}
}

func TestGlossary_OptimisticLocking(t *testing.T) {
	env := setupEnv(t, "development")
	cleanupGovernance(t, env.pool.Pool)
	t.Cleanup(func() { cleanupGovernance(t, env.pool.Pool) })

	engineer := env.login("engineer@lensadata.local")
	steward := env.login("steward@lensadata.local")
	owner := env.login("owner@lensadata.local")

	code, created := createTerm(env, engineer, map[string]any{
		"name": "Test Lock Term", "definition": "v1 definition", "domain": "mining",
	})
	if code != http.StatusCreated {
		t.Fatalf("create: %d %v", code, created)
	}
	termID := created["term_id"].(string)
	approve(env, steward, created["request_id"].(string), "approve", "")
	approve(env, owner, created["request_id"].(string), "approve", "")

	// Update #1 with base_version=1
	rec := env.do(http.MethodPost, "/api/v1/glossary/terms/"+termID+"/propose-update", map[string]any{
		"definition": "v2 definition", "base_version": 1,
	}, engineer, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("update #1: %d %s", rec.Code, rec.Body.String())
	}
	var up1 map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &up1)
	req1 := up1["request_id"].(string)

	// Second concurrent update on the same term/type while first still active -> 409 (one active ticket rule).
	rec = env.do(http.MethodPost, "/api/v1/glossary/terms/"+termID+"/propose-update", map[string]any{
		"definition": "v3 definition", "base_version": 1,
	}, engineer, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("concurrent update: got %d, want 409", rec.Code)
	}

	// Approve update #1 fully -> version becomes 2.
	approve(env, steward, req1, "approve", "")
	code, body := approve(env, owner, req1, "approve", "")
	if code != http.StatusOK || body["status"] != "approved" {
		t.Fatalf("approve update #1: %d %v", code, body)
	}

	// Now create an update with a STALE base_version (1) while DB version is 2: it can be created
	// (version check happens at approve time), then approval must fail with 409 conflict.
	rec = env.do(http.MethodPost, "/api/v1/glossary/terms/"+termID+"/propose-update", map[string]any{
		"definition": "stale edit", "base_version": 1,
	}, engineer, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("stale propose: %d %s", rec.Code, rec.Body.String())
	}
	var stale map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &stale)
	staleReq := stale["request_id"].(string)
	approve(env, steward, staleReq, "approve", "")
	code, _ = approve(env, owner, staleReq, "approve", "")
	if code != http.StatusConflict {
		t.Fatalf("stale base_version approve: got %d, want 409", code)
	}

	// Verify the term is still at v2 definition.
	rec = env.do(http.MethodGet, "/api/v1/glossary/terms/"+termID, nil, engineer, nil)
	var detail struct {
		Term struct {
			Definition string `json:"definition"`
			Version    int    `json:"version"`
		} `json:"term"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &detail)
	if detail.Term.Definition != "v2 definition" || detail.Term.Version != 2 {
		t.Fatalf("term after stale approve: def=%q version=%d, want v2/2", detail.Term.Definition, detail.Term.Version)
	}
}

func TestGlossary_CancelAndReject(t *testing.T) {
	env := setupEnv(t, "development")
	cleanupGovernance(t, env.pool.Pool)
	t.Cleanup(func() { cleanupGovernance(t, env.pool.Pool) })

	engineer := env.login("engineer@lensadata.local")
	steward := env.login("steward@lensadata.local")
	admin := env.login("admin@lensadata.local")
	other := env.login("custodian@lensadata.local")

	// Term created by engineer in mining.
	code, created := createTerm(env, engineer, map[string]any{
		"name": "Test Cancel Term", "definition": "to cancel", "domain": "mining",
	})
	if code != http.StatusCreated {
		t.Fatalf("create: %d", code)
	}
	reqID := created["request_id"].(string)
	termID := created["term_id"].(string)

	// Other non-admin non-requester cannot cancel -> 403.
	rec := env.do(http.MethodPost, "/api/v1/approvals/"+reqID+"/cancel", nil, other, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("other cancel: got %d, want 403", rec.Code)
	}
	// Requester cancels -> 200 cancelled; term returns to draft.
	rec = env.do(http.MethodPost, "/api/v1/approvals/"+reqID+"/cancel", nil, engineer, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("requester cancel: %d %s", rec.Code, rec.Body.String())
	}
	rec = env.do(http.MethodGet, "/api/v1/glossary/terms/"+termID, nil, engineer, nil)
	var detail struct {
		Term struct{ Status string `json:"status"` } `json:"term"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &detail)
	if detail.Term.Status != "draft" {
		t.Fatalf("term status after cancel = %q, want draft", detail.Term.Status)
	}

	// New term, cancelled by global admin.
	code, created2 := createTerm(env, engineer, map[string]any{
		"name": "Test Admin Cancel", "definition": "cancelled by admin", "domain": "mining",
	})
	if code != http.StatusCreated {
		t.Fatalf("create2: %d", code)
	}
	rec = env.do(http.MethodPost, "/api/v1/approvals/"+created2["request_id"].(string)+"/cancel", nil, admin, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin cancel: %d", rec.Code)
	}

	// Reject requires a comment (422), and with comment closes ticket as rejected.
	code, created3 := createTerm(env, engineer, map[string]any{
		"name": "Test Reject Term", "definition": "to reject", "domain": "mining",
	})
	if code != http.StatusCreated {
		t.Fatalf("create3: %d", code)
	}
	req3 := created3["request_id"].(string)
	code, _ = approve(env, steward, req3, "reject", "")
	if code != http.StatusUnprocessableEntity {
		t.Fatalf("reject without comment: got %d, want 422", code)
	}
	code, body := approve(env, steward, req3, "reject", "insufficient definition")
	if code != http.StatusOK || body["status"] != "rejected" {
		t.Fatalf("reject: got %d %v", code, body)
	}
}

func TestGlossary_StewardDomainScope(t *testing.T) {
	env := setupEnv(t, "development")
	cleanupGovernance(t, env.pool.Pool)
	t.Cleanup(func() { cleanupGovernance(t, env.pool.Pool) })

	// Create a term in processing domain using global engineer.
	engineer := env.login("engineer@lensadata.local")
	steward := env.login("steward@lensadata.local") // mining only

	code, created := createTerm(env, engineer, map[string]any{
		"name": "Test Processing Term", "definition": "term in processing", "domain": "processing",
	})
	if code != http.StatusCreated {
		t.Fatalf("create processing term: %d %v", code, created)
	}
	reqID := created["request_id"].(string)

	// steward@ (mining) cannot approve a processing-domain ticket -> 403.
	code, _ = approve(env, steward, reqID, "approve", "")
	if code != http.StatusForbidden {
		t.Fatalf("steward mining approving processing: got %d, want 403", code)
	}

	// steward@ cannot read the processing term (domain-scoped metadata:read) -> 403 on detail.
	rec := env.do(http.MethodGet, "/api/v1/glossary/terms/"+created["term_id"].(string), nil, steward, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("steward read processing term: got %d, want 403", rec.Code)
	}

	// norole cannot list glossary -> 403.
	norole := env.login("norole@lensadata.local")
	rec = env.do(http.MethodGet, "/api/v1/glossary/terms", nil, norole, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("norole glossary list: got %d, want 403", rec.Code)
	}
}

func TestClassification_PropagationPII(t *testing.T) {
	env := setupEnv(t, "development")
	cleanupGovernance(t, env.pool.Pool)
	t.Cleanup(func() { cleanupGovernance(t, env.pool.Pool) })

	// Ingest a small lineage: src -> mid -> dst (mining) with column edges.
	assets := []map[string]any{
		{
			"asset_key": "test.warehouse.raw.raw_orders", "platform": "test", "asset_type": "source", "domain_slug": "mining",
			"columns": []map[string]any{
				{"name": "email", "ordinal_position": 1, "data_type": "TEXT"},
				{"name": "order_id", "ordinal_position": 2, "data_type": "NUMBER"},
			},
		},
		{
			"asset_key": "test.warehouse.staging.stg_orders", "platform": "test", "asset_type": "model", "domain_slug": "mining",
			"columns": []map[string]any{
				{"name": "email", "ordinal_position": 1, "data_type": "TEXT"},
				{"name": "order_id", "ordinal_position": 2, "data_type": "NUMBER"},
			},
		},
		{
			"asset_key": "test.warehouse.mart.fct_orders", "platform": "test", "asset_type": "model", "domain_slug": "mining",
			"columns": []map[string]any{
				{"name": "email", "ordinal_position": 1, "data_type": "TEXT"},
				{"name": "order_id", "ordinal_position": 2, "data_type": "NUMBER"},
			},
		},
	}
	edges := []map[string]any{
		{"source_asset_key": "test.warehouse.raw.raw_orders", "target_asset_key": "test.warehouse.staging.stg_orders"},
		{"source_asset_key": "test.warehouse.staging.stg_orders", "target_asset_key": "test.warehouse.mart.fct_orders"},
	}
	colEdges := []map[string]any{
		{"source_asset_key": "test.warehouse.raw.raw_orders", "source_column": "email", "target_asset_key": "test.warehouse.staging.stg_orders", "target_column": "email", "transform": "SQL"},
		{"source_asset_key": "test.warehouse.staging.stg_orders", "source_column": "email", "target_asset_key": "test.warehouse.mart.fct_orders", "target_column": "email", "transform": "SQL"},
	}
	payload := dbtBatch("dbt-test-gov-pii", 0, 1, true, assets, edges)
	payload["metadata"].(map[string]any)["lensadata_dbt"].(map[string]any)["column_edges"] = colEdges
	if code, body := ingestDbt(env, payload); code != http.StatusAccepted {
		t.Fatalf("ingest: %d %v", code, body)
	}

	// Find asset ids.
	ctx := context.Background()
	var rawID, stgID, fctID string
	_ = env.pool.QueryRow(ctx, `SELECT id::text FROM catalog_assets WHERE asset_key = 'test.warehouse.raw.raw_orders'`).Scan(&rawID)
	_ = env.pool.QueryRow(ctx, `SELECT id::text FROM catalog_assets WHERE asset_key = 'test.warehouse.staging.stg_orders'`).Scan(&stgID)
	_ = env.pool.QueryRow(ctx, `SELECT id::text FROM catalog_assets WHERE asset_key = 'test.warehouse.mart.fct_orders'`).Scan(&fctID)

	engineer := env.login("engineer@lensadata.local")
	steward := env.login("steward@lensadata.local")
	owner := env.login("owner@lensadata.local")

	// Request PII classification on raw_orders.email column.
	rec := env.do(http.MethodPost, "/api/v1/catalog/assets/"+rawID+"/governance-requests", map[string]any{
		"action": "classification", "operation": "add", "column_name": "email", "classification_code": "pii",
	}, engineer, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("classification request: %d %s", rec.Code, rec.Body.String())
	}
	var reqBody map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &reqBody)
	reqID := reqBody["request_id"].(string)

	// Approve both steps.
	if code, _ := approve(env, steward, reqID, "approve", ""); code != http.StatusOK {
		t.Fatalf("step1: %d", code)
	}
	if code, _ := approve(env, owner, reqID, "approve", ""); code != http.StatusOK {
		t.Fatalf("step2: %d", code)
	}

	// Manual on raw email + propagated on stg and fct email columns.
	var manualCount, propCount int
	_ = env.pool.QueryRow(ctx, `
		SELECT count(*) FROM asset_classifications c JOIN classifications cl ON cl.id = c.classification_id
		WHERE c.asset_id = $1 AND c.column_name = 'email' AND c.source = 'manual' AND cl.code = 'pii'
	`, rawID).Scan(&manualCount)
	_ = env.pool.QueryRow(ctx, `
		SELECT count(DISTINCT c.asset_id) FROM asset_classifications c JOIN classifications cl ON cl.id = c.classification_id
		WHERE c.asset_id IN ($1, $2) AND c.column_name = 'email' AND c.source = 'propagated' AND cl.code = 'pii'
	`, stgID, fctID).Scan(&propCount)
	if manualCount != 1 || propCount != 2 {
		t.Fatalf("after approve: manual=%d propagated_dst=%d, want 1/2", manualCount, propCount)
	}

	// Idempotency: re-approving the same would insert nothing new. Also confirm no duplicate propagated rows.
	var propRows int
	_ = env.pool.QueryRow(ctx, `
		SELECT count(*) FROM asset_classifications c JOIN classifications cl ON cl.id = c.classification_id
		WHERE c.source = 'propagated' AND cl.code = 'pii' AND c.column_name = 'email'
	`).Scan(&propRows)
	if propRows != 2 {
		t.Fatalf("propagated rows = %d, want 2 (idempotent)", propRows)
	}

	// Manual should not be overwritten by propagation: add manual to fct.email first then verify propagated skipped.
	// Remove manual from raw? Instead create new chain check: set manual pii on fct email directly and re-run a classification on raw via another column path.
	// Directly test skip manual: insert manual pii on stg email, then trigger propagation from raw again through a new request on raw (same classification different column isn't needed).
	// Verify from detail API: raw shows manual, stg/fct show propagated.
	for _, tc := range []struct{ id string; wantSource string }{{rawID, "manual"}, {stgID, "propagated"}, {fctID, "propagated"}} {
		rec := env.do(http.MethodGet, "/api/v1/catalog/assets/"+tc.id, nil, engineer, nil)
		var detail struct {
			Classifications []struct {
				ColumnName         *string `json:"column_name"`
				ClassificationCode string  `json:"classification_code"`
				Source             string  `json:"source"`
			} `json:"classifications"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &detail)
		matched := false
		for _, c := range detail.Classifications {
			if c.ClassificationCode == "pii" && c.ColumnName != nil && *c.ColumnName == "email" {
				matched = true
				if c.Source != tc.wantSource {
					t.Errorf("asset %s email pii source = %q, want %q", tc.id, c.Source, tc.wantSource)
				}
			}
		}
		if !matched {
			t.Errorf("asset %s missing pii email classification", tc.id)
		}
	}

	// Manual on fct.email must survive; propagated insert skipped for that asset/column.
	_, err := env.pool.Exec(ctx, `
		INSERT INTO asset_classifications (asset_id, column_name, classification_id, source)
		SELECT $1, 'email', id, 'manual' FROM classifications WHERE code = 'pii'
		ON CONFLICT DO NOTHING
	`, fctID)
	if err != nil {
		t.Fatalf("insert manual: %v", err)
	}
	_, _ = env.pool.Exec(ctx, `DELETE FROM asset_classifications WHERE asset_id = $1 AND column_name = 'email' AND source = 'propagated'`, fctID)
	// Trigger propagation again by directly calling a fresh classification request on raw email (remove first? use a second classification restricted? simpler: call propagate via new request on order_id?).
	// Use a new column classification on raw (order_id) with pii? That propagates order_id only. To retest email skip,
	// approve another classification_change add pii email on raw (duplicate manual insert is idempotent) -> propagation should skip fct because manual exists.
	rec = env.do(http.MethodPost, "/api/v1/catalog/assets/"+rawID+"/governance-requests", map[string]any{
		"action": "classification", "operation": "add", "column_name": "email", "classification_code": "pii",
	}, engineer, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("second classification request: %d %s", rec.Code, rec.Body.String())
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &reqBody)
	reqID2 := reqBody["request_id"].(string)
	if code, _ := approve(env, steward, reqID2, "approve", ""); code != http.StatusOK {
		t.Fatalf("second step1: %d", code)
	}
	if code, _ := approve(env, owner, reqID2, "approve", ""); code != http.StatusOK {
		t.Fatalf("second step2: %d", code)
	}

	var fctProp int
	_ = env.pool.QueryRow(ctx, `
		SELECT count(*) FROM asset_classifications c JOIN classifications cl ON cl.id = c.classification_id
		WHERE c.asset_id = $1 AND c.column_name = 'email' AND cl.code = 'pii' AND c.source = 'propagated'
	`, fctID).Scan(&fctProp)
	if fctProp != 0 {
		t.Fatalf("fct and should not get propagated pii when manual exists (count=%d)", fctProp)
	}
}

func TestGovernance_Scorecard(t *testing.T) {
	env := setupEnv(t, "development")
	cleanupGovernance(t, env.pool.Pool)
	t.Cleanup(func() { cleanupGovernance(t, env.pool.Pool) })

	// Test assets: 2 mining, 1 processing.
	assets := []map[string]any{
		{"asset_key": "test.warehouse.mining.tbl_a", "platform": "test", "asset_type": "model", "domain_slug": "mining", "description": "has description"},
		{"asset_key": "test.warehouse.mining.tbl_b", "platform": "test", "asset_type": "model", "domain_slug": "mining", "description": ""},
		{"asset_key": "test.warehouse.processing.tbl_c", "platform": "test", "asset_type": "model", "domain_slug": "processing", "description": "proc"},
	}
	if code, body := ingestDbt(env, dbtBatch("dbt-test-gov-score", 0, 1, true, assets, nil)); code != http.StatusAccepted {
		t.Fatalf("ingest: %d %v", code, body)
	}
	ctx := context.Background()
	var tblA string
	_ = env.pool.QueryRow(ctx, `SELECT id::text FROM catalog_assets WHERE asset_key = 'test.warehouse.mining.tbl_a'`).Scan(&tblA)

	// Set governance values directly for deterministic scorecard.
	_, _ = env.pool.Exec(ctx, `UPDATE catalog_assets SET certification_status='verified', tier='tier_1', owner_user_id=(SELECT id FROM users WHERE email='owner@lensadata.local'), steward_user_id=(SELECT id FROM users WHERE email='steward@lensadata.local') WHERE asset_key='test.warehouse.mining.tbl_a'`)

	viewer := env.login("viewer@lensadata.local") // global reader
	rec := env.do(http.MethodGet, "/api/v1/governance/scorecard", nil, viewer, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("global scorecard: %d %s", rec.Code, rec.Body.String())
	}
	var global struct {
		AssetsTotal        int     `json:"assets_total"`
		WithDescriptionPct float64 `json:"with_description_pct"`
		WithOwnerPct       float64 `json:"with_owner_pct"`
		WithStewardPct     float64 `json:"with_steward_pct"`
		VerifiedPct        float64 `json:"verified_pct"`
		PiiAssetsCount     int     `json:"pii_assets_count"`
		ApprovedTermsCount int     `json:"approved_terms_count"`
		PendingApprovals    int    `json:"pending_approvals_count"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &global)
	if global.AssetsTotal < 3 {
		t.Fatalf("global assets_total = %d, want >= 3", global.AssetsTotal)
	}
	if global.WithOwnerPct <= 0 {
		t.Errorf("global with_owner_pct = %v, want > 0", global.WithOwnerPct)
	}

	// Domain filter: mining
	rec = env.do(http.MethodGet, "/api/v1/governance/scorecard?domain=mining", nil, viewer, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("mining scorecard: %d %s", rec.Code, rec.Body.String())
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &global)
	// Analytical check: mining has at least 2 test assets + fixture mining assets.
	if global.AssetsTotal < 2 {
		t.Fatalf("mining assets_total = %d, want >= 2", global.AssetsTotal)
	}

	// steward (mining) must not see processing: check pii count / assets for processing domain forbidden.
	steward := env.login("steward@lensadata.local")
	rec = env.do(http.MethodGet, "/api/v1/governance/scorecard?domain=processing", nil, steward, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("steward processing scorecard: got %d, want 403", rec.Code)
	}
	rec = env.do(http.MethodGet, "/api/v1/governance/scorecard", nil, steward, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("steward scorecard: %d", rec.Code)
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &global)
	// steward scope is mining only; processing test asset must not be counted.
	var miningCount int
	_ = env.pool.QueryRow(ctx, `SELECT count(*) FROM catalog_assets a JOIN domains d ON d.id=a.domain_id WHERE d.slug='mining'`).Scan(&miningCount)
	if global.AssetsTotal != miningCount {
		t.Errorf("steward scorecard assets_total = %d, want mining count %d", global.AssetsTotal, miningCount)
	}

	// norole -> 403.
	norole := env.login("norole@lensadata.local")
	rec = env.do(http.MethodGet, "/api/v1/governance/scorecard", nil, norole, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("norole scorecard: got %d, want 403", rec.Code)
	}
	_ = tblA
}

func TestFase3_ImpactAnalysis(t *testing.T) {
	env := setupEnv(t, "development")
	cleanupGovernance(t, env.pool.Pool)
	t.Cleanup(func() { cleanupGovernance(t, env.pool.Pool) })

	assets := []map[string]any{
		{"asset_key": "test.warehouse.raw.imp_raw", "platform": "test", "asset_type": "source", "domain_slug": "mining",
			"columns": []map[string]any{{"name": "email", "ordinal_position": 1}, {"name": "id", "ordinal_position": 2}}},
		{"asset_key": "test.warehouse.staging.imp_stg", "platform": "test", "asset_type": "model", "domain_slug": "mining",
			"columns": []map[string]any{{"name": "email", "ordinal_position": 1}, {"name": "id", "ordinal_position": 2}}},
		{"asset_key": "test.warehouse.mart.imp_mart", "platform": "test", "asset_type": "model", "domain_slug": "mining",
			"columns": []map[string]any{{"name": "email", "ordinal_position": 1}}},
		{"asset_key": "test.warehouse.processing.imp_proc", "platform": "test", "asset_type": "model", "domain_slug": "processing",
			"columns": []map[string]any{{"name": "email", "ordinal_position": 1}}},
	}
	edges := []map[string]any{
		{"source_asset_key": "test.warehouse.raw.imp_raw", "target_asset_key": "test.warehouse.staging.imp_stg"},
		{"source_asset_key": "test.warehouse.staging.imp_stg", "target_asset_key": "test.warehouse.mart.imp_mart"},
		{"source_asset_key": "test.warehouse.mart.imp_mart", "target_asset_key": "test.warehouse.processing.imp_proc"},
	}
	colEdges := []map[string]any{
		{"source_asset_key": "test.warehouse.raw.imp_raw", "source_column": "email", "target_asset_key": "test.warehouse.staging.imp_stg", "target_column": "email", "transform": "Direct"},
		{"source_asset_key": "test.warehouse.staging.imp_stg", "source_column": "email", "target_asset_key": "test.warehouse.mart.imp_mart", "target_column": "email", "transform": "Direct"},
		{"source_asset_key": "test.warehouse.mart.imp_mart", "source_column": "email", "target_asset_key": "test.warehouse.processing.imp_proc", "target_column": "email", "transform": "Direct"},
	}
	payload := dbtBatch("dbt-test-f3-impact", 0, 1, true, assets, edges)
	payload["metadata"].(map[string]any)["lensadata_dbt"].(map[string]any)["column_edges"] = colEdges
	if code, body := ingestDbt(env, payload); code != http.StatusAccepted {
		t.Fatalf("ingest: %d %v", code, body)
	}
	ctx := context.Background()
	var rawID string
	_ = env.pool.QueryRow(ctx, `SELECT id::text FROM catalog_assets WHERE asset_key='test.warehouse.raw.imp_raw'`).Scan(&rawID)

	viewer := env.login("viewer@lensadata.local")
	rec := env.do(http.MethodGet, "/api/v1/catalog/assets/"+rawID+"/impact?depth=5", nil, viewer, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("impact: %d %s", rec.Code, rec.Body.String())
	}
	var res struct {
		TotalDownstream int `json:"total_downstream_assets"`
		ByDomain []struct{ DomainSlug string `json:"domain_slug"`; Count int `json:"count"` } `json:"by_domain"`
		ByType []struct{ AssetType string `json:"asset_type"`; Count int `json:"count"` } `json:"by_asset_type"`
		Impacted []struct{ AssetKey string `json:"asset_key"`; Level int `json:"level"`; MatchedColumns []string `json:"matched_columns"` } `json:"impacted_assets"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	if res.TotalDownstream != 3 {
		t.Fatalf("total_downstream_assets = %d, want 3", res.TotalDownstream)
	}
	// Column-level impact for email
	rec = env.do(http.MethodGet, "/api/v1/catalog/assets/"+rawID+"/impact?depth=5&column=email", nil, viewer, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("column impact: %d", rec.Code)
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	if res.TotalDownstream != 3 {
		t.Fatalf("column impact total = %d, want 3", res.TotalDownstream)
	}
	foundCol := false
	for _, a := range res.Impacted {
		if a.AssetKey == "test.warehouse.mart.imp_mart" && len(a.MatchedColumns) == 1 && a.MatchedColumns[0] == "email" {
			foundCol = true
		}
	}
	if !foundCol {
		t.Fatalf("mart asset missing matched_columns email: %+v", res.Impacted)
	}

	// Domain scoping: steward (mining) must not see processing impact asset.
	steward := env.login("steward@lensadata.local")
	rec = env.do(http.MethodGet, "/api/v1/catalog/assets/"+rawID+"/impact?depth=5", nil, steward, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("steward impact: %d %s", rec.Code, rec.Body.String())
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	for _, a := range res.Impacted {
		if a.AssetKey == "test.warehouse.processing.imp_proc" {
			t.Fatalf("steward (mining) should not see processing asset in impact")
		}
	}
	// norole -> 403
	norole := env.login("norole@lensadata.local")
	rec = env.do(http.MethodGet, "/api/v1/catalog/assets/"+rawID+"/impact", nil, norole, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("norole impact: %d, want 403", rec.Code)
	}
}

func TestFase3_InlineEditsDirectAndApproval(t *testing.T) {
	env := setupEnv(t, "development")
	cleanupGovernance(t, env.pool.Pool)
	t.Cleanup(func() { cleanupGovernance(t, env.pool.Pool) })

	assets := []map[string]any{
		{"asset_key": "test.warehouse.mart.edit_asset", "platform": "test", "asset_type": "model", "domain_slug": "mining", "description": "old desc",
			"columns": []map[string]any{{"name": "col_a", "ordinal_position": 1, "description": "old col desc"}}},
	}
	if code, body := ingestDbt(env, dbtBatch("dbt-test-f3-edit", 0, 1, true, assets, nil)); code != http.StatusAccepted {
		t.Fatalf("ingest: %d %v", code, body)
	}
	ctx := context.Background()
	var assetID string
	var editVersion int
	_ = env.pool.QueryRow(ctx, `SELECT id::text, edit_version FROM catalog_assets WHERE asset_key='test.warehouse.mart.edit_asset'`).Scan(&assetID, &editVersion)

	admin := env.login("admin@lensadata.local")
	engineer := env.login("engineer@lensadata.local")
	steward := env.login("steward@lensadata.local")
	owner := env.login("owner@lensadata.local")
	viewer := env.login("viewer@lensadata.local")
	norole := env.login("norole@lensadata.local")

	// viewer / norole -> 403
	for _, c := range [][]*http.Cookie{viewer, norole} {
		rec := env.do(http.MethodPost, "/api/v1/catalog/assets/"+assetID+"/edits", map[string]any{"base_edit_version": editVersion, "description": "x"}, c, nil)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("viewer/norole edits: got %d, want 403", rec.Code)
		}
	}

	// admin direct save -> applied
	rec := env.do(http.MethodPost, "/api/v1/catalog/assets/"+assetID+"/edits", map[string]any{
		"base_edit_version": editVersion,
		"description":       "admin desc",
		"tags":              []string{"t1", "t2"},
		"tier":              "tier_1",
		"certification_status": "verified",
		"columns":           []map[string]any{{"name": "col_a", "description": "new col desc", "tags": []string{"ct"}}},
		"reason":            "direct test",
	}, admin, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin edit: %d %s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if body["mode"] != "applied" {
		t.Fatalf("admin mode = %v, want applied", body["mode"])
	}
	var count int
	_ = env.pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action='asset.direct_edit' AND resource_id=$1`, assetID).Scan(&count)
	if count != 1 {
		t.Fatalf("direct edit audit count = %d, want 1", count)
	}
	var dbDesc, dbColDesc, dbCert string
	_ = env.pool.QueryRow(ctx, `SELECT a.description, c.description, a.certification_status FROM catalog_assets a JOIN catalog_columns c ON c.asset_id=a.id WHERE a.id=$1 AND c.name='col_a'`, assetID).Scan(&dbDesc, &dbColDesc, &dbCert)
	if dbDesc != "admin desc" || dbColDesc != "new col desc" || dbCert != "verified" {
		t.Fatalf("after direct edit: desc=%q col=%q cert=%q", dbDesc, dbColDesc, dbCert)
	}

	// Stale edit_version -> 409
	rec = env.do(http.MethodPost, "/api/v1/catalog/assets/"+assetID+"/edits", map[string]any{
		"base_edit_version": editVersion, "description": "stale edit",
	}, admin, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("stale edit_version: got %d, want 409", rec.Code)
	}

	// engineer -> pending_approval ticket; approve steward -> owner -> applied.
	var curVersion int
	_ = env.pool.QueryRow(ctx, `SELECT edit_version FROM catalog_assets WHERE id=$1`, assetID).Scan(&curVersion)
	rec = env.do(http.MethodPost, "/api/v1/catalog/assets/"+assetID+"/edits", map[string]any{
		"base_edit_version": curVersion, "description": "engineer desc", "tier": "tier_2",
	}, engineer, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("engineer edit: %d %s", rec.Code, rec.Body.String())
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if body["mode"] != "pending_approval" {
		t.Fatalf("engineer mode = %v, want pending_approval", body["mode"])
	}
	if body["status"] != "pending_owner" {
		t.Fatalf("engineer ticket status = %v, want pending_owner (step 1 skipped)", body["status"])
	}
	reqID := body["approval_request_id"].(string)

	// Approval detail must expose the target asset (name + asset_key).
	rec = env.do(http.MethodGet, "/api/v1/approvals/"+reqID, nil, owner, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("approval detail: %d %s", rec.Code, rec.Body.String())
	}
	var detail struct {
		Target struct {
			TargetType string `json:"target_type"`
			TargetName string `json:"target_name"`
			AssetKey   string `json:"asset_key"`
		} `json:"target"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &detail)
	if detail.Target.TargetType != "catalog_asset" || detail.Target.AssetKey != "test.warehouse.mart.edit_asset" || detail.Target.TargetName != "edit_asset" {
		t.Fatalf("approval target = %+v", detail.Target)
	}
	// owner (domain-scoped metadata:read) can read the target asset detail.
	rec = env.do(http.MethodGet, "/api/v1/catalog/assets/"+assetID, nil, owner, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("owner asset detail: %d, want 200", rec.Code)
	}

	// steward cannot decide the owner-only step (403); owner approves directly.
	if code, _ := approve(env, steward, reqID, "approve", ""); code != http.StatusForbidden {
		t.Fatalf("steward owner-step approve: got %d, want 403", code)
	}
	if code, _ := approve(env, owner, reqID, "approve", ""); code != http.StatusOK {
		t.Fatalf("owner approve step: %d", code)
	}
	_ = env.pool.QueryRow(ctx, `SELECT description, tier FROM catalog_assets WHERE id=$1`, assetID).Scan(&dbDesc, &dbCert)
	var tier string
	_ = env.pool.QueryRow(ctx, `SELECT COALESCE(tier,'') FROM catalog_assets WHERE id=$1`, assetID).Scan(&tier)
	if dbDesc != "engineer desc" || tier != "tier_2" {
		t.Fatalf("after approval: desc=%q tier=%q", dbDesc, tier)
	}

	// data_owner in the same domain saves directly (mode applied).
	_ = env.pool.QueryRow(ctx, `SELECT edit_version FROM catalog_assets WHERE id=$1`, assetID).Scan(&curVersion)
	rec = env.do(http.MethodPost, "/api/v1/catalog/assets/"+assetID+"/edits", map[string]any{
		"base_edit_version": curVersion, "description": "owner desc",
	}, owner, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("owner direct edit: %d %s", rec.Code, rec.Body.String())
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if body["mode"] != "applied" {
		t.Fatalf("owner mode = %v, want applied", body["mode"])
	}

	// data_steward edit -> pending_owner (step 1 skipped), approved by owner.
	_ = env.pool.QueryRow(ctx, `SELECT edit_version FROM catalog_assets WHERE id=$1`, assetID).Scan(&curVersion)
	rec = env.do(http.MethodPost, "/api/v1/catalog/assets/"+assetID+"/edits", map[string]any{
		"base_edit_version": curVersion, "description": "steward desc",
	}, steward, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("steward edit: %d %s", rec.Code, rec.Body.String())
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if body["mode"] != "pending_approval" || body["status"] != "pending_owner" {
		t.Fatalf("steward ticket = %v", body)
	}
	if code, _ := approve(env, owner, body["approval_request_id"].(string), "approve", ""); code != http.StatusOK {
		t.Fatalf("owner approve steward ticket: %d", code)
	}
	_ = env.pool.QueryRow(ctx, `SELECT description FROM catalog_assets WHERE id=$1`, assetID).Scan(&dbDesc)
	if dbDesc != "steward desc" {
		t.Fatalf("after steward approval: desc=%q", dbDesc)
	}

	// data_owner in a different domain (or no domain binding) must not edit a mining asset.
	// (custodian is global metadata:write -> pending_owner allowed.)
	custodian := env.login("custodian@lensadata.local")
	_ = env.pool.QueryRow(ctx, `SELECT edit_version FROM catalog_assets WHERE id=$1`, assetID).Scan(&curVersion)
	rec = env.do(http.MethodPost, "/api/v1/catalog/assets/"+assetID+"/edits", map[string]any{
		"base_edit_version": curVersion, "description": "custodian desc",
	}, custodian, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("custodian edit: %d %s", rec.Code, rec.Body.String())
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if body["status"] != "pending_owner" {
		t.Fatalf("custodian ticket status = %v, want pending_owner", body["status"])
	}
}

func TestFase3_QualityEndpoints(t *testing.T) {
	env := setupEnv(t, "development")
	cleanupGovernance(t, env.pool.Pool)
	t.Cleanup(func() { cleanupGovernance(t, env.pool.Pool) })

	assets := []map[string]any{
		{"asset_key": "test.warehouse.mining.qual_a", "platform": "test", "asset_type": "model", "domain_slug": "mining",
			"columns": []map[string]any{{"name": "id", "ordinal_position": 1}}},
		{"asset_key": "test.warehouse.processing.qual_b", "platform": "test", "asset_type": "model", "domain_slug": "processing",
			"columns": []map[string]any{{"name": "id", "ordinal_position": 1}}},
	}
	payload := dbtBatch("dbt-test-f3-quality", 0, 1, true, assets, nil)
	payload["metadata"].(map[string]any)["lensadata_dbt"].(map[string]any)["quality_assertions"] = []map[string]any{
		{"asset_key": "test.warehouse.mining.qual_a", "column_name": "id", "assertion_type": "unique", "name": "unique_id", "status": "pass", "config": map[string]any{"dbt_unique_id": "test.a"}},
		{"asset_key": "test.warehouse.processing.qual_b", "column_name": "id", "assertion_type": "not_null", "name": "not_null_id", "status": "fail", "config": map[string]any{"dbt_unique_id": "test.b"}},
	}
	if code, body := ingestDbt(env, payload); code != http.StatusAccepted {
		t.Fatalf("ingest quality: %d %v", code, body)
	}
	ctx := context.Background()
	var miningAsset string
	_ = env.pool.QueryRow(ctx, `SELECT id::text FROM catalog_assets WHERE asset_key='test.warehouse.mining.qual_a'`).Scan(&miningAsset)

	viewer := env.login("viewer@lensadata.local")
	rec := env.do(http.MethodGet, "/api/v1/quality/assertions", nil, viewer, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("quality list: %d %s", rec.Code, rec.Body.String())
	}
	var list struct {
		Assertions []struct{ AssetKey string `json:"asset_key"`; Status string `json:"status"` } `json:"assertions"`
		Total int `json:"total"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	if list.Total < 2 {
		t.Fatalf("quality total = %d, want >= 2", list.Total)
	}
	var sum struct{ Total, Pass, Fail, Warn, Unknown int; PassRate float64 `json:"pass_rate_pct"` }
	rec = env.do(http.MethodGet, "/api/v1/quality/summary", nil, viewer, nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &sum)
	if sum.Total < 2 || sum.PassRate <= 0 || sum.PassRate > 100 {
		t.Fatalf("summary = %+v", sum)
	}

	// steward (mining) only sees mining assertion.
	steward := env.login("steward@lensadata.local")
	rec = env.do(http.MethodGet, "/api/v1/quality/assertions", nil, steward, nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	for _, a := range list.Assertions {
		if a.AssetKey == "test.warehouse.processing.qual_b" {
			t.Fatalf("steward should not see processing assertion")
		}
	}
	// norole -> 403
	norole := env.login("norole@lensadata.local")
	rec = env.do(http.MethodGet, "/api/v1/quality/assertions", nil, norole, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("norole quality: %d, want 403", rec.Code)
	}
	// POST assertion: viewer 403, engineer allowed.
	rec = env.do(http.MethodPost, "/api/v1/quality/assertions", map[string]any{
		"asset_id": miningAsset, "column_name": "id", "assertion_type": "freshness", "name": "fresh_id", "status": "pass",
	}, viewer, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("viewer create assertion: %d, want 403", rec.Code)
	}
	engineer := env.login("engineer@lensadata.local")
	rec = env.do(http.MethodPost, "/api/v1/quality/assertions", map[string]any{
		"asset_id": miningAsset, "column_name": "id", "assertion_type": "freshness", "name": "fresh_id", "status": "pass",
	}, engineer, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("engineer create assertion: %d %s", rec.Code, rec.Body.String())
	}
}

func TestFase3_PiiReconciliationOnIngestAndRemoval(t *testing.T) {
	env := setupEnv(t, "development")
	cleanupGovernance(t, env.pool.Pool)
	t.Cleanup(func() { cleanupGovernance(t, env.pool.Pool) })

	// Batch 1: raw -> stg with column edge email.
	assets1 := []map[string]any{
		{"asset_key": "test.warehouse.raw.rec_raw", "platform": "test", "asset_type": "source", "domain_slug": "mining",
			"columns": []map[string]any{{"name": "email", "ordinal_position": 1}}},
		{"asset_key": "test.warehouse.staging.rec_stg", "platform": "test", "asset_type": "model", "domain_slug": "mining",
			"columns": []map[string]any{{"name": "email", "ordinal_position": 1}}},
	}
	edges1 := []map[string]any{
		{"source_asset_key": "test.warehouse.raw.rec_raw", "target_asset_key": "test.warehouse.staging.rec_stg"},
	}
	cols1 := []map[string]any{
		{"source_asset_key": "test.warehouse.raw.rec_raw", "source_column": "email", "target_asset_key": "test.warehouse.staging.rec_stg", "target_column": "email", "transform": "Direct"},
	}
	p1 := dbtBatch("dbt-test-f3-rec-1", 0, 1, true, assets1, edges1)
	p1["metadata"].(map[string]any)["lensadata_dbt"].(map[string]any)["column_edges"] = cols1
	if code, body := ingestDbt(env, p1); code != http.StatusAccepted {
		t.Fatalf("ingest1: %d %v", code, body)
	}
	ctx := context.Background()
	var rawID, stgID, martID string
	_ = env.pool.QueryRow(ctx, `SELECT id::text FROM catalog_assets WHERE asset_key='test.warehouse.raw.rec_raw'`).Scan(&rawID)
	_ = env.pool.QueryRow(ctx, `SELECT id::text FROM catalog_assets WHERE asset_key='test.warehouse.staging.rec_stg'`).Scan(&stgID)

	// admin adds manual PII on raw.email -> propagates to stg.email.
	var ver int
	_ = env.pool.QueryRow(ctx, `SELECT edit_version FROM catalog_assets WHERE id=$1`, rawID).Scan(&ver)
	admin := env.login("admin@lensadata.local")
	rec := env.do(http.MethodPost, "/api/v1/catalog/assets/"+rawID+"/edits", map[string]any{
		"base_edit_version": ver,
		"classifications_add": []map[string]any{{"code": "pii", "column_name": "email"}},
	}, admin, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("add manual pii: %d %s", rec.Code, rec.Body.String())
	}
	var stgProp int
	_ = env.pool.QueryRow(ctx, `SELECT count(*) FROM asset_classifications c JOIN classifications cl ON cl.id=c.classification_id WHERE c.asset_id=$1 AND c.column_name='email' AND c.source='propagated' AND cl.code='pii'`, stgID).Scan(&stgProp)
	if stgProp != 1 {
		t.Fatalf("stg propagated pii after manual add = %d, want 1", stgProp)
	}

	// Batch 2: new downstream asset mart with new column edge stg.email -> mart.email.
	// Reconcile must propagate pii to the new mart.email automatically.
	assets2 := []map[string]any{
		{"asset_key": "test.warehouse.mart.rec_mart", "platform": "test", "asset_type": "model", "domain_slug": "mining",
			"columns": []map[string]any{{"name": "email", "ordinal_position": 1}}},
	}
	edges2 := []map[string]any{
		{"source_asset_key": "test.warehouse.staging.rec_stg", "target_asset_key": "test.warehouse.mart.rec_mart"},
	}
	cols2 := []map[string]any{
		{"source_asset_key": "test.warehouse.staging.rec_stg", "source_column": "email", "target_asset_key": "test.warehouse.mart.rec_mart", "target_column": "email", "transform": "Direct"},
	}
	p2 := dbtBatch("dbt-test-f3-rec-2", 0, 1, true, assets2, edges2)
	p2["metadata"].(map[string]any)["lensadata_dbt"].(map[string]any)["column_edges"] = cols2
	if code, body := ingestDbt(env, p2); code != http.StatusAccepted {
		t.Fatalf("ingest2: %d %v", code, body)
	}
	_ = env.pool.QueryRow(ctx, `SELECT id::text FROM catalog_assets WHERE asset_key='test.warehouse.mart.rec_mart'`).Scan(&martID)
	var martProp int
	_ = env.pool.QueryRow(ctx, `SELECT count(*) FROM asset_classifications c JOIN classifications cl ON cl.id=c.classification_id WHERE c.asset_id=$1 AND c.column_name='email' AND c.source='propagated' AND cl.code='pii'`, martID).Scan(&martProp)
	if martProp != 1 {
		t.Fatalf("mart propagated pii after new lineage = %d, want 1", martProp)
	}
	// audit log for propagation exists
	var propAudit int
	_ = env.pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action='classification.propagated' AND resource_id=$1`, martID).Scan(&propAudit)
	if propAudit < 1 {
		t.Fatalf("expected classification.propagated audit for mart")
	}

	// Remove manual PII on raw.email -> propagated rows on stg and mart must be cleaned.
	_ = env.pool.QueryRow(ctx, `SELECT edit_version FROM catalog_assets WHERE id=$1`, rawID).Scan(&ver)
	rec = env.do(http.MethodPost, "/api/v1/catalog/assets/"+rawID+"/edits", map[string]any{
		"base_edit_version":   ver,
		"classifications_remove": []map[string]any{{"code": "pii", "column_name": "email"}},
	}, admin, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("remove manual pii: %d %s", rec.Code, rec.Body.String())
	}
	var remainingStg, remainingMart int
	_ = env.pool.QueryRow(ctx, `SELECT count(*) FROM asset_classifications c JOIN classifications cl ON cl.id=c.classification_id WHERE c.asset_id=$1 AND c.column_name='email' AND c.source='propagated' AND cl.code='pii'`, stgID).Scan(&remainingStg)
	_ = env.pool.QueryRow(ctx, `SELECT count(*) FROM asset_classifications c JOIN classifications cl ON cl.id=c.classification_id WHERE c.asset_id=$1 AND c.column_name='email' AND c.source='propagated' AND cl.code='pii'`, martID).Scan(&remainingMart)
	if remainingStg != 0 || remainingMart != 0 {
		t.Fatalf("after manual removal: stg propagated=%d mart propagated=%d, want 0/0", remainingStg, remainingMart)
	}
	var removedAudit int
	_ = env.pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action='classification.propagation_removed' AND resource_id IN ($1, $2)`, stgID, martID).Scan(&removedAudit)
	if removedAudit < 2 {
		t.Fatalf("expected propagation_removed audit logs for stg & mart, got %d", removedAudit)
	}
}

func TestFase35_AssetProfileEndpoint(t *testing.T) {
	env := setupEnv(t, "development")
	cleanupGovernance(t, env.pool.Pool)
	t.Cleanup(func() { cleanupGovernance(t, env.pool.Pool) })

	assets := []map[string]any{
		{"asset_key": "test.warehouse.mart.prof_asset", "platform": "test", "asset_type": "model", "domain_slug": "mining", "description": "profile test"},
	}
	if code, body := ingestDbt(env, dbtBatch("dbt-test-f35-profile", 0, 1, true, assets, nil)); code != http.StatusAccepted {
		t.Fatalf("ingest: %d %v", code, body)
	}
	ctx := context.Background()
	var assetID string
	_ = env.pool.QueryRow(ctx, `SELECT id::text FROM catalog_assets WHERE asset_key='test.warehouse.mart.prof_asset'`).Scan(&assetID)

	viewer := env.login("viewer@lensadata.local")
	rec := env.do(http.MethodGet, "/api/v1/catalog/assets/"+assetID+"/profile", nil, viewer, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("profile (empty): %d %s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if body["has_profile"] != false {
		t.Fatalf("empty profile has_profile = %v, want false", body["has_profile"])
	}

	// Insert a profile row and verify it is returned.
	_, err := env.pool.Exec(ctx, `INSERT INTO asset_profiles (asset_id, row_count, size_bytes, column_stats) VALUES ($1, 1234, 5678, '{"col_a":{"nulls":0}}'::jsonb)`, assetID)
	if err != nil {
		t.Fatalf("insert profile: %v", err)
	}
	rec = env.do(http.MethodGet, "/api/v1/catalog/assets/"+assetID+"/profile", nil, viewer, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("profile: %d", rec.Code)
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if body["has_profile"] != true || body["row_count"].(float64) != 1234 || body["size_bytes"].(float64) != 5678 {
		t.Fatalf("profile body = %v", body)
	}
	// norole -> 403
	norole := env.login("norole@lensadata.local")
	rec = env.do(http.MethodGet, "/api/v1/catalog/assets/"+assetID+"/profile", nil, norole, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("norole profile: %d, want 403", rec.Code)
	}
}
