package httpapi

import (
	"encoding/json"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"lensadata/backend/internal/auth"
	sqlcdb "lensadata/backend/internal/db"
)

// MarketplaceProductCard is the safe storefront summary card DTO.
type MarketplaceProductCard struct {
	ID                string   `json:"id"`
	Slug              string   `json:"slug"`
	GlobalName        string   `json:"global_name"`
	ListingName       string   `json:"listing_name"`
	Title             string   `json:"title"`
	Subtitle          string   `json:"subtitle"`
	State             string   `json:"state"`
	Distribution      string   `json:"distribution"`
	Visibility        string   `json:"visibility"`
	SourceSystem      string   `json:"source_system"`
	DomainSlug        *string  `json:"domain_slug"`
	DomainName        *string  `json:"domain_name"`
	OwnerName         *string  `json:"owner_name"`
	Categories        []string `json:"categories"`
	AssetCount        int      `json:"asset_count"`
	DqOverallScorePct *float64 `json:"dq_overall_score_pct"`
	DqStatus          string   `json:"dq_status"`
	PublishedOn       *string  `json:"published_on"`
	UpdatedAt         string   `json:"updated_at"`
	IsStale           bool     `json:"is_stale"`
}

// MarketplaceProductDefinition is component #4 of MarketplaceProductDetail.
type MarketplaceProductDefinition struct {
	Title           string          `json:"title"`
	Subtitle        string          `json:"subtitle"`
	Description     string          `json:"description"`
	OwnerName       *string         `json:"owner_name"`
	ApproverContact *string         `json:"approver_contact"`
	SupportContact  *string         `json:"support_contact"`
	Categories      []string        `json:"categories"`
	BusinessNeeds   []string        `json:"business_needs"`
	DataAttributes  json.RawMessage `json:"data_attributes"`
	PublishedOn     *string         `json:"published_on"`
}

// MarketplaceProductAsset is a safe member asset summary (never exposes ddl/code/grants).
type MarketplaceProductAsset struct {
	ID          string   `json:"id"`
	FQN         string   `json:"fqn"`
	Name        string   `json:"name"`
	AssetType   string   `json:"asset_type"`
	Platform    string   `json:"platform"`
	DomainSlug  *string  `json:"domain_slug"`
	DomainName  *string  `json:"domain_name"`
	Role        string   `json:"role"`
	RowCount    *int64   `json:"row_count"`
	Description string   `json:"description"`
	DqScorePct  *float64 `json:"dq_score_pct"`
	DqStatus    string   `json:"dq_status"`
}

type marketplaceGlossaryTermRef struct {
	ID   string `json:"id"`
	Slug string `json:"slug"`
	Name string `json:"name"`
}

type marketplaceDictionaryColumn struct {
	Name          string                       `json:"name"`
	DataType      *string                      `json:"data_type"`
	Description   string                       `json:"description"`
	IsPrimaryKey  bool                         `json:"is_primary_key"`
	IsMasked      bool                         `json:"is_masked"`
	GlossaryTerms []marketplaceGlossaryTermRef `json:"glossary_terms"`
}

// MarketplaceDictionaryAsset is component #5 (Data Dictionary grouped by member asset).
type MarketplaceDictionaryAsset struct {
	AssetID   string                        `json:"asset_id"`
	AssetFQN  string                        `json:"asset_fqn"`
	AssetName string                        `json:"asset_name"`
	Columns   []marketplaceDictionaryColumn `json:"columns"`
}

// MarketplaceSampleQuery is component #3 (Snowflake listing usage_examples + public sample queries).
type MarketplaceSampleQuery struct {
	ID             string  `json:"id"`
	AssetID        *string `json:"asset_id"`
	AssetFQN       string  `json:"asset_fqn"`
	Title          string  `json:"title"`
	Description    string  `json:"description"`
	SQLText        string  `json:"sql_text"`
	Source         string  `json:"source"`
	ExecutionCount int     `json:"execution_count"`
}

type marketplaceDqDimension struct {
	Dimension   string   `json:"dimension"`
	ScorePct    *float64 `json:"score_pct"`
	Status      string   `json:"status"`
	TestsTotal  int      `json:"tests_total"`
	TestsPassed int      `json:"tests_passed"`
	TestsFailed int      `json:"tests_failed"`
	TestsWarned int      `json:"tests_warned"`
	TestsError  int      `json:"tests_error"`
}

type marketplaceDqAssetScore struct {
	AssetID      string   `json:"asset_id"`
	AssetFQN     string   `json:"asset_fqn"`
	AssetName    string   `json:"asset_name"`
	ScorePct     *float64 `json:"score_pct"`
	Status       string   `json:"status"`
	TestsTotal   int      `json:"tests_total"`
	TestsPassed  int      `json:"tests_passed"`
	TestsFailed  int      `json:"tests_failed"`
	SourceSystem string   `json:"source_system"`
	ComputedAt   string   `json:"computed_at"`
}

// MarketplaceDqMetrics is component #1 (aggregated from dq_current_score).
type MarketplaceDqMetrics struct {
	OverallScorePct *float64                  `json:"overall_score_pct"`
	Status          string                    `json:"status"`
	ByDimension     []marketplaceDqDimension  `json:"by_dimension"`
	ByAsset         []marketplaceDqAssetScore `json:"by_asset"`
	ComputedAt      *string                   `json:"computed_at"`
}

type marketplaceLineageRelation struct {
	FromAssetID string   `json:"from_asset_id"`
	FromName    string   `json:"from_name"`
	ToAssetID   string   `json:"to_asset_id"`
	ToName      string   `json:"to_name"`
	EdgeSource  string   `json:"edge_source,omitempty"`
	EdgeSources []string `json:"edge_sources,omitempty"`
}

// MarketplaceLineageSummary is component #2.
type MarketplaceLineageSummary struct {
	NodeCount int                          `json:"node_count"`
	EdgeCount int                          `json:"edge_count"`
	Relations []marketplaceLineageRelation `json:"relations"`
}

// MarketplaceProductDetail is a strict consumer-safe DTO containing all 6 components.
// It NEVER includes ddl, raw_code, compiled_code, grants, or internal ingestion warnings.
type MarketplaceProductDetail struct {
	ID              string                       `json:"id"`
	Slug            string                       `json:"slug"`
	GlobalName      string                       `json:"global_name"`
	ListingName     string                       `json:"listing_name"`
	SourceSystem    string                       `json:"source_system"`
	State           string                       `json:"state"`
	Distribution    string                       `json:"distribution"`
	Visibility      string                       `json:"visibility"`
	DomainSlug      *string                      `json:"domain_slug"`
	DomainName      *string                      `json:"domain_name"`
	PublishedOn     *string                      `json:"published_on"`
	SourceUpdatedAt *string                      `json:"source_updated_at"`
	UpdatedAt       string                       `json:"updated_at"`
	IsStale         bool                         `json:"is_stale"`
	Definition      MarketplaceProductDefinition `json:"definition"`
	DqMetrics       MarketplaceDqMetrics         `json:"dq_metrics"`
	LineageSummary  MarketplaceLineageSummary    `json:"lineage_summary"`
	SampleQueries   []MarketplaceSampleQuery     `json:"sample_queries"`
	Dictionary      []MarketplaceDictionaryAsset `json:"dictionary"`
	Assets          []MarketplaceProductAsset    `json:"assets"`
}

type marketplaceScope struct {
	canRead        bool
	hasCatalogRead bool
	allowAll       bool
	domainIDs      []pgtype.UUID
}

func (s *Server) marketplaceScopeFor(user *auth.DBUser) marketplaceScope {
	_, canRead := s.scopeForPerms(user, "marketplace:read", "marketplace:restricted:read", "admin:manage")
	scope, hasCatalogRead := s.scopeForPerms(user, "marketplace:restricted:read", "catalog:read", "metadata:read")
	if !hasCatalogRead {
		return marketplaceScope{canRead: canRead, hasCatalogRead: false, allowAll: false, domainIDs: []pgtype.UUID{}}
	}
	ids := scope.domainIDs
	if ids == nil {
		ids = []pgtype.UUID{}
	}
	return marketplaceScope{
		canRead:        canRead,
		hasCatalogRead: true,
		allowAll:       scope.includeAll,
		domainIDs:      ids,
	}
}

func (ms marketplaceScope) canAccessProduct(p sqlcdb.GetMarketplaceProductBySlugRow) bool {
	if !ms.canRead {
		return false
	}
	isPublished := strings.EqualFold(p.State, "PUBLISHED")
	isStale := p.DeletedInSourceAt.Valid
	if isStale || !isPublished {
		if !ms.hasCatalogRead {
			return false
		}
		if ms.allowAll {
			return true
		}
		if !p.DomainID.Valid {
			return false
		}
		for _, id := range ms.domainIDs {
			if id.Bytes == p.DomainID.Bytes {
				return true
			}
		}
		return false
	}
	if p.Visibility == "public" || p.Visibility == "internal" {
		return true
	}
	// visibility == "restricted"
	if ms.allowAll {
		return true
	}
	if !p.DomainID.Valid {
		return false
	}
	for _, id := range ms.domainIDs {
		if id.Bytes == p.DomainID.Bytes {
			return true
		}
	}
	return false
}
