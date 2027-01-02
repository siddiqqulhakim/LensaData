package httpapi

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"lensadata/backend/internal/auth"
	sqlcdb "lensadata/backend/internal/db"
)

var fqnRe = regexp.MustCompile(`^[a-z0-9_$-]+(\.[a-z0-9_$-]+){3}$`)

const (
	defaultListLimit = 25
	maxListLimit     = 100
	defaultDepth     = 5
	maxDepth         = 10
)

// catalogScope is the set of domains a user may read.
type catalogScope struct {
	includeAll bool
	domainIDs  []pgtype.UUID
	domainSet  map[uuid.UUID]struct{}
}

func (s *Server) catalogScopeFor(user *auth.DBUser) (catalogScope, bool) {
	return s.scopeForPerms(user, "catalog:read", "metadata:read")
}

func (s *catalogScope) allows(domainID pgtype.UUID) bool {
	if s.includeAll {
		return true
	}
	if !domainID.Valid {
		return false
	}
	_, ok := s.domainSet[uuid.UUID(domainID.Bytes)]
	return ok
}

// requireCatalogAccess enforces metadata:read in at least one domain; writes 403 otherwise.
func (s *Server) requireCatalogAccess(w http.ResponseWriter, r *http.Request) (*auth.DBUser, catalogScope, bool) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, "unauthenticated", "A valid session is required")
		return nil, catalogScope{}, false
	}
	scope, allowed := s.catalogScopeFor(user)
	if !allowed {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Missing required permission: metadata:read")
		return nil, catalogScope{}, false
	}
	return user, scope, true
}

type catalogAssetItem struct {
	ID                  string   `json:"id"`
	AssetKey            string   `json:"asset_key"`
	FQN                 string   `json:"fqn"`
	ServiceName         string   `json:"service_name"`
	Name                string   `json:"name"`
	Platform            string   `json:"platform"`
	DatabaseName        string   `json:"database_name"`
	SchemaName          string   `json:"schema_name"`
	AssetType           string   `json:"asset_type"`
	DomainID            *string  `json:"domain_id"`
	DomainSlug          *string  `json:"domain_slug"`
	DomainName          *string  `json:"domain_name"`
	Description         string   `json:"description"`
	SourceOrigin        []string `json:"source_origin"`
	Tags                []string `json:"tags"`
	Materialization     *string  `json:"materialization"`
	LatestRunStatus     *string  `json:"latest_run_status"`
	LatestRunDuration   *float64 `json:"latest_run_duration_ms"`
	LatestRunAt         *string  `json:"latest_run_at"`
	ColumnCount         int      `json:"column_count"`
	CertificationStatus string   `json:"certification_status"`
	Tier                *string  `json:"tier"`
	HasPii              bool     `json:"has_pii"`
	OwnerName           *string  `json:"owner_name"`
	OwnerUserID         *string  `json:"owner_user_id"`
	OwnerSource         string   `json:"owner_source"`
	StewardName         *string  `json:"steward_name"`
	StewardUserID       *string  `json:"steward_user_id"`
	StewardSource       string   `json:"steward_source"`
	IsSecure            bool     `json:"is_secure"`
	PolicyCount         int      `json:"policy_count"`
	SimilarityScore     *float64 `json:"similarity_score,omitempty"`
}

func parseCSVParam(raw string, upper bool) []string {
	if strings.TrimSpace(raw) == "" {
		return []string{}
	}
	parts := strings.Split(raw, ",")
	seen := make(map[string]struct{}, len(parts))
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		v := strings.TrimSpace(p)
		if v == "" {
			continue
		}
		if upper {
			v = strings.ToUpper(v)
		} else {
			v = strings.ToLower(v)
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}

func toListParams(r *http.Request, scope catalogScope) (sqlcdb.ListCatalogAssetsParams, sqlcdb.ListCatalogAssetsILikeParams, int, int, error) {
	q := r.URL.Query()
	lim := defaultListLimit
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return sqlcdb.ListCatalogAssetsParams{}, sqlcdb.ListCatalogAssetsILikeParams{}, 0, 0, errors.New("invalid limit")
		}
		if n > maxListLimit {
			n = maxListLimit
		}
		lim = n
	}
	off := 0
	if v := q.Get("offset"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return sqlcdb.ListCatalogAssetsParams{}, sqlcdb.ListCatalogAssetsILikeParams{}, 0, 0, errors.New("invalid offset")
		}
		off = n
	}
	sortBy := q.Get("sort")
	switch sortBy {
	case "", "asset_key", "relevance":
		sortBy = "asset_key"
	case "name", "updated_at", "columns_desc":
	default:
		return sqlcdb.ListCatalogAssetsParams{}, sqlcdb.ListCatalogAssetsILikeParams{}, 0, 0, errors.New("invalid sort")
	}
	qText := strings.Join(strings.Fields(strings.TrimSpace(q.Get("q"))), " ")
	parseBoolParam := func(key string) pgtype.Bool {
		if v := strings.ToLower(strings.TrimSpace(q.Get(key))); v == "true" || v == "false" {
			return pgtype.Bool{Bool: v == "true", Valid: true}
		}
		return pgtype.Bool{}
	}
	base := sqlcdb.ListCatalogAssetsParams{
		IncludeAll:     scope.includeAll,
		DomainIds:      scope.domainIDs,
		Q:              pgtype.Text{String: qText, Valid: qText != ""},
		DomainSlugs:    parseCSVParam(q.Get("domain"), false),
		AssetTypes:     parseCSVParam(q.Get("asset_type"), false),
		Platforms:      parseCSVParam(q.Get("platform"), false),
		Services:       parseCSVParam(q.Get("service"), false),
		DatabaseNames:  parseCSVParam(q.Get("database"), false),
		SchemaNames:    parseCSVParam(q.Get("schema"), false),
		DataProducts:   parseCSVParam(q.Get("data_product"), false),
		RunStatuses:    parseCSVParam(q.Get("run_status"), false),
		Tags:           parseCSVParam(q.Get("tag"), false),
		Certifications: parseCSVParam(q.Get("certification"), false),
		Tiers:          parseCSVParam(q.Get("tier"), false),
		Owners:         parseCSVParam(q.Get("owner"), false),
		GlossaryTerms:  parseCSVParam(q.Get("glossary_term"), false),
		Pii:            parseBoolParam("pii"),
		HasPolicy:      parseBoolParam("has_policy"),
		PolicyKinds:    parseCSVParam(q.Get("policy_kind"), true),
		IsSecure:       parseBoolParam("is_secure"),
		Sort:           sortBy,
		Lim:            int32(lim),
		Off:            int32(off),
	}
	return base, sqlcdb.ListCatalogAssetsILikeParams(base), lim, off, nil
}

func (s *Server) handleCatalogAssets(w http.ResponseWriter, r *http.Request) {
	_, scope, ok := s.requireCatalogAccess(w, r)
	if !ok {
		return
	}
	params, ilikeParams, lim, off, err := toListParams(r, scope)
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	searchMode, merr := parseSearchMode(r.URL.Query().Get("search_mode"))
	if merr != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", merr.Error())
		return
	}

	ctx := r.Context()
	if params.Q.Valid && searchMode != "lexical" && (params.Sort == "" || params.Sort == "asset_key") {
		items, total, effectiveMode, handled, herr := s.searchCatalogAssetsHybrid(ctx, params, ilikeParams, searchMode, lim, off)
		if herr != nil {
			s.logger.Error("catalog_hybrid_search_failed", "request_id", RequestIDFromContext(ctx), "error", herr)
		} else if handled {
			WriteJSON(w, http.StatusOK, map[string]any{
				"assets":      items,
				"total":       total,
				"limit":       lim,
				"offset":      off,
				"search_mode": effectiveMode,
			})
			return
		}
	}

	rows, total, usedFallback, err := s.listCatalogAssets(ctx, params, ilikeParams)
	if err != nil {
		s.logger.Error("catalog_list_failed", "request_id", RequestIDFromContext(ctx), "error", err)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to list catalog assets")
		return
	}
	items := make([]catalogAssetItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, toCatalogAssetItem(row))
	}
	resp := map[string]any{
		"assets": items,
		"total":  total,
		"limit":  lim,
		"offset": off,
	}
	if usedFallback {
		resp["search_mode"] = "ilike_fallback"
	} else if params.Q.Valid {
		resp["search_mode"] = "lexical"
	}
	WriteJSON(w, http.StatusOK, resp)
}

func (s *Server) listCatalogAssets(ctx context.Context, p sqlcdb.ListCatalogAssetsParams, ip sqlcdb.ListCatalogAssetsILikeParams) ([]sqlcdb.ListCatalogAssetsRow, int, bool, error) {
	rows, err := s.pool.Queries.ListCatalogAssets(ctx, p)
	if err == nil {
		total, cerr := s.pool.Queries.CountCatalogAssets(ctx, sqlcdb.CountCatalogAssetsParams{
			IncludeAll: p.IncludeAll, DomainIds: p.DomainIds, Q: p.Q, DomainSlugs: p.DomainSlugs,
			AssetTypes: p.AssetTypes, Platforms: p.Platforms, Services: p.Services, DatabaseNames: p.DatabaseNames,
			SchemaNames: p.SchemaNames, DataProducts: p.DataProducts, RunStatuses: p.RunStatuses, Tags: p.Tags,
			Certifications: p.Certifications, Tiers: p.Tiers, Owners: p.Owners, GlossaryTerms: p.GlossaryTerms,
			Pii: p.Pii, HasPolicy: p.HasPolicy, PolicyKinds: p.PolicyKinds, IsSecure: p.IsSecure,
		})
		if cerr != nil {
			return nil, 0, false, cerr
		}
		return rows, int(total), false, nil
	}
	// Fallback to ILIKE when the BM25 index/operator is unavailable.
	s.logger.Info("catalog_search_fallback_ilike", "error", err)
	ilikeRows, err := s.pool.Queries.ListCatalogAssetsILike(ctx, ip)
	if err != nil {
		return nil, 0, true, err
	}
	total, err := s.pool.Queries.CountCatalogAssetsILike(ctx, sqlcdb.CountCatalogAssetsILikeParams{
		IncludeAll: ip.IncludeAll, DomainIds: ip.DomainIds, Q: ip.Q, DomainSlugs: ip.DomainSlugs,
		AssetTypes: ip.AssetTypes, Platforms: ip.Platforms, Services: ip.Services, DatabaseNames: ip.DatabaseNames,
		SchemaNames: ip.SchemaNames, DataProducts: ip.DataProducts, RunStatuses: ip.RunStatuses, Tags: ip.Tags,
		Certifications: ip.Certifications, Tiers: ip.Tiers, Owners: ip.Owners, GlossaryTerms: ip.GlossaryTerms,
		Pii: ip.Pii, HasPolicy: ip.HasPolicy, PolicyKinds: ip.PolicyKinds, IsSecure: ip.IsSecure,
	})
	if err != nil {
		return nil, 0, true, err
	}
	out := make([]sqlcdb.ListCatalogAssetsRow, 0, len(ilikeRows))
	for _, r := range ilikeRows {
		out = append(out, sqlcdb.ListCatalogAssetsRow(r))
	}
	return out, int(total), true, nil
}

func toCatalogAssetItem(r sqlcdb.ListCatalogAssetsRow) catalogAssetItem {
	return catalogAssetItem{
		ID:                  uuid.UUID(r.ID.Bytes).String(),
		AssetKey:            r.AssetKey,
		FQN:                 r.AssetKey,
		ServiceName:         r.ServiceName,
		Name:                r.Name,
		Platform:            r.Platform,
		DatabaseName:        r.DatabaseName,
		SchemaName:          r.SchemaName,
		AssetType:           r.AssetType,
		DomainID:            uuidPtrFromPg(r.DomainID),
		DomainSlug:          nullableText(r.DomainSlug),
		DomainName:          nullableText(r.DomainName),
		Description:         r.Description,
		SourceOrigin:        nonNilStrings(r.SourceOrigin),
		Tags:                nonNilStrings(r.Tags),
		Materialization:     nullableText(r.Materialization),
		LatestRunStatus:     nullableText(r.LatestRunStatus),
		LatestRunDuration:   nullableFloat(r.LatestRunDurationMs),
		LatestRunAt:         nullableTime(r.LatestRunAt),
		ColumnCount:         int(r.ColumnCount),
		CertificationStatus: r.CertificationStatus,
		Tier:                nullableText(r.Tier),
		HasPii:              r.HasPii,
		OwnerName:           nullableText(r.OwnerName),
		OwnerUserID:         uuidPtrFromPg(r.OwnerUserID),
		OwnerSource:         r.OwnerSource,
		StewardName:         nullableText(r.StewardName),
		StewardUserID:       uuidPtrFromPg(r.StewardUserID),
		StewardSource:       r.StewardSource,
		IsSecure:            r.IsSecure,
		PolicyCount:         int(r.PolicyCount),
	}
}

func (s *Server) handleCatalogSummary(w http.ResponseWriter, r *http.Request) {
	_, scope, ok := s.requireCatalogAccess(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	byType, err := s.pool.Queries.CatalogSummaryByType(ctx, sqlcdb.CatalogSummaryByTypeParams{
		IncludeAll: scope.includeAll, DomainIds: scope.domainIDs,
	})
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load summary")
		return
	}
	byDomain, err := s.pool.Queries.CatalogSummaryByDomain(ctx, sqlcdb.CatalogSummaryByDomainParams{
		IncludeAll: scope.includeAll, DomainIds: scope.domainIDs,
	})
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load summary")
		return
	}
	total := 0
	typesOut := make([]map[string]any, 0, len(byType))
	for _, t := range byType {
		total += int(t.Count)
		typesOut = append(typesOut, map[string]any{"asset_type": t.AssetType, "count": t.Count})
	}
	domainsOut := make([]map[string]any, 0, len(byDomain))
	for _, d := range byDomain {
		domainsOut = append(domainsOut, map[string]any{
			"domain_id":   uuid.UUID(d.DomainID.Bytes).String(),
			"domain_slug": d.Slug,
			"domain_name": d.Name,
			"count":       d.Count,
		})
	}
	var lastIngest any
	if run, err := s.pool.Queries.GetLastIngestionRun(ctx); err == nil {
		lastIngest = map[string]any{
			"run_id":          run.RunID,
			"status":          run.Status,
			"finished_at":     nullableTime(run.FinishedAt),
			"assets_upserted": run.AssetsUpserted,
			"edges_upserted":  run.EdgesUpserted,
		}
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"assets_total":   total,
		"by_type":        typesOut,
		"by_domain":      domainsOut,
		"last_ingestion": lastIngest,
	})
}
