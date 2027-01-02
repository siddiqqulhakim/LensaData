package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"lensadata/backend/internal/catalog"
)

func TestPiiGapDetection_LifecycleAndRBAC(t *testing.T) {
	env := setupEnv(t, "development")
	admin := env.login("admin@lensadata.local")
	steward := env.login("steward@lensadata.local") // scoped to mining domain only
	ctx := context.Background()

	prefix := "piigap-test-"
	t.Cleanup(func() {
		_, _ = env.pool.Exec(context.Background(), `DELETE FROM catalog_assets WHERE asset_key LIKE $1`, prefix+"%")
	})

	var miningDomID, opsDomID string
	if err := env.pool.QueryRow(ctx, `SELECT id::text FROM domains WHERE slug = 'mining'`).Scan(&miningDomID); err != nil {
		t.Fatalf("lookup mining domain: %v", err)
	}
	if err := env.pool.QueryRow(ctx, `SELECT id::text FROM domains WHERE slug = 'ops'`).Scan(&opsDomID); err != nil {
		t.Fatalf("lookup ops domain: %v", err)
	}

	// Create upstream table (mining) and downstream Snowflake table (ops) connected by column lineage.
	var upID, downID string
	if err := env.pool.QueryRow(ctx, `
		INSERT INTO catalog_assets (asset_key, platform, service_name, database_name, schema_name, name, asset_type, domain_id)
		VALUES ($1, 'snowflake', 'sf_gap', 'db', 'raw', 'src_customers', 'table', $2::uuid)
		RETURNING id::text`, prefix+"sf_gap.db.raw.src_customers", miningDomID).Scan(&upID); err != nil {
		t.Fatalf("insert upstream asset: %v", err)
	}
	if err := env.pool.QueryRow(ctx, `
		INSERT INTO catalog_assets (asset_key, platform, service_name, database_name, schema_name, name, asset_type, domain_id)
		VALUES ($1, 'snowflake', 'sf_gap', 'db', 'mart', 'dim_customers', 'table', $2::uuid)
		RETURNING id::text`, prefix+"sf_gap.db.mart.dim_customers", opsDomID).Scan(&downID); err != nil {
		t.Fatalf("insert downstream asset: %v", err)
	}
	if _, err := env.pool.Exec(ctx, `
		INSERT INTO catalog_columns (asset_id, name, data_type, ordinal_position) VALUES
		($1::uuid, 'email', 'VARCHAR', 1),
		($2::uuid, 'customer_email', 'VARCHAR', 1)`, upID, downID); err != nil {
		t.Fatalf("insert columns: %v", err)
	}
	if _, err := env.pool.Exec(ctx, `
		INSERT INTO lineage_edges (source_asset_id, target_asset_id, edge_source)
		VALUES ($1::uuid, $2::uuid, 'snowflake_ddl')`, upID, downID); err != nil {
		t.Fatalf("insert table edge: %v", err)
	}
	if _, err := env.pool.Exec(ctx, `
		INSERT INTO lineage_column_edges (from_asset_id, from_column, to_asset_id, to_column, edge_source, transform)
		VALUES ($1::uuid, 'email', $2::uuid, 'customer_email', 'snowflake_ddl', 'Direct')`, upID, downID); err != nil {
		t.Fatalf("insert column edge: %v", err)
	}

	// 1. Tag upstream column as PII -> propagates downstream -> opens PII gap on unmasked downstream Snowflake column.
	editRec := env.do(http.MethodPost, "/api/v1/catalog/assets/"+upID+"/edits", map[string]any{
		"base_edit_version":   1,
		"classifications_add": []map[string]any{{"code": "pii", "column_name": "email"}},
		"reason":              "Mark customer email as PII",
	}, admin, nil)
	if editRec.Code != http.StatusOK {
		t.Fatalf("apply upstream PII edit = %d %s", editRec.Code, editRec.Body.String())
	}

	// Admin sees both mining and ops gaps; steward (mining-only) sees ONLY mining gap (RBAC isolation).
	adminGapsRec := env.do(http.MethodGet, "/api/v1/governance/pii-gaps?q=dim_customers&status=open", nil, admin, nil)
	if adminGapsRec.Code != http.StatusOK {
		t.Fatalf("admin GET /governance/pii-gaps = %d %s", adminGapsRec.Code, adminGapsRec.Body.String())
	}
	var adminGaps struct {
		Items []struct {
			ID                   string  `json:"id"`
			AssetID              string  `json:"asset_id"`
			ColumnName           string  `json:"column_name"`
			ClassificationSource string  `json:"classification_source"`
			SourceAssetID        *string `json:"source_asset_id"`
			Status               string  `json:"status"`
		} `json:"items"`
		Total int `json:"total"`
	}
	_ = json.Unmarshal(adminGapsRec.Body.Bytes(), &adminGaps)
	if adminGaps.Total != 1 || len(adminGaps.Items) != 1 {
		t.Fatalf("expected 1 open propagated gap on dim_customers, got %d (%s)", adminGaps.Total, adminGapsRec.Body.String())
	}
	gap := adminGaps.Items[0]
	if gap.ClassificationSource != "propagated" || gap.SourceAssetID == nil || *gap.SourceAssetID != upID {
		t.Fatalf("unexpected gap origin: source=%s source_asset_id=%v want propagated from %s", gap.ClassificationSource, gap.SourceAssetID, upID)
	}

	// Steward scoped to mining cannot see ops gap.
	stewardGapsRec := env.do(http.MethodGet, "/api/v1/governance/pii-gaps?q=dim_customers&status=open", nil, steward, nil)
	if stewardGapsRec.Code != http.StatusOK {
		t.Fatalf("steward GET /governance/pii-gaps = %d", stewardGapsRec.Code)
	}
	var stewardGaps struct{ Total int `json:"total"` }
	_ = json.Unmarshal(stewardGapsRec.Body.Bytes(), &stewardGaps)
	if stewardGaps.Total != 0 {
		t.Fatalf("steward (mining-only) saw %d ops gaps, want 0", stewardGaps.Total)
	}

	// 2. Waive with an already-expired waived_until -> next reconciliation automatically re-opens it.
	past := time.Now().UTC().Add(-2 * time.Hour).Format(time.RFC3339)
	waiveRec := env.do(http.MethodPost, "/api/v1/governance/pii-gaps/"+gap.ID+"/action", map[string]any{
		"action":       "waive",
		"reason":       "Temporary exception during rollout",
		"waived_until": past,
	}, admin, nil)
	if waiveRec.Code != http.StatusOK {
		t.Fatalf("waive gap = %d %s", waiveRec.Code, waiveRec.Body.String())
	}
	scanRec := env.do(http.MethodPost, "/api/v1/governance/pii-gaps/scan", nil, admin, nil)
	if scanRec.Code != http.StatusOK {
		t.Fatalf("scan gaps = %d %s", scanRec.Code, scanRec.Body.String())
	}
	var statusAfterExpire string
	_ = env.pool.QueryRow(ctx, `SELECT status FROM pii_policy_gaps WHERE id = $1::uuid`, gap.ID).Scan(&statusAfterExpire)
	if statusAfterExpire != "open" {
		t.Fatalf("expired waiver status = %q, want open", statusAfterExpire)
	}

	// 3. Apply active Snowflake masking policy on downstream column -> reconciliation resolves gap automatically.
	if _, err := env.pool.Exec(ctx, `
		INSERT INTO asset_policies (asset_id, policy_name, policy_db, policy_schema, policy_fqn, policy_kind, ref_column_name, policy_status, source)
		VALUES ($1::uuid, 'MASK_EMAIL', 'DB', 'SEC', 'db.sec.mask_email', 'MASKING_POLICY', 'customer_email', 'ACTIVE', 'snowflake')`, downID); err != nil {
		t.Fatalf("insert masking policy: %v", err)
	}
	tx, err := env.pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	reconcileRes, rerr := catalog.ReconcilePiiPolicyGaps(ctx, tx, nil)
	if rerr != nil {
		_ = tx.Rollback(ctx)
		t.Fatalf("reconcile after masking policy: %v", rerr)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit reconcile: %v", err)
	}
	if reconcileRes.Resolved < 1 {
		t.Fatalf("expected >=1 resolved gap after masking policy, got %+v", reconcileRes)
	}
	var finalStatus string
	_ = env.pool.QueryRow(ctx, `SELECT status FROM pii_policy_gaps WHERE id = $1::uuid`, gap.ID).Scan(&finalStatus)
	if finalStatus != "resolved" {
		t.Fatalf("final status after masking policy = %q, want resolved", finalStatus)
	}
}
