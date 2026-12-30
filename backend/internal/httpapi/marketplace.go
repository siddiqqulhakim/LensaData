package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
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
	hasCatalogRead bool
	allowAll       bool
	domainIDs      []pgtype.UUID
}

func (s *Server) marketplaceScopeFor(user *auth.DBUser) marketplaceScope {
	scope, allowed := s.catalogScopeFor(user)
	if !allowed {
		return marketplaceScope{hasCatalogRead: false, allowAll: false, domainIDs: []pgtype.UUID{}}
	}
	ids := scope.domainIDs
	if ids == nil {
		ids = []pgtype.UUID{}
	}
	return marketplaceScope{
		hasCatalogRead: true,
		allowAll:       scope.includeAll,
		domainIDs:      ids,
	}
}

func (ms marketplaceScope) canAccessProduct(p sqlcdb.GetMarketplaceProductBySlugRow) bool {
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

func (s *Server) handleListMarketplaceProducts(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, "unauthenticated", "A valid session is required")
		return
	}
	ctx := r.Context()
	ms := s.marketplaceScopeFor(user)

	q := r.URL.Query()
	pageSize := 24
	if raw := q.Get("page_size"); raw != "" {
		if n, perr := strconv.Atoi(raw); perr == nil && n >= 1 {
			pageSize = min(n, 100)
		}
	} else if raw := q.Get("limit"); raw != "" {
		if n, perr := strconv.Atoi(raw); perr == nil && n >= 1 {
			pageSize = min(n, 100)
		}
	}
	page := 1
	if raw := q.Get("page"); raw != "" {
		if n, perr := strconv.Atoi(raw); perr == nil && n >= 1 {
			page = n
		}
	}
	off := (page - 1) * pageSize
	if raw := q.Get("offset"); raw != "" && q.Get("page") == "" {
		if n, perr := strconv.Atoi(raw); perr == nil && n >= 0 {
			off = n
			page = off/pageSize + 1
		}
	}

	includeStale := false
	includeNonPublished := false
	stateParam := pgtype.Text{}
	if ms.hasCatalogRead {
		includeStale = strings.EqualFold(q.Get("include_stale"), "true")
		if rawState := strings.TrimSpace(q.Get("state")); rawState != "" {
			if strings.EqualFold(rawState, "ALL") {
				includeNonPublished = true
			} else {
				stateParam = pgtype.Text{String: strings.ToUpper(rawState), Valid: true}
			}
		}
	}

	text := func(k string) pgtype.Text {
		v := strings.TrimSpace(q.Get(k))
		return pgtype.Text{String: v, Valid: v != ""}
	}

	rows, err := s.pool.Queries.ListMarketplaceProducts(ctx, sqlcdb.ListMarketplaceProductsParams{
		IncludeStale:        includeStale,
		State:               stateParam,
		IncludeNonPublished: includeNonPublished,
		AllowAllDomains:     ms.allowAll,
		AllowedDomainIds:    ms.domainIDs,
		DomainSlug:          text("domain"),
		Visibility:          text("visibility"),
		Category:            text("category"),
		DqStatus:            text("dq_status"),
		SourceSystem:        text("source_system"),
		Q:                   text("q"),
		Lim:                 int32(pageSize),
		Off:                 int32(off),
	})
	if err != nil {
		s.logger.Error("marketplace_list_failed", "request_id", RequestIDFromContext(ctx), "error", err)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to list marketplace products")
		return
	}
	total, _ := s.pool.Queries.CountMarketplaceProducts(ctx, sqlcdb.CountMarketplaceProductsParams{
		IncludeStale:        includeStale,
		State:               stateParam,
		IncludeNonPublished: includeNonPublished,
		AllowAllDomains:     ms.allowAll,
		AllowedDomainIds:    ms.domainIDs,
		DomainSlug:          text("domain"),
		Visibility:          text("visibility"),
		Category:            text("category"),
		DqStatus:            text("dq_status"),
		SourceSystem:        text("source_system"),
		Q:                   text("q"),
	})

	items := make([]MarketplaceProductCard, 0, len(rows))
	var latestUpdated *time.Time
	for _, r := range rows {
		var dqPct *float64
		if r.HasDqScore {
			v := r.DqOverallScorePct
			dqPct = &v
		}
		if latestUpdated == nil || r.UpdatedAt.Time.After(*latestUpdated) {
			t := r.UpdatedAt.Time.UTC()
			latestUpdated = &t
		}
		items = append(items, MarketplaceProductCard{
			ID:                uuid.UUID(r.ID.Bytes).String(),
			Slug:              r.Slug,
			GlobalName:        r.GlobalName,
			ListingName:       r.ListingName,
			Title:             r.Title,
			Subtitle:          r.Subtitle,
			State:             r.State,
			Distribution:      r.Distribution,
			Visibility:        r.Visibility,
			SourceSystem:      r.SourceSystem,
			DomainSlug:        nullableText(r.DomainSlug),
			DomainName:        nullableText(r.DomainName),
			OwnerName:         nullableText(r.OwnerName),
			Categories:        nonNilStrings(r.Categories),
			AssetCount:        int(r.AssetCount),
			DqOverallScorePct: dqPct,
			DqStatus:          r.DqStatus,
			PublishedOn:       nullableTime(r.PublishedOn),
			UpdatedAt:         r.UpdatedAt.Time.UTC().Format(time.RFC3339),
			IsStale:           r.DeletedInSourceAt.Valid,
		})
	}
	var lastSyncedAt *string
	if latestUpdated != nil {
		s := latestUpdated.Format(time.RFC3339)
		lastSyncedAt = &s
	}

	WriteJSON(w, http.StatusOK, map[string]any{
		"items":          items,
		"total":          int(total),
		"page":           page,
		"page_size":      pageSize,
		"last_synced_at": lastSyncedAt,
	})
}

func (s *Server) resolveAccessibleProduct(w http.ResponseWriter, r *http.Request) (sqlcdb.GetMarketplaceProductBySlugRow, bool) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, "unauthenticated", "A valid session is required")
		return sqlcdb.GetMarketplaceProductBySlugRow{}, false
	}
	ctx := r.Context()
	ms := s.marketplaceScopeFor(user)
	slug := strings.TrimSpace(chi.URLParam(r, "slug"))
	if slug == "" {
		WriteError(w, r, http.StatusNotFound, "not_found", "Data product not found")
		return sqlcdb.GetMarketplaceProductBySlugRow{}, false
	}
	prod, err := s.pool.Queries.GetMarketplaceProductBySlug(ctx, slug)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Data product not found")
			return sqlcdb.GetMarketplaceProductBySlugRow{}, false
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load data product")
		return sqlcdb.GetMarketplaceProductBySlugRow{}, false
	}
	if !ms.canAccessProduct(prod) {
		WriteError(w, r, http.StatusForbidden, "forbidden", "You do not have access to this data product")
		return sqlcdb.GetMarketplaceProductBySlugRow{}, false
	}
	return prod, true
}

func worstDqStatus(statuses []string) string {
	rank := func(s string) int {
		switch s {
		case "error":
			return 5
		case "fail":
			return 4
		case "warn":
			return 3
		case "pass":
			return 2
		default:
			return 1
		}
	}
	best := "not_run"
	for _, st := range statuses {
		if rank(st) > rank(best) {
			best = st
		}
	}
	return best
}

func (s *Server) handleGetMarketplaceProduct(w http.ResponseWriter, r *http.Request) {
	prod, ok := s.resolveAccessibleProduct(w, r)
	if !ok {
		return
	}
	ctx := r.Context()

	// 1. Safe member assets
	assetRows, err := s.pool.Queries.ListMarketplaceProductAssets(ctx, prod.ID)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load product assets")
		return
	}
	assets := make([]MarketplaceProductAsset, 0, len(assetRows))
	memberIDs := make([]pgtype.UUID, 0, len(assetRows))
	nameByID := make(map[string]string, len(assetRows))
	for _, a := range assetRows {
		idStr := uuid.UUID(a.AssetID.Bytes).String()
		memberIDs = append(memberIDs, a.AssetID)
		nameByID[idStr] = a.Name
		var rc *int64
		if a.RowCount.Valid {
			v := a.RowCount.Int64
			rc = &v
		}
		var dqPct *float64
		if a.HasDqScore {
			v := a.DqScorePct
			dqPct = &v
		}
		assets = append(assets, MarketplaceProductAsset{
			ID:          idStr,
			FQN:         a.Fqn,
			Name:        a.Name,
			AssetType:   a.AssetType,
			Platform:    a.Platform,
			DomainSlug:  nullableText(a.DomainSlug),
			DomainName:  nullableText(a.DomainName),
			Role:        a.Role,
			RowCount:    rc,
			Description: a.Description,
			DqScorePct:  dqPct,
			DqStatus:    a.DqStatus,
		})
	}

	// 2. Dictionary (columns + approved glossary terms)
	colRows, _ := s.pool.Queries.ListMarketplaceProductColumns(ctx, prod.ID)
	glossRows, _ := s.pool.Queries.ListMarketplaceProductGlossaryLinks(ctx, prod.ID)
	glossByAssetCol := map[string][]marketplaceGlossaryTermRef{}
	for _, g := range glossRows {
		key := uuid.UUID(g.AssetID.Bytes).String() + "::" + strings.ToLower(strings.TrimSpace(g.ColumnName))
		glossByAssetCol[key] = append(glossByAssetCol[key], marketplaceGlossaryTermRef{
			ID:   uuid.UUID(g.TermID.Bytes).String(),
			Slug: g.TermSlug,
			Name: g.TermName,
		})
	}
	dictIdx := map[string]int{}
	dictionary := make([]MarketplaceDictionaryAsset, 0)
	knownAssetKeys := map[string]bool{}
	for _, a := range assets {
		knownAssetKeys[strings.ToLower(a.FQN)] = true
		parts := strings.Split(strings.ToLower(a.FQN), ".")
		if len(parts) >= 3 {
			knownAssetKeys[strings.Join(parts[len(parts)-3:], ".")] = true
		}
	}
	for _, c := range colRows {
		aid := uuid.UUID(c.AssetID.Bytes).String()
		idx, exists := dictIdx[aid]
		if !exists {
			idx = len(dictionary)
			dictIdx[aid] = idx
			dictionary = append(dictionary, MarketplaceDictionaryAsset{
				AssetID:   aid,
				AssetFQN:  c.AssetFqn,
				AssetName: c.AssetName,
				Columns:   []marketplaceDictionaryColumn{},
			})
		}
		terms := glossByAssetCol[aid+"::"+strings.ToLower(c.ColumnName)]
		if terms == nil {
			terms = []marketplaceGlossaryTermRef{}
		}
		dictionary[idx].Columns = append(dictionary[idx].Columns, marketplaceDictionaryColumn{
			Name:          c.ColumnName,
			DataType:      nullableText(c.DataType),
			Description:   c.Description,
			IsPrimaryKey:  c.IsPrimaryKey,
			IsMasked:      c.IsMasked,
			GlossaryTerms: terms,
		})
	}

	// Merge safe Snowflake listing manifest.data_dictionary objects/columns when not yet resolved in catalog_assets.
	mergeManifestDataDictionary(prod.Manifest, knownAssetKeys, &assets, &dictionary)

	// 3. DQ Metrics (from dq_current_score; deduplicate source_system per asset+dimension by dbt > manual > snowflake_dq_table)
	dqRows, _ := s.pool.Queries.ListMarketplaceProductDqScores(ctx, prod.ID)
	seenAssetDim := map[string]struct{}{}
	type dimAgg struct {
		passed, failed, warned, errCnt, total int
		statuses                              []string
	}
	dimMap := map[string]*dimAgg{}
	byAsset := make([]marketplaceDqAssetScore, 0)
	var overallSum float64
	var overallCnt int
	overallStatuses := make([]string, 0)
	var latestComputed *time.Time

	for _, d := range dqRows {
		aid := uuid.UUID(d.AssetID.Bytes).String()
		dimLow := strings.ToLower(d.Dimension)
		adKey := aid + "::" + dimLow
		if _, dup := seenAssetDim[adKey]; dup {
			continue
		}
		seenAssetDim[adKey] = struct{}{}
		if latestComputed == nil || d.ComputedAt.Time.After(*latestComputed) {
			t := d.ComputedAt.Time.UTC()
			latestComputed = &t
		}
		var sp *float64
		if d.HasScore {
			v := d.ScorePct
			sp = &v
		}
		if dimLow == "overall" {
			if sp != nil {
				overallSum += *sp
				overallCnt++
			}
			overallStatuses = append(overallStatuses, d.Status)
			byAsset = append(byAsset, marketplaceDqAssetScore{
				AssetID:      aid,
				AssetFQN:     d.AssetFqn,
				AssetName:    d.AssetName,
				ScorePct:     sp,
				Status:       d.Status,
				TestsTotal:   int(d.TestsTotal),
				TestsPassed:  int(d.TestsPassed),
				TestsFailed:  int(d.TestsFailed),
				SourceSystem: d.SourceSystem,
				ComputedAt:   d.ComputedAt.Time.UTC().Format(time.RFC3339),
			})
			continue
		}
		agg, exists := dimMap[dimLow]
		if !exists {
			agg = &dimAgg{}
			dimMap[dimLow] = agg
		}
		agg.total += int(d.TestsTotal)
		agg.passed += int(d.TestsPassed)
		agg.failed += int(d.TestsFailed)
		agg.warned += int(d.TestsWarned)
		agg.errCnt += int(d.TestsError)
		agg.statuses = append(agg.statuses, d.Status)
	}

	dimNames := make([]string, 0, len(dimMap))
	for k := range dimMap {
		dimNames = append(dimNames, k)
	}
	sort.Strings(dimNames)
	byDim := make([]marketplaceDqDimension, 0, len(dimNames))
	for _, k := range dimNames {
		a := dimMap[k]
		executed := a.passed + a.failed + a.warned + a.errCnt
		var sp *float64
		if executed > 0 {
			v := math.Round((float64(a.passed)/float64(executed))*10000) / 100
			sp = &v
		}
		byDim = append(byDim, marketplaceDqDimension{
			Dimension:   k,
			ScorePct:    sp,
			Status:      worstDqStatus(a.statuses),
			TestsTotal:  a.total,
			TestsPassed: a.passed,
			TestsFailed: a.failed,
			TestsWarned: a.warned,
			TestsError:  a.errCnt,
		})
	}

	var overallPct *float64
	if overallCnt > 0 {
		v := math.Round((overallSum/float64(overallCnt))*100) / 100
		overallPct = &v
	}
	var computedStr *string
	if latestComputed != nil {
		s := latestComputed.Format(time.RFC3339)
		computedStr = &s
	}
	dqMetrics := MarketplaceDqMetrics{
		OverallScorePct: overallPct,
		Status:          worstDqStatus(overallStatuses),
		ByDimension:     byDim,
		ByAsset:         byAsset,
		ComputedAt:      computedStr,
	}

	// 4. Sample queries (listing usage_examples + public asset_sample_queries)
	queryRows, _ := s.pool.Queries.ListMarketplaceProductQueries(ctx, prod.ID)
	sampleQueries := make([]MarketplaceSampleQuery, 0, len(queryRows))
	for _, qr := range queryRows {
		var aid *string
		if qr.AssetID.Valid {
			s := uuid.UUID(qr.AssetID.Bytes).String()
			aid = &s
		}
		sampleQueries = append(sampleQueries, MarketplaceSampleQuery{
			ID:             uuid.UUID(qr.ID.Bytes).String(),
			AssetID:        aid,
			AssetFQN:       qr.AssetFqn,
			Title:          qr.Title,
			Description:    qr.Description,
			SQLText:        qr.SqlText,
			Source:         qr.Source,
			ExecutionCount: int(qr.ExecutionCount),
		})
	}

	// 5. Lineage summary (member assets + edges between them)
	lineageSummary := MarketplaceLineageSummary{
		NodeCount: len(memberIDs),
		EdgeCount: 0,
		Relations: []marketplaceLineageRelation{},
	}
	if len(memberIDs) > 0 {
		graph := s.buildMarketplaceLineageGraph(ctx, memberIDs)
		lineageSummary.NodeCount = len(graph.Nodes)
		lineageSummary.EdgeCount = len(graph.Edges)
		nodeNames := make(map[string]string, len(graph.Nodes))
		for _, n := range graph.Nodes {
			nodeNames[n.ID] = n.Name
		}
		for _, e := range graph.Edges {
			lineageSummary.Relations = append(lineageSummary.Relations, marketplaceLineageRelation{
				FromAssetID: e.From,
				FromName:    nodeNames[e.From],
				ToAssetID:   e.To,
				ToName:      nodeNames[e.To],
				EdgeSource:  e.EdgeSource,
				EdgeSources: e.EdgeSources,
			})
		}
	}

	detail := MarketplaceProductDetail{
		ID:              uuid.UUID(prod.ID.Bytes).String(),
		Slug:            prod.Slug,
		GlobalName:      prod.GlobalName,
		ListingName:     prod.ListingName,
		SourceSystem:    prod.SourceSystem,
		State:           prod.State,
		Distribution:    prod.Distribution,
		Visibility:      prod.Visibility,
		DomainSlug:      nullableText(prod.DomainSlug),
		DomainName:      nullableText(prod.DomainName),
		PublishedOn:     nullableTime(prod.PublishedOn),
		SourceUpdatedAt: nullableTime(prod.SourceUpdatedAt),
		UpdatedAt:       prod.UpdatedAt.Time.UTC().Format(time.RFC3339),
		IsStale:         prod.DeletedInSourceAt.Valid,
		Definition: MarketplaceProductDefinition{
			Title:           prod.Title,
			Subtitle:        prod.Subtitle,
			Description:     prod.Description,
			OwnerName:       nullableText(prod.OwnerName),
			ApproverContact: nullableText(prod.ApproverContact),
			SupportContact:  nullableText(prod.SupportContact),
			Categories:      nonNilStrings(prod.Categories),
			BusinessNeeds:   nonNilStrings(prod.BusinessNeeds),
			DataAttributes:  rawOrEmptyObject(prod.DataAttributes),
			PublishedOn:     nullableTime(prod.PublishedOn),
		},
		DqMetrics:      dqMetrics,
		LineageSummary: lineageSummary,
		SampleQueries:  sampleQueries,
		Dictionary:     dictionary,
		Assets:         assets,
	}

	WriteJSON(w, http.StatusOK, detail)
}

func (s *Server) buildMarketplaceLineageGraph(ctx context.Context, memberIDs []pgtype.UUID) lineageGraphDTO {
	if len(memberIDs) == 0 {
		return lineageGraphDTO{Nodes: []graphNodeDTO{}, Edges: []graphEdgeDTO{}, ColumnEdges: []graphColumnEdgeDTO{}, Truncated: false}
	}
	// Collect member assets + 1-hop upstream/downstream neighbor IDs safely.
	idSet := map[string]pgtype.UUID{}
	for _, id := range memberIDs {
		idSet[uuid.UUID(id.Bytes).String()] = id
	}

	// Fetch 1-hop upstream/downstream edges touching any member asset.
	rows, err := s.pool.Query(ctx, `
		SELECT source_asset_id, target_asset_id, edge_source
		FROM lineage_edges
		WHERE source_asset_id = ANY($1::uuid[]) OR target_asset_id = ANY($1::uuid[])
		LIMIT 1000`, memberIDs)
	type rawEdge struct {
		src, tgt pgtype.UUID
		source   string
	}
	rawEdges := make([]rawEdge, 0)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var re rawEdge
			if serr := rows.Scan(&re.src, &re.tgt, &re.source); serr == nil {
				rawEdges = append(rawEdges, re)
				if len(idSet) < maxGraphNodes {
					idSet[uuid.UUID(re.src.Bytes).String()] = re.src
				}
				if len(idSet) < maxGraphNodes {
					idSet[uuid.UUID(re.tgt.Bytes).String()] = re.tgt
				}
			}
		}
	}

	allIDs := make([]pgtype.UUID, 0, len(idSet))
	for _, id := range idSet {
		allIDs = append(allIDs, id)
	}
	memberLookup := map[string]bool{}
	for _, id := range memberIDs {
		memberLookup[uuid.UUID(id.Bytes).String()] = true
	}

	// Load safe node metadata (NEVER ddl/code/grants).
	nodeRows, err := s.pool.Query(ctx, `
		SELECT ca.id, ca.asset_key, ca.name, ca.asset_type, ca.platform,
		       ca.service_name, ca.database_name, ca.schema_name,
		       ca.domain_id, d.slug, d.name, ca.certification_status, ca.tier, ca.source_origin
		FROM catalog_assets ca
		LEFT JOIN domains d ON d.id = ca.domain_id
		WHERE ca.id = ANY($1::uuid[])
		ORDER BY ca.name ASC`, allIDs)
	nodes := make([]graphNodeDTO, 0, len(allIDs))
	nodeIdx := map[string]int{}
	if err == nil {
		defer nodeRows.Close()
		for nodeRows.Next() {
			var (
				id                                                                     pgtype.UUID
				assetKey, name, assetType, platform, svcName, dbName, schName, cert    string
				domainID                                                               pgtype.UUID
				domainSlug, domainName, tier                                           pgtype.Text
				srcOrigin                                                              []string
			)
			if serr := nodeRows.Scan(&id, &assetKey, &name, &assetType, &platform, &svcName, &dbName, &schName, &domainID, &domainSlug, &domainName, &cert, &tier, &srcOrigin); serr != nil {
				continue
			}
			idStr := uuid.UUID(id.Bytes).String()
			lvl := 1
			if memberLookup[idStr] {
				lvl = 0
			}
			dto := graphNodeDTO{
				ID:                  idStr,
				AssetKey:            assetKey,
				Name:                name,
				AssetType:           assetType,
				Platform:            platform,
				SourceOrigin:        nonNilStrings(srcOrigin),
				ServiceName:         svcName,
				DatabaseName:        dbName,
				SchemaName:          schName,
				Level:               lvl,
				Columns:             []graphColumnDTO{},
				CertificationStatus: cert,
				Tier:                nullableText(tier),
			}
			if domainID.Valid {
				s := uuid.UUID(domainID.Bytes).String()
				dto.DomainID = &s
			}
			dto.DomainSlug = nullableText(domainSlug)
			dto.DomainName = nullableText(domainName)
			nodeIdx[idStr] = len(nodes)
			nodes = append(nodes, dto)
		}
	}

	// Attach columns (names + data types only).
	colRows, err := s.pool.Queries.ListCatalogColumnsForAssets(ctx, allIDs)
	if err == nil {
		for _, c := range colRows {
			idStr := uuid.UUID(c.AssetID.Bytes).String()
			if idx, ok := nodeIdx[idStr]; ok {
				nodes[idx].Columns = append(nodes[idx].Columns, graphColumnDTO{
					Name:     c.Name,
					DataType: nullableText(c.DataType),
				})
			}
		}
	}

	// Deduplicate edges with priority-ordered edge_sources[].
	priority := map[string]int{
		"dbt":                      5,
		"snowflake_ddl":            4,
		"snowflake_semantic_view":  4,
		"snowflake_dependency":     3,
		"query_history":            2,
		"snowflake_access_history": 2,
		"snowflake_get_lineage":    1,
	}
	sortSources := func(set map[string]struct{}) []string {
		out := make([]string, 0, len(set))
		for src := range set {
			if src != "" {
				out = append(out, src)
			}
		}
		sort.Slice(out, func(i, j int) bool {
			pi, pj := priority[out[i]], priority[out[j]]
			if pi != pj {
				return pi > pj
			}
			return out[i] < out[j]
		})
		return out
	}

	type edgeAcc struct {
		from, to string
		winner   string
		sources  map[string]struct{}
	}
	edgeMap := map[string]*edgeAcc{}
	edgeOrder := make([]string, 0)
	allSourcesSet := map[string]struct{}{}
	for _, re := range rawEdges {
		f := uuid.UUID(re.src.Bytes).String()
		t := uuid.UUID(re.tgt.Bytes).String()
		if _, ok := nodeIdx[f]; !ok {
			continue
		}
		if _, ok := nodeIdx[t]; !ok {
			continue
		}
		if re.source != "" {
			allSourcesSet[re.source] = struct{}{}
		}
		k := f + "->" + t
		acc, exists := edgeMap[k]
		if !exists {
			acc = &edgeAcc{from: f, to: t, winner: re.source, sources: map[string]struct{}{}}
			edgeMap[k] = acc
			edgeOrder = append(edgeOrder, k)
		}
		if re.source != "" {
			acc.sources[re.source] = struct{}{}
		}
		if priority[re.source] > priority[acc.winner] {
			acc.winner = re.source
		}
	}
	edges := make([]graphEdgeDTO, 0, len(edgeOrder))
	for _, k := range edgeOrder {
		acc := edgeMap[k]
		edges = append(edges, graphEdgeDTO{
			From:        acc.from,
			To:          acc.to,
			EdgeSource:  acc.winner,
			EdgeSources: sortSources(acc.sources),
		})
	}

	// Column edges among visible nodes.
	colEdges := make([]graphColumnEdgeDTO, 0)
	if ceRows, cerr := s.pool.Queries.ListLineageColumnEdgesInGraph(ctx, allIDs); cerr == nil {
		type ceAcc struct {
			from, fromCol, to, toCol, transform, winner string
			sources                                     map[string]struct{}
		}
		ceMap := map[string]*ceAcc{}
		ceOrder := make([]string, 0)
		for _, ce := range ceRows {
			f := uuid.UUID(ce.FromAssetID.Bytes).String()
			t := uuid.UUID(ce.ToAssetID.Bytes).String()
			if ce.EdgeSource != "" {
				allSourcesSet[ce.EdgeSource] = struct{}{}
			}
			k := f + "::" + strings.ToLower(ce.FromColumn) + "->" + t + "::" + strings.ToLower(ce.ToColumn)
			acc, exists := ceMap[k]
			if !exists {
				acc = &ceAcc{
					from: f, fromCol: ce.FromColumn, to: t, toCol: ce.ToColumn,
					transform: ce.Transform, winner: ce.EdgeSource, sources: map[string]struct{}{},
				}
				ceMap[k] = acc
				ceOrder = append(ceOrder, k)
			}
			if ce.EdgeSource != "" {
				acc.sources[ce.EdgeSource] = struct{}{}
			}
			if priority[ce.EdgeSource] > priority[acc.winner] {
				acc.winner = ce.EdgeSource
				acc.transform = ce.Transform
			}
		}
		for _, k := range ceOrder {
			acc := ceMap[k]
			colEdges = append(colEdges, graphColumnEdgeDTO{
				From:        acc.from,
				FromCol:     acc.fromCol,
				To:          acc.to,
				ToCol:       acc.toCol,
				Transform:   acc.transform,
				EdgeSource:  acc.winner,
				EdgeSources: sortSources(acc.sources),
			})
		}
	}

	return lineageGraphDTO{
		Nodes:       nodes,
		Edges:       edges,
		ColumnEdges: colEdges,
		Truncated:   len(idSet) >= maxGraphNodes,
		LineageMeta: &lineageMetaDTO{
			SourcesAvailable:        sortSources(allSourcesSet),
			AccountUsageLatencyNote: "Snowflake ACCOUNT_USAGE lineage sources (OBJECT_DEPENDENCIES, QUERY_HISTORY, ACCESS_HISTORY) typically have 45 minutes to 3 hours of metadata latency.",
		},
	}
}

func (s *Server) handleGetMarketplaceProductLineage(w http.ResponseWriter, r *http.Request) {
	prod, ok := s.resolveAccessibleProduct(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	assetRows, err := s.pool.Queries.ListMarketplaceProductAssets(ctx, prod.ID)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load product assets")
		return
	}
	memberIDs := make([]pgtype.UUID, 0, len(assetRows))
	for _, a := range assetRows {
		memberIDs = append(memberIDs, a.AssetID)
	}
	graph := s.buildMarketplaceLineageGraph(ctx, memberIDs)
	focusID := ""
	if len(memberIDs) > 0 {
		focusID = uuid.UUID(memberIDs[0].Bytes).String()
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"product_slug":   prod.Slug,
		"focus_asset_id": focusID,
		"graph":          graph,
	})
}

func (s *Server) handleGetMarketplaceProductSampleData(w http.ResponseWriter, r *http.Request) {
	prod, ok := s.resolveAccessibleProduct(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	assetRows, err := s.pool.Queries.ListMarketplaceProductAssets(ctx, prod.ID)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load product assets")
		return
	}
	type assetSampleEntry struct {
		AssetID    string        `json:"asset_id"`
		FQN        string        `json:"fqn"`
		Name       string        `json:"name"`
		Role       string        `json:"role"`
		SampleData sampleDataDTO `json:"sample_data"`
	}
	out := make([]assetSampleEntry, 0, len(assetRows))
	for _, a := range assetRows {
		if a.Role != "primary" {
			continue
		}
		aid := uuid.UUID(a.AssetID.Bytes)
		sd, serr := s.loadRedactedSampleData(ctx, aid)
		if serr != nil {
			continue
		}
		out = append(out, assetSampleEntry{
			AssetID:    aid.String(),
			FQN:        a.Fqn,
			Name:       a.Name,
			Role:       a.Role,
			SampleData: sd,
		})
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"product_slug": prod.Slug,
		"assets":       out,
	})
}

// mergeManifestDataDictionary extracts consumer-safe object & column metadata from
// Snowflake's listing data_dictionary (stored inside data_products.manifest) when
// featured objects are not yet mounted/scanned in catalog_assets. Never exposes
// raw DDL, code, or grants.
func mergeManifestDataDictionary(
	rawManifest []byte,
	knownAssetKeys map[string]bool,
	assets *[]MarketplaceProductAsset,
	dictionary *[]MarketplaceDictionaryAsset,
) {
	if len(rawManifest) == 0 {
		return
	}
	var manifest map[string]any
	if err := json.Unmarshal(rawManifest, &manifest); err != nil {
		return
	}
	dd, ok := manifest["data_dictionary"].(map[string]any)
	if !ok || len(dd) == 0 {
		return
	}

	strVal := func(m map[string]any, keys ...string) string {
		for _, k := range keys {
			if v, exists := m[k]; exists && v != nil {
				if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
					return strings.TrimSpace(s)
				}
			}
		}
		return ""
	}

	var objLists []struct {
		defaultDB string
		list      []any
	}
	if featured, ok := dd["featured"].(map[string]any); ok {
		if objs, ok := featured["objects"].([]any); ok {
			objLists = append(objLists, struct {
				defaultDB string
				list      []any
			}{defaultDB: strVal(featured, "database", "database_name"), list: objs})
		}
	}
	if objs, ok := dd["objects"].([]any); ok {
		objLists = append(objLists, struct {
			defaultDB string
			list      []any
		}{defaultDB: strVal(dd, "database", "database_name"), list: objs})
	}

	seenDict := map[string]bool{}
	for _, d := range *dictionary {
		seenDict[strings.ToLower(d.AssetFQN)] = true
		parts := strings.Split(strings.ToLower(d.AssetFQN), ".")
		if len(parts) >= 3 {
			seenDict[strings.Join(parts[len(parts)-3:], ".")] = true
		}
	}

	for _, group := range objLists {
		for _, rawObj := range group.list {
			obj, ok := rawObj.(map[string]any)
			if !ok {
				continue
			}
			db := strVal(obj, "database", "database_name")
			if db == "" {
				db = group.defaultDB
			}
			sch := strVal(obj, "schema", "schema_name")
			name := strVal(obj, "name", "object_name", "table_name")
			if name == "" {
				continue
			}
			parts := make([]string, 0, 3)
			if db != "" {
				parts = append(parts, strings.ToLower(db))
			}
			if sch != "" {
				parts = append(parts, strings.ToLower(sch))
			}
			parts = append(parts, strings.ToLower(name))
			fqn := strings.Join(parts, ".")
			if seenDict[fqn] {
				continue
			}
			seenDict[fqn] = true

			domainType := strings.ToLower(strVal(obj, "domain", "type", "object_type"))
			switch domainType {
			case "semantic view", "semantic_view":
				domainType = "semantic_view"
			case "view", "materialized view":
				domainType = "view"
			default:
				domainType = "table"
			}
			desc := strVal(obj, "description", "comment")

			if !knownAssetKeys[fqn] {
				knownAssetKeys[fqn] = true
				*assets = append(*assets, MarketplaceProductAsset{
					ID:          "",
					FQN:         fqn,
					Name:        name,
					AssetType:   domainType,
					Platform:    "snowflake",
					Role:        "reference",
					Description: desc,
					DqStatus:    "not_run",
				})
			}

			cols := make([]marketplaceDictionaryColumn, 0)
			if rawCols, ok := obj["columns"].([]any); ok {
				for _, rc := range rawCols {
					cm, ok := rc.(map[string]any)
					if !ok {
						continue
					}
					cname := strVal(cm, "name", "column_name")
					if cname == "" {
						continue
					}
					var dt *string
					if dts := strVal(cm, "data_type", "type"); dts != "" {
						dt = &dts
					}
					cols = append(cols, marketplaceDictionaryColumn{
						Name:          cname,
						DataType:      dt,
						Description:   strVal(cm, "description", "comment"),
						IsPrimaryKey:  false,
						IsMasked:      false,
						GlossaryTerms: []marketplaceGlossaryTermRef{},
					})
				}
			}

			*dictionary = append(*dictionary, MarketplaceDictionaryAsset{
				AssetID:   "",
				AssetFQN:  fqn,
				AssetName: name,
				Columns:   cols,
			})
		}
	}
}
