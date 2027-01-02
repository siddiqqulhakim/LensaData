package httpapi

import (
	"context"
	"encoding/json"
	"net/http"

	sqlcdb "lensadata/backend/internal/db"
)

type catalogFacetBucket struct {
	Value     string `json:"value"`
	Label     string `json:"label"`
	Count     int    `json:"count"`
	Platform  string `json:"platform,omitempty"`
	GroupSlug string `json:"group_slug,omitempty"`
	GroupName string `json:"group_name,omitempty"`
	ColorKey  string `json:"color_key,omitempty"`
}

type catalogFacetCategories struct {
	All      int `json:"all"`
	Tables   int `json:"tables"`
	Semantic int `json:"semantic"`
	BI       int `json:"bi"`
}

type catalogSecurityFacets struct {
	PiiCount       int                  `json:"pii_count"`
	HasPolicyCount int                  `json:"has_policy_count"`
	IsSecureCount  int                  `json:"is_secure_count"`
	PolicyKinds    []catalogFacetBucket `json:"policy_kinds"`
}

type catalogFacetsResponse struct {
	Total          int                    `json:"total"`
	PlatformsTotal int                    `json:"platforms_total"`
	Categories     catalogFacetCategories `json:"categories"`
	Platforms      []catalogFacetBucket   `json:"platforms"`
	AssetTypes     []catalogFacetBucket   `json:"asset_types"`
	Domains        []catalogFacetBucket   `json:"domains"`
	Services       []catalogFacetBucket   `json:"services"`
	Databases      []catalogFacetBucket   `json:"databases"`
	Schemas        []catalogFacetBucket   `json:"schemas"`
	Owners         []catalogFacetBucket   `json:"owners"`
	Tiers          []catalogFacetBucket   `json:"tiers"`
	Certifications []catalogFacetBucket   `json:"certifications"`
	Tags           []catalogFacetBucket   `json:"tags"`
	GlossaryTerms  []catalogFacetBucket   `json:"glossary_terms"`
	DataProducts   []catalogFacetBucket   `json:"data_products"`
	RunStatuses    []catalogFacetBucket   `json:"run_statuses"`
	Security       catalogSecurityFacets  `json:"security"`
}

// buildCatalogFacetsSQL computes all disjunctive Explore facets in a single
// PostgreSQL query over the user's RBAC-scoped catalog assets.
// Each facet applies every active filter EXCEPT its own (disjunctive faceting),
// while databases and schemas narrow contextually with platform/service/database.
func buildCatalogFacetsSQL(useBM25 bool) string {
	searchClause := `($3::text IS NULL OR a.name ILIKE '%' || replace($3::text, ' ', '%') || '%'
         OR a.description ILIKE '%' || replace($3::text, ' ', '%') || '%'
         OR a.asset_key ILIKE '%' || replace($3::text, ' ', '%') || '%'
         OR EXISTS (SELECT 1 FROM catalog_columns c WHERE c.asset_id = a.id AND (c.name ILIKE '%' || replace($3::text, ' ', '%') || '%' OR c.description ILIKE '%' || replace($3::text, ' ', '%') || '%'))
         OR EXISTS (SELECT 1 FROM unnest(a.tags) AS t WHERE t ILIKE '%' || replace($3::text, ' ', '%') || '%'))`
	if useBM25 {
		searchClause = `($3::text IS NULL
         OR a.id IN (SELECT bm.id FROM catalog_assets bm WHERE bm.name ||| $3::text OR bm.description ||| $3::text OR bm.asset_key ||| $3::text)
         OR a.name ILIKE '%' || replace($3::text, ' ', '%') || '%' OR a.asset_key ILIKE '%' || replace($3::text, ' ', '%') || '%'
         OR a.description ILIKE '%' || replace($3::text, ' ', '%') || '%'
         OR EXISTS (SELECT 1 FROM catalog_columns c WHERE c.asset_id = a.id AND (c.name ILIKE '%' || replace($3::text, ' ', '%') || '%' OR c.description ILIKE '%' || replace($3::text, ' ', '%') || '%'))
         OR EXISTS (SELECT 1 FROM unnest(a.tags) AS t WHERE t ILIKE '%' || replace($3::text, ' ', '%') || '%'))`
	}

	return `
WITH scoped AS (
    SELECT
        a.id,
        lower(COALESCE(a.platform, '')) AS platform,
        CASE
            WHEN cardinality(a.source_origin) > 0 THEN ARRAY(SELECT DISTINCT lower(x) FROM unnest(a.source_origin) AS x WHERE x <> '')
            WHEN COALESCE(a.platform, '') <> '' THEN ARRAY[lower(a.platform)]
            ELSE '{}'::text[]
        END AS eff_platforms,
        lower(COALESCE(a.asset_type, '')) AS asset_type,
        lower(COALESCE(d.slug, '')) AS domain_slug,
        COALESCE(NULLIF(d.name, ''), d.slug, '') AS domain_name,
        lower(COALESCE(a.service_name, '')) AS service_name,
        COALESCE(NULLIF(s.display_name, ''), a.service_name, '') AS service_display_name,
        COALESCE(NULLIF(lower(s.platform), ''), lower(a.platform), '') AS service_platform,
        lower(COALESCE(a.database_name, '')) AS database_name,
        lower(COALESCE(a.schema_name, '')) AS schema_name,
        lower(COALESCE(a.certification_status, 'none')) AS certification_status,
        lower(COALESCE(a.tier, '')) AS tier,
        lower(COALESCE(a.latest_run_status, '')) AS run_status,
        COALESCE(a.owner_user_id, d.default_owner_user_id) AS eff_owner_id,
        COALESCE(ou.display_name, '') AS eff_owner_name,
        a.is_secure,
        (EXISTS (SELECT 1 FROM asset_classifications ac JOIN classifications cl ON cl.id = ac.classification_id WHERE ac.asset_id = a.id AND cl.code = 'pii')
         OR EXISTS (SELECT 1 FROM tag_assignments ta JOIN tags tg ON tg.id = ta.tag_id JOIN tag_groups gp ON gp.id = tg.group_id WHERE ta.asset_id = a.id AND gp.slug = 'pii')) AS has_pii,
        EXISTS (SELECT 1 FROM asset_policies p WHERE p.asset_id = a.id) AS has_policy,
        (cardinality($4::text[]) = 0 OR lower(COALESCE(d.slug, '')) = ANY($4::text[])) AS m_domain,
        (cardinality($5::text[]) = 0 OR lower(a.asset_type) = ANY($5::text[])) AS m_asset_type,
        (cardinality($6::text[]) = 0
         OR (cardinality(a.source_origin) > 0 AND EXISTS (SELECT 1 FROM unnest(a.source_origin) AS so WHERE lower(so) = ANY($6::text[])))
         OR (cardinality(a.source_origin) = 0 AND lower(a.platform) = ANY($6::text[]))) AS m_platform,
        (cardinality($7::text[]) = 0 OR lower(a.service_name) = ANY($7::text[])) AS m_service,
        (cardinality($8::text[]) = 0 OR lower(a.database_name) = ANY($8::text[])) AS m_database,
        (cardinality($9::text[]) = 0 OR lower(a.schema_name) = ANY($9::text[])) AS m_schema,
        (cardinality($10::text[]) = 0
         OR lower(COALESCE(a.meta->>'data_product', '')) = ANY($10::text[])
         OR EXISTS (SELECT 1 FROM data_product_assets dpa JOIN data_products dp ON dp.id = dpa.product_id
                    WHERE dpa.asset_id = a.id AND (lower(dp.slug) = ANY($10::text[]) OR lower(dp.title) = ANY($10::text[])))) AS m_data_product,
        (cardinality($11::text[]) = 0 OR lower(COALESCE(a.latest_run_status, '')) = ANY($11::text[])) AS m_run_status,
        (cardinality($12::text[]) = 0
         OR EXISTS (SELECT 1 FROM unnest(a.tags) AS lt WHERE lower(lt) = ANY($12::text[]))
         OR EXISTS (SELECT 1 FROM tag_assignments ta JOIN tags t ON t.id = ta.tag_id
                    WHERE ta.asset_id = a.id AND (lower(t.fqn) = ANY($12::text[]) OR lower(t.slug) = ANY($12::text[])))) AS m_tag,
        (cardinality($13::text[]) = 0 OR lower(a.certification_status) = ANY($13::text[])) AS m_cert,
        (cardinality($14::text[]) = 0 OR lower(COALESCE(a.tier, '')) = ANY($14::text[])) AS m_tier,
        (cardinality($15::text[]) = 0
         OR COALESCE(a.owner_user_id, d.default_owner_user_id)::text = ANY($15::text[])
         OR ('unassigned' = ANY($15::text[]) AND COALESCE(a.owner_user_id, d.default_owner_user_id) IS NULL)) AS m_owner,
        (cardinality($16::text[]) = 0
         OR EXISTS (SELECT 1 FROM asset_glossary_links agl JOIN business_glossary_terms gt ON gt.id = agl.term_id
                    WHERE agl.asset_id = a.id AND (lower(gt.slug) = ANY($16::text[]) OR gt.id::text = ANY($16::text[])))) AS m_glossary,
        ($17::bool IS NULL OR (EXISTS (SELECT 1 FROM asset_classifications ac JOIN classifications cl ON cl.id = ac.classification_id WHERE ac.asset_id = a.id AND cl.code = 'pii')
         OR EXISTS (SELECT 1 FROM tag_assignments ta JOIN tags tg ON tg.id = ta.tag_id JOIN tag_groups gp ON gp.id = tg.group_id WHERE ta.asset_id = a.id AND gp.slug = 'pii')) = $17::bool) AS m_pii,
        ($18::bool IS NULL OR EXISTS (SELECT 1 FROM asset_policies p WHERE p.asset_id = a.id) = $18::bool) AS m_has_policy,
        (cardinality($19::text[]) = 0 OR EXISTS (SELECT 1 FROM asset_policies p WHERE p.asset_id = a.id AND upper(p.policy_kind) = ANY($19::text[]))) AS m_policy_kind,
        ($20::bool IS NULL OR a.is_secure = $20::bool) AS m_is_secure,
        COALESCE(a.meta->>'data_product', '') AS meta_dp
    FROM catalog_assets a
    LEFT JOIN domains d ON d.id = a.domain_id
    LEFT JOIN services s ON s.id = a.service_id
    LEFT JOIN users ou ON ou.id = COALESCE(a.owner_user_id, d.default_owner_user_id)
    WHERE ($1::bool OR a.domain_id = ANY($2::uuid[]))
      AND ` + searchClause + `
),
base AS (
    SELECT *,
           (m_pii AND m_has_policy AND m_policy_kind AND m_is_secure) AS m_sec,
           (m_domain AND m_asset_type AND m_platform AND m_service AND m_database AND m_schema
            AND m_data_product AND m_run_status AND m_tag AND m_cert AND m_tier AND m_owner
            AND m_glossary AND m_pii AND m_has_policy AND m_policy_kind AND m_is_secure) AS m_all
    FROM scoped
)
SELECT jsonb_build_object(
    'total', (SELECT count(*)::int FROM base WHERE m_all),
    'platforms_total', (SELECT count(*)::int FROM base WHERE m_domain AND m_asset_type AND m_service AND m_database AND m_schema AND m_data_product AND m_run_status AND m_tag AND m_cert AND m_tier AND m_owner AND m_glossary AND m_sec),
    'categories', jsonb_build_object(
        'all', (SELECT count(*)::int FROM base WHERE m_domain AND m_platform AND m_service AND m_database AND m_schema AND m_data_product AND m_run_status AND m_tag AND m_cert AND m_tier AND m_owner AND m_glossary AND m_sec),
        'tables', (SELECT count(*)::int FROM base WHERE asset_type IN ('table','view','model','source','seed','snapshot') AND m_domain AND m_platform AND m_service AND m_database AND m_schema AND m_data_product AND m_run_status AND m_tag AND m_cert AND m_tier AND m_owner AND m_glossary AND m_sec),
        'semantic', (SELECT count(*)::int FROM base WHERE asset_type IN ('semantic_view','dataset') AND m_domain AND m_platform AND m_service AND m_database AND m_schema AND m_data_product AND m_run_status AND m_tag AND m_cert AND m_tier AND m_owner AND m_glossary AND m_sec),
        'bi', (SELECT count(*)::int FROM base WHERE asset_type IN ('dashboard','report','dataflow') AND m_domain AND m_platform AND m_service AND m_database AND m_schema AND m_data_product AND m_run_status AND m_tag AND m_cert AND m_tier AND m_owner AND m_glossary AND m_sec)
    ),
    'platforms', COALESCE((
        SELECT jsonb_agg(jsonb_build_object('value', platform, 'label', platform, 'count', cnt) ORDER BY cnt DESC, platform ASC)
        FROM (
            SELECT p AS platform, count(DISTINCT b.id)::int AS cnt
            FROM base b, unnest(b.eff_platforms) AS p
            WHERE p <> '' AND b.m_domain AND b.m_asset_type AND b.m_service AND b.m_database AND b.m_schema AND b.m_data_product AND b.m_run_status AND b.m_tag AND b.m_cert AND b.m_tier AND b.m_owner AND b.m_glossary AND b.m_sec
            GROUP BY p
        ) t
    ), '[]'::jsonb),
    'asset_types', COALESCE((
        SELECT jsonb_agg(jsonb_build_object('value', asset_type, 'label', asset_type, 'count', cnt) ORDER BY cnt DESC, asset_type ASC)
        FROM (
            SELECT asset_type, count(*)::int AS cnt
            FROM base
            WHERE asset_type <> '' AND m_domain AND m_platform AND m_service AND m_database AND m_schema AND m_data_product AND m_run_status AND m_tag AND m_cert AND m_tier AND m_owner AND m_glossary AND m_sec
            GROUP BY asset_type
        ) t
    ), '[]'::jsonb),
    'domains', COALESCE((
        SELECT jsonb_agg(jsonb_build_object('value', domain_slug, 'label', domain_name, 'count', cnt) ORDER BY cnt DESC, domain_name ASC)
        FROM (
            SELECT domain_slug, max(domain_name) AS domain_name, count(*)::int AS cnt
            FROM base
            WHERE domain_slug <> '' AND m_asset_type AND m_platform AND m_service AND m_database AND m_schema AND m_data_product AND m_run_status AND m_tag AND m_cert AND m_tier AND m_owner AND m_glossary AND m_sec
            GROUP BY domain_slug
        ) t
    ), '[]'::jsonb),
    'services', COALESCE((
        SELECT jsonb_agg(jsonb_build_object('value', service_name, 'label', service_display_name, 'platform', service_platform, 'count', cnt) ORDER BY cnt DESC, service_display_name ASC)
        FROM (
            SELECT service_name, max(service_display_name) AS service_display_name, max(service_platform) AS service_platform, count(*)::int AS cnt
            FROM base
            WHERE service_name <> '' AND m_domain AND m_asset_type AND m_platform AND m_database AND m_schema AND m_data_product AND m_run_status AND m_tag AND m_cert AND m_tier AND m_owner AND m_glossary AND m_sec
            GROUP BY service_name
        ) t
    ), '[]'::jsonb),
    'databases', COALESCE((
        SELECT jsonb_agg(jsonb_build_object('value', database_name, 'label', database_name, 'count', cnt) ORDER BY cnt DESC, database_name ASC)
        FROM (
            SELECT database_name, count(*)::int AS cnt
            FROM base
            WHERE database_name <> '' AND m_domain AND m_asset_type AND m_platform AND m_service AND m_schema AND m_data_product AND m_run_status AND m_tag AND m_cert AND m_tier AND m_owner AND m_glossary AND m_sec
            GROUP BY database_name
            ORDER BY cnt DESC, database_name ASC
            LIMIT 100
        ) t
    ), '[]'::jsonb),
    'schemas', COALESCE((
        SELECT jsonb_agg(jsonb_build_object('value', schema_name, 'label', schema_name, 'count', cnt) ORDER BY cnt DESC, schema_name ASC)
        FROM (
            SELECT schema_name, count(*)::int AS cnt
            FROM base
            WHERE schema_name <> '' AND m_domain AND m_asset_type AND m_platform AND m_service AND m_database AND m_data_product AND m_run_status AND m_tag AND m_cert AND m_tier AND m_owner AND m_glossary AND m_sec
            GROUP BY schema_name
            ORDER BY cnt DESC, schema_name ASC
            LIMIT 100
        ) t
    ), '[]'::jsonb),
    'owners', COALESCE((
        SELECT jsonb_agg(jsonb_build_object('value', owner_val, 'label', owner_lbl, 'count', cnt) ORDER BY CASE WHEN owner_val = 'unassigned' THEN 1 ELSE 0 END, cnt DESC, owner_lbl ASC)
        FROM (
            SELECT COALESCE(eff_owner_id::text, 'unassigned') AS owner_val,
                   CASE WHEN eff_owner_id IS NULL THEN 'Unassigned' ELSE max(eff_owner_name) END AS owner_lbl,
                   count(*)::int AS cnt
            FROM base
            WHERE m_domain AND m_asset_type AND m_platform AND m_service AND m_database AND m_schema AND m_data_product AND m_run_status AND m_tag AND m_cert AND m_tier AND m_glossary AND m_sec
            GROUP BY eff_owner_id
            ORDER BY cnt DESC
            LIMIT 60
        ) t
    ), '[]'::jsonb),
    'tiers', COALESCE((
        SELECT jsonb_agg(jsonb_build_object('value', tier, 'label', tier, 'count', cnt) ORDER BY tier ASC)
        FROM (
            SELECT tier, count(*)::int AS cnt
            FROM base
            WHERE tier <> '' AND m_domain AND m_asset_type AND m_platform AND m_service AND m_database AND m_schema AND m_data_product AND m_run_status AND m_tag AND m_cert AND m_owner AND m_glossary AND m_sec
            GROUP BY tier
        ) t
    ), '[]'::jsonb),
    'certifications', COALESCE((
        SELECT jsonb_agg(jsonb_build_object('value', certification_status, 'label', certification_status, 'count', cnt) ORDER BY cnt DESC, certification_status ASC)
        FROM (
            SELECT certification_status, count(*)::int AS cnt
            FROM base
            WHERE m_domain AND m_asset_type AND m_platform AND m_service AND m_database AND m_schema AND m_data_product AND m_run_status AND m_tag AND m_tier AND m_owner AND m_glossary AND m_sec
            GROUP BY certification_status
        ) t
    ), '[]'::jsonb),
    'tags', COALESCE((
        SELECT jsonb_agg(jsonb_build_object('value', fqn, 'label', tname, 'group_slug', gslug, 'group_name', gname, 'color_key', color_key, 'count', cnt) ORDER BY cnt DESC, tname ASC)
        FROM (
            SELECT lower(tg.fqn) AS fqn, max(tg.name) AS tname, max(gp.slug) AS gslug, max(gp.name) AS gname, max(tg.color_key) AS color_key, count(DISTINCT b.id)::int AS cnt
            FROM base b
            JOIN tag_assignments ta ON ta.asset_id = b.id
            JOIN tags tg ON tg.id = ta.tag_id
            JOIN tag_groups gp ON gp.id = tg.group_id
            WHERE b.m_domain AND b.m_asset_type AND b.m_platform AND b.m_service AND b.m_database AND b.m_schema AND b.m_data_product AND b.m_run_status AND b.m_cert AND b.m_tier AND b.m_owner AND b.m_glossary AND b.m_sec
            GROUP BY lower(tg.fqn)
            ORDER BY cnt DESC, max(tg.name) ASC
            LIMIT 60
        ) t
    ), '[]'::jsonb),
    'glossary_terms', COALESCE((
        SELECT jsonb_agg(jsonb_build_object('value', slug, 'label', tname, 'count', cnt) ORDER BY cnt DESC, tname ASC)
        FROM (
            SELECT lower(gt.slug) AS slug, max(gt.name) AS tname, count(DISTINCT b.id)::int AS cnt
            FROM base b
            JOIN asset_glossary_links agl ON agl.asset_id = b.id
            JOIN business_glossary_terms gt ON gt.id = agl.term_id
            WHERE b.m_domain AND b.m_asset_type AND b.m_platform AND b.m_service AND b.m_database AND b.m_schema AND b.m_data_product AND b.m_run_status AND b.m_tag AND b.m_cert AND b.m_tier AND b.m_owner AND b.m_sec
            GROUP BY lower(gt.slug)
            ORDER BY cnt DESC, max(gt.name) ASC
            LIMIT 50
        ) t
    ), '[]'::jsonb),
    'data_products', COALESCE((
        SELECT jsonb_agg(jsonb_build_object('value', dp_val, 'label', dp_lbl, 'count', cnt) ORDER BY cnt DESC, dp_lbl ASC)
        FROM (
            SELECT dp_val, max(dp_lbl) AS dp_lbl, count(DISTINCT asset_id)::int AS cnt
            FROM (
                SELECT b.id AS asset_id, lower(dp.slug) AS dp_val, dp.title AS dp_lbl
                FROM base b
                JOIN data_product_assets dpa ON dpa.asset_id = b.id
                JOIN data_products dp ON dp.id = dpa.product_id
                WHERE b.m_domain AND b.m_asset_type AND b.m_platform AND b.m_service AND b.m_database AND b.m_schema AND b.m_run_status AND b.m_tag AND b.m_cert AND b.m_tier AND b.m_owner AND b.m_glossary AND b.m_sec
                UNION ALL
                SELECT b.id AS asset_id, lower(b.meta_dp) AS dp_val, b.meta_dp AS dp_lbl
                FROM base b
                WHERE b.meta_dp <> ''
                  AND b.m_domain AND b.m_asset_type AND b.m_platform AND b.m_service AND b.m_database AND b.m_schema AND b.m_run_status AND b.m_tag AND b.m_cert AND b.m_tier AND b.m_owner AND b.m_glossary AND b.m_sec
            ) u
            GROUP BY dp_val
            ORDER BY cnt DESC, max(dp_lbl) ASC
            LIMIT 50
        ) t
    ), '[]'::jsonb),
    'run_statuses', COALESCE((
        SELECT jsonb_agg(jsonb_build_object('value', run_status, 'label', run_status, 'count', cnt) ORDER BY cnt DESC, run_status ASC)
        FROM (
            SELECT run_status, count(*)::int AS cnt
            FROM base
            WHERE run_status <> '' AND m_domain AND m_asset_type AND m_platform AND m_service AND m_database AND m_schema AND m_data_product AND m_tag AND m_cert AND m_tier AND m_owner AND m_glossary AND m_sec
            GROUP BY run_status
        ) t
    ), '[]'::jsonb),
    'security', jsonb_build_object(
        'pii_count', (SELECT count(*)::int FROM base WHERE has_pii AND m_domain AND m_asset_type AND m_platform AND m_service AND m_database AND m_schema AND m_data_product AND m_run_status AND m_tag AND m_cert AND m_tier AND m_owner AND m_glossary AND m_has_policy AND m_policy_kind AND m_is_secure),
        'has_policy_count', (SELECT count(*)::int FROM base WHERE has_policy AND m_domain AND m_asset_type AND m_platform AND m_service AND m_database AND m_schema AND m_data_product AND m_run_status AND m_tag AND m_cert AND m_tier AND m_owner AND m_glossary AND m_pii AND m_policy_kind AND m_is_secure),
        'is_secure_count', (SELECT count(*)::int FROM base WHERE is_secure AND m_domain AND m_asset_type AND m_platform AND m_service AND m_database AND m_schema AND m_data_product AND m_run_status AND m_tag AND m_cert AND m_tier AND m_owner AND m_glossary AND m_pii AND m_has_policy AND m_policy_kind),
        'policy_kinds', COALESCE((
            SELECT jsonb_agg(jsonb_build_object('value', pkind, 'label', pkind, 'count', cnt) ORDER BY cnt DESC, pkind ASC)
            FROM (
                SELECT upper(p.policy_kind) AS pkind, count(DISTINCT b.id)::int AS cnt
                FROM base b
                JOIN asset_policies p ON p.asset_id = b.id
                WHERE b.m_domain AND b.m_asset_type AND b.m_platform AND b.m_service AND b.m_database AND b.m_schema AND b.m_data_product AND b.m_run_status AND b.m_tag AND b.m_cert AND b.m_tier AND b.m_owner AND b.m_glossary AND b.m_pii AND b.m_has_policy AND b.m_is_secure
                GROUP BY upper(p.policy_kind)
            ) t
        ), '[]'::jsonb)
    )
)`
}

func (s *Server) queryCatalogFacets(ctx context.Context, p sqlcdb.ListCatalogAssetsParams, useBM25 bool) (catalogFacetsResponse, error) {
	args := []any{
		p.IncludeAll,
		p.DomainIds,
		p.Q,
		p.DomainSlugs,
		p.AssetTypes,
		p.Platforms,
		p.Services,
		p.DatabaseNames,
		p.SchemaNames,
		p.DataProducts,
		p.RunStatuses,
		p.Tags,
		p.Certifications,
		p.Tiers,
		p.Owners,
		p.GlossaryTerms,
		p.Pii,
		p.HasPolicy,
		p.PolicyKinds,
		p.IsSecure,
	}
	var raw []byte
	if err := s.pool.QueryRow(ctx, buildCatalogFacetsSQL(useBM25), args...).Scan(&raw); err != nil {
		return catalogFacetsResponse{}, err
	}
	var out catalogFacetsResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return catalogFacetsResponse{}, err
	}
	return out, nil
}

// handleCatalogFacets returns live disjunctive facet counts for /explore.
func (s *Server) handleCatalogFacets(w http.ResponseWriter, r *http.Request) {
	_, scope, ok := s.requireCatalogAccess(w, r)
	if !ok {
		return
	}
	params, _, _, _, err := toListParams(r, scope)
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	ctx := r.Context()
	facets, err := s.queryCatalogFacets(ctx, params, true)
	if err != nil {
		s.logger.Info("catalog_facets_fallback_ilike", "error", err)
		facets, err = s.queryCatalogFacets(ctx, params, false)
		if err != nil {
			s.logger.Error("catalog_facets_failed", "request_id", RequestIDFromContext(ctx), "error", err)
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load catalog facets")
			return
		}
	}
	WriteJSON(w, http.StatusOK, facets)
}
