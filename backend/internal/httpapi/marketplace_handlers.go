package httpapi

import (
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"slices"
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

func (s *Server) handleListMarketplaceProducts(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, "unauthenticated", "A valid session is required")
		return
	}
	ctx := r.Context()
	ms := s.marketplaceScopeFor(user)
	if !ms.canRead {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Missing required permission: marketplace:read")
		return
	}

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
	if !ms.canRead {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Missing required permission: marketplace:read")
		return sqlcdb.GetMarketplaceProductBySlugRow{}, false
	}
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
	for _, a := range assetRows {
		idStr := uuid.UUID(a.AssetID.Bytes).String()
		memberIDs = append(memberIDs, a.AssetID)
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
	slices.Sort(dimNames)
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
		sampleQueries = append(sampleQueries, MarketplaceSampleQuery{
			ID:             uuid.UUID(qr.ID.Bytes).String(),
			AssetID:        uuidPtrFromPg(qr.AssetID),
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

func (s *Server) handleGetMarketplaceProductLineage(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, "unauthenticated", "A valid session is required")
		return
	}
	if _, allowed := s.scopeForPerms(user, "marketplace:lineage:read", "admin:manage"); !allowed {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Missing required permission: marketplace:lineage:read")
		return
	}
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
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, "unauthenticated", "A valid session is required")
		return
	}
	if _, allowed := s.scopeForPerms(user, "marketplace:sample_data:read", "admin:manage"); !allowed {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Missing required permission: marketplace:sample_data:read")
		return
	}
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
