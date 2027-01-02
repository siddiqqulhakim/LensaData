package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"lensadata/backend/internal/jobs"
)

func makeUnitVec384(a, b, c float32) string {
	vec := make([]float32, 384)
	vec[0] = a
	vec[1] = b
	vec[2] = c
	return jobs.FormatVectorLiteral(vec)
}

func TestVectorSearch_SimilarDuplicatesSuggestionsAndRBAC(t *testing.T) {
	env := setupEnv(t, "development")
	admin := env.login("admin@lensadata.local")
	steward := env.login("steward@lensadata.local") // scoped to mining domain only
	ctx := context.Background()

	prefix := "vec-test-"
	t.Cleanup(func() {
		_, _ = env.pool.Exec(context.Background(), `DELETE FROM catalog_assets WHERE asset_key LIKE $1`, prefix+"%")
		_, _ = env.pool.Exec(context.Background(), `DELETE FROM business_glossary_terms WHERE slug LIKE $1`, prefix+"%")
		_, _ = env.pool.Exec(context.Background(), `DELETE FROM tags WHERE slug LIKE $1`, prefix+"%")
	})

	var miningDomID, opsDomID string
	if err := env.pool.QueryRow(ctx, `SELECT id::text FROM domains WHERE slug = 'mining'`).Scan(&miningDomID); err != nil {
		t.Fatalf("lookup mining domain: %v", err)
	}
	if err := env.pool.QueryRow(ctx, `SELECT id::text FROM domains WHERE slug = 'ops'`).Scan(&opsDomID); err != nil {
		t.Fatalf("lookup ops domain: %v", err)
	}

	vecRevenue := makeUnitVec384(0.99, 0.141, 0)
	vecRevenueNear := makeUnitVec384(0.985, 0.172, 0) // cosine sim ~0.999 with vecRevenue
	vecOther := makeUnitVec384(0, 0, 1)

	var aMining1, aMining2, aOpsDup string
	if err := env.pool.QueryRow(ctx, `
		INSERT INTO catalog_assets (asset_key, platform, service_name, database_name, schema_name, name, asset_type, domain_id, embedding, embedding_text_hash, embedded_at)
		VALUES ($1, 'snowflake', 'sf_vec', 'db', 'mart', 'fct_branch_revenue', 'table', $2::uuid, $3::vector, 'h1', now())
		RETURNING id::text`, prefix+"sf_vec.db.mart.fct_branch_revenue", miningDomID, vecRevenue).Scan(&aMining1); err != nil {
		t.Fatalf("insert aMining1: %v", err)
	}
	if err := env.pool.QueryRow(ctx, `
		INSERT INTO catalog_assets (asset_key, platform, service_name, database_name, schema_name, name, asset_type, domain_id, embedding, embedding_text_hash, embedded_at)
		VALUES ($1, 'snowflake', 'sf_vec', 'db', 'mart', 'fct_branch_revenue_copy', 'table', $2::uuid, $3::vector, 'h2', now())
		RETURNING id::text`, prefix+"sf_vec.db.mart.fct_branch_revenue_copy", miningDomID, vecRevenueNear).Scan(&aMining2); err != nil {
		t.Fatalf("insert aMining2: %v", err)
	}
	if err := env.pool.QueryRow(ctx, `
		INSERT INTO catalog_assets (asset_key, platform, service_name, database_name, schema_name, name, asset_type, domain_id, embedding, embedding_text_hash, embedded_at)
		VALUES ($1, 'snowflake', 'sf_vec', 'db', 'ops', 'ops_branch_revenue', 'table', $2::uuid, $3::vector, 'h3', now())
		RETURNING id::text`, prefix+"sf_vec.db.ops.ops_branch_revenue", opsDomID, vecRevenueNear).Scan(&aOpsDup); err != nil {
		t.Fatalf("insert aOpsDup: %v", err)
	}
	// Shared columns for overlap ratio check.
	if _, err := env.pool.Exec(ctx, `
		INSERT INTO catalog_columns (asset_id, name, data_type, ordinal_position) VALUES
		($1::uuid, 'branch_id', 'VARCHAR', 1),
		($1::uuid, 'gross_rev', 'NUMBER', 2),
		($2::uuid, 'branch_id', 'VARCHAR', 1),
		($2::uuid, 'gross_rev', 'NUMBER', 2),
		($3::uuid, 'branch_id', 'VARCHAR', 1)`, aMining1, aMining2, aOpsDup); err != nil {
		t.Fatalf("insert columns: %v", err)
	}

	// Insert glossary terms in mining vs ops domains + a matching tag.
	var miningTermID, opsTermID, tagGroupID, matchTagID string
	if err := env.pool.QueryRow(ctx, `
		INSERT INTO business_glossary_terms (slug, name, definition, domain_id, status, embedding, embedding_text_hash, embedded_at)
		VALUES ($1, 'Branch Gross Revenue', 'Total revenue per branch', $2::uuid, 'approved', $3::vector, 'g1', now())
		RETURNING id::text`, prefix+"branch-rev", miningDomID, vecRevenue).Scan(&miningTermID); err != nil {
		t.Fatalf("insert mining term: %v", err)
	}
	if err := env.pool.QueryRow(ctx, `
		INSERT INTO business_glossary_terms (slug, name, definition, domain_id, status, embedding, embedding_text_hash, embedded_at)
		VALUES ($1, 'Ops Secret Revenue', 'Restricted ops term', $2::uuid, 'approved', $3::vector, 'g2', now())
		RETURNING id::text`, prefix+"ops-secret-rev", opsDomID, vecRevenue).Scan(&opsTermID); err != nil {
		t.Fatalf("insert ops term: %v", err)
	}
	if err := env.pool.QueryRow(ctx, `SELECT id::text FROM tag_groups WHERE slug = 'general' LIMIT 1`).Scan(&tagGroupID); err != nil {
		t.Fatalf("lookup general tag group: %v", err)
	}
	if err := env.pool.QueryRow(ctx, `
		INSERT INTO tags (group_id, slug, fqn, name, description, color_key, source, embedding, embedding_text_hash, embedded_at)
		VALUES ($1::uuid, $2, $3, 'Revenue KPI', 'Financial revenue metrics', 'blue', 'manual', $4::vector, 't1', now())
		RETURNING id::text`, tagGroupID, prefix+"rev-kpi", "general."+prefix+"rev-kpi", vecRevenue).Scan(&matchTagID); err != nil {
		t.Fatalf("insert tag: %v", err)
	}
	// Insert an unrelated tag with vecOther to verify similarity >= 0.72 threshold.
	if _, err := env.pool.Exec(ctx, `
		INSERT INTO tags (group_id, slug, fqn, name, description, color_key, source, embedding, embedding_text_hash, embedded_at)
		VALUES ($1::uuid, $2, $3, 'Unrelated Tag', 'Something else', 'slate', 'manual', $4::vector, 't2', now())`,
		tagGroupID, prefix+"other-tag", "general."+prefix+"other-tag", vecOther); err != nil {
		t.Fatalf("insert unrelated tag: %v", err)
	}

	// 1. Similar Assets: Steward (mining only) sees aMining2, NEVER aOpsDup.
	simRec := env.do(http.MethodGet, "/api/v1/catalog/assets/"+aMining1+"/similar?limit=5", nil, steward, nil)
	if simRec.Code != http.StatusOK {
		t.Fatalf("steward GET /similar = %d %s", simRec.Code, simRec.Body.String())
	}
	if strings.Contains(simRec.Body.String(), aOpsDup) {
		t.Fatalf("RBAC leak: steward saw ops asset %s in /similar: %s", aOpsDup, simRec.Body.String())
	}
	if !strings.Contains(simRec.Body.String(), aMining2) {
		t.Fatalf("expected mining similar asset %s in /similar: %s", aMining2, simRec.Body.String())
	}

	// 2. Duplicate Radar: Admin sees cross-domain pair; Steward sees ONLY mining-mining pair.
	dupSteward := env.do(http.MethodGet, "/api/v1/governance/duplicates?min_similarity=0.90&limit=50", nil, steward, nil)
	if dupSteward.Code != http.StatusOK {
		t.Fatalf("steward GET /governance/duplicates = %d %s", dupSteward.Code, dupSteward.Body.String())
	}
	if strings.Contains(dupSteward.Body.String(), aOpsDup) {
		t.Fatalf("RBAC leak: steward saw ops asset %s in /governance/duplicates", aOpsDup)
	}
	if !strings.Contains(dupSteward.Body.String(), "fct_branch_revenue_copy") {
		t.Fatalf("expected mining duplicate pair in response: %s", dupSteward.Body.String())
	}

	// Adding lineage edge between aMining1 and aMining2 excludes them when exclude_lineage=true.
	if _, err := env.pool.Exec(ctx, `INSERT INTO lineage_edges (source_asset_id, target_asset_id, edge_source) VALUES ($1::uuid, $2::uuid, 'dbt')`, aMining1, aMining2); err != nil {
		t.Fatalf("insert lineage edge: %v", err)
	}
	dupExcl := env.do(http.MethodGet, "/api/v1/governance/duplicates?min_similarity=0.90&exclude_lineage=true", nil, steward, nil)
	if strings.Contains(dupExcl.Body.String(), "fct_branch_revenue_copy") {
		t.Fatalf("expected direct lineage pair to be excluded when exclude_lineage=true: %s", dupExcl.Body.String())
	}

	// 3. Auto-suggest Glossary & Tags: Steward sees miningTermID & matchTagID, NEVER opsTermID or unrelated tag.
	sugRec := env.do(http.MethodGet, "/api/v1/catalog/assets/"+aMining1+"/suggestions", nil, steward, nil)
	if sugRec.Code != http.StatusOK {
		t.Fatalf("steward GET /suggestions = %d %s", sugRec.Code, sugRec.Body.String())
	}
	body := sugRec.Body.String()
	if !strings.Contains(body, miningTermID) || !strings.Contains(body, matchTagID) {
		t.Fatalf("expected mining term %s and tag %s in suggestions: %s", miningTermID, matchTagID, body)
	}
	if strings.Contains(body, opsTermID) {
		t.Fatalf("RBAC leak: steward saw ops glossary term %s in /suggestions", opsTermID)
	}
	if strings.Contains(body, "Unrelated Tag") {
		t.Fatalf("expected low-similarity tag to be filtered out: %s", body)
	}

	// 4. Admin embeddings status endpoint.
	statusRec := env.do(http.MethodGet, "/api/v1/admin/embeddings/status", nil, admin, nil)
	if statusRec.Code != http.StatusOK {
		t.Fatalf("GET /admin/embeddings/status = %d %s", statusRec.Code, statusRec.Body.String())
	}
	var st struct {
		Enabled  bool `json:"enabled"`
		Entities []struct {
			EntityType string `json:"entity_type"`
			Embedded   int    `json:"embedded"`
		} `json:"entities"`
	}
	_ = json.Unmarshal(statusRec.Body.Bytes(), &st)
	if len(st.Entities) != 4 {
		t.Fatalf("expected 4 entity coverage rows, got %d", len(st.Entities))
	}
}
