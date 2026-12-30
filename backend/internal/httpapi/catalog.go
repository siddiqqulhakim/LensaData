package httpapi

import (
	"context"
	"regexp"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"lensadata/backend/internal/auth"
	"lensadata/backend/internal/authz"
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
	if authz.Can(user.Subject, "metadata:read", nil) {
		return catalogScope{includeAll: true}, true
	}
	scope := catalogScope{domainSet: map[uuid.UUID]struct{}{}}
	for _, b := range user.Subject.Bindings {
		if b.DomainID == nil {
			continue
		}
		for _, p := range user.Subject.RolePermissions[b.Role] {
			if p == "metadata:read" {
				did := *b.DomainID
				if _, ok := scope.domainSet[did]; !ok {
					scope.domainSet[did] = struct{}{}
					scope.domainIDs = append(scope.domainIDs, pgUUID(did))
				}
				break
			}
		}
	}
	if len(scope.domainIDs) == 0 {
		return catalogScope{}, false
	}
	return scope, true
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
	ID                 string   `json:"id"`
	AssetKey           string   `json:"asset_key"`
	FQN                string   `json:"fqn"`
	ServiceName        string   `json:"service_name"`
	Name               string   `json:"name"`
	Platform           string   `json:"platform"`
	DatabaseName       string   `json:"database_name"`
	SchemaName         string   `json:"schema_name"`
	AssetType          string   `json:"asset_type"`
	DomainID           *string  `json:"domain_id"`
	DomainSlug         *string  `json:"domain_slug"`
	DomainName         *string  `json:"domain_name"`
	Description        string   `json:"description"`
	SourceOrigin       []string `json:"source_origin"`
	Tags               []string `json:"tags"`
	Materialization    *string  `json:"materialization"`
	LatestRunStatus    *string  `json:"latest_run_status"`
	LatestRunDuration  *float64 `json:"latest_run_duration_ms"`
	LatestRunAt        *string  `json:"latest_run_at"`
	ColumnCount        int      `json:"column_count"`
	CertificationStatus string  `json:"certification_status"`
	Tier                *string `json:"tier"`
	HasPii              bool    `json:"has_pii"`
	OwnerName           *string `json:"owner_name"`
	OwnerUserID         *string `json:"owner_user_id"`
	OwnerSource         string  `json:"owner_source"`
	StewardName         *string `json:"steward_name"`
	StewardUserID       *string `json:"steward_user_id"`
	StewardSource       string  `json:"steward_source"`
	IsSecure            bool    `json:"is_secure"`
	PolicyCount         int     `json:"policy_count"`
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
	sort := q.Get("sort")
	switch sort {
	case "", "asset_key":
		sort = "asset_key"
	case "name", "updated_at":
	default:
		return sqlcdb.ListCatalogAssetsParams{}, sqlcdb.ListCatalogAssetsILikeParams{}, 0, 0, errors.New("invalid sort")
	}
	text := func(key string) pgtype.Text {
		v := strings.TrimSpace(q.Get(key))
		if key == "q" {
			v = strings.Join(strings.Fields(v), " ")
		}
		return pgtype.Text{String: v, Valid: v != ""}
	}
	var pii pgtype.Bool
	if v := strings.ToLower(strings.TrimSpace(q.Get("pii"))); v == "true" || v == "false" {
		pii = pgtype.Bool{Bool: v == "true", Valid: true}
	}
	var hasPolicy pgtype.Bool
	if v := strings.ToLower(strings.TrimSpace(q.Get("has_policy"))); v == "true" || v == "false" {
		hasPolicy = pgtype.Bool{Bool: v == "true", Valid: true}
	}
	var isSecure pgtype.Bool
	if v := strings.ToLower(strings.TrimSpace(q.Get("is_secure"))); v == "true" || v == "false" {
		isSecure = pgtype.Bool{Bool: v == "true", Valid: true}
	}
	base := sqlcdb.ListCatalogAssetsParams{
		IncludeAll:    scope.includeAll,
		DomainIds:     scope.domainIDs,
		Q:             text("q"),
		DomainSlug:    text("domain"),
		AssetType:     text("asset_type"),
		Platform:      text("platform"),
		Service:       pgtype.Text{String: strings.ToLower(strings.TrimSpace(q.Get("service"))), Valid: strings.TrimSpace(q.Get("service")) != ""},
		DatabaseName:  text("database"),
		SchemaName:    text("schema"),
		DataProduct:   text("data_product"),
		RunStatus:     text("run_status"),
		Tag:           text("tag"),
		Certification: text("certification"),
		Pii:           pii,
		HasPolicy:     hasPolicy,
		PolicyKind:    text("policy_kind"),
		IsSecure:      isSecure,
		Sort:          sort,
		Lim:           int32(lim),
		Off:           int32(off),
	}
	ilike := sqlcdb.ListCatalogAssetsILikeParams{
		IncludeAll:    base.IncludeAll,
		DomainIds:     base.DomainIds,
		Q:             base.Q,
		DomainSlug:    base.DomainSlug,
		AssetType:     base.AssetType,
		Platform:      base.Platform,
		Service:       base.Service,
		DatabaseName:  base.DatabaseName,
		SchemaName:    base.SchemaName,
		DataProduct:   base.DataProduct,
		RunStatus:     base.RunStatus,
		Tag:           base.Tag,
		Certification: base.Certification,
		Pii:           base.Pii,
		HasPolicy:     base.HasPolicy,
		PolicyKind:    base.PolicyKind,
		IsSecure:      base.IsSecure,
		Sort:          base.Sort,
		Lim:           base.Lim,
		Off:           base.Off,
	}
	return base, ilike, lim, off, nil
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

	ctx := r.Context()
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
	}
	WriteJSON(w, http.StatusOK, resp)
}

func (s *Server) listCatalogAssets(ctx context.Context, p sqlcdb.ListCatalogAssetsParams, ip sqlcdb.ListCatalogAssetsILikeParams) ([]catalogListItem, int, bool, error) {
	rows, err := s.pool.Queries.ListCatalogAssets(ctx, p)
	if err == nil {
		total, cerr := s.pool.Queries.CountCatalogAssets(ctx, sqlcdb.CountCatalogAssetsParams{
			IncludeAll: p.IncludeAll, DomainIds: p.DomainIds, Q: p.Q, DomainSlug: p.DomainSlug,
			AssetType: p.AssetType, Platform: p.Platform, Service: p.Service, DatabaseName: p.DatabaseName,
			SchemaName: p.SchemaName, DataProduct: p.DataProduct, RunStatus: p.RunStatus, Tag: p.Tag,
			Certification: p.Certification, Pii: p.Pii, HasPolicy: p.HasPolicy, PolicyKind: p.PolicyKind, IsSecure: p.IsSecure,
		})
		if cerr != nil {
			return nil, 0, false, cerr
		}
		out := make([]catalogListItem, 0, len(rows))
		for _, r := range rows {
			out = append(out, r)
		}
		return out, int(total), false, nil
	}
	// Fallback to ILIKE when the BM25 index/operator is unavailable.
	s.logger.Info("catalog_search_fallback_ilike", "error", err)
	ilikeRows, err := s.pool.Queries.ListCatalogAssetsILike(ctx, ip)
	if err != nil {
		return nil, 0, true, err
	}
	total, err := s.pool.Queries.CountCatalogAssetsILike(ctx, sqlcdb.CountCatalogAssetsILikeParams{
		IncludeAll: ip.IncludeAll, DomainIds: ip.DomainIds, Q: ip.Q, DomainSlug: ip.DomainSlug,
		AssetType: ip.AssetType, Platform: ip.Platform, Service: ip.Service, DatabaseName: ip.DatabaseName,
		SchemaName: ip.SchemaName, DataProduct: ip.DataProduct, RunStatus: ip.RunStatus, Tag: ip.Tag,
		Certification: ip.Certification, Pii: ip.Pii, HasPolicy: ip.HasPolicy, PolicyKind: ip.PolicyKind, IsSecure: ip.IsSecure,
	})
	if err != nil {
		return nil, 0, true, err
	}
	out := make([]catalogListItem, 0, len(ilikeRows))
	for _, r := range ilikeRows {
		out = append(out, fromIlikeRow(r))
	}
	return out, int(total), true, nil
}

// catalogListItem is the shared intermediate between BM25 and ILIKE rows.
type catalogListItem = sqlcdb.ListCatalogAssetsRow

func fromIlikeRow(r sqlcdb.ListCatalogAssetsILikeRow) catalogListItem {
	return sqlcdb.ListCatalogAssetsRow{
		ID: r.ID, AssetKey: r.AssetKey, Name: r.Name, Platform: r.Platform, ServiceName: r.ServiceName,
		DatabaseName: r.DatabaseName, SchemaName: r.SchemaName, AssetType: r.AssetType,
		DomainID: r.DomainID, DomainSlug: r.DomainSlug, DomainName: r.DomainName, Description: r.Description,
		SourceOrigin: r.SourceOrigin, Tags: r.Tags, Materialization: r.Materialization,
		LatestRunStatus: r.LatestRunStatus, LatestRunDurationMs: r.LatestRunDurationMs,
		LatestRunAt: r.LatestRunAt, ColumnCount: r.ColumnCount,
		CertificationStatus: r.CertificationStatus, Tier: r.Tier, HasPii: r.HasPii, OwnerName: r.OwnerName,
		OwnerUserID: r.OwnerUserID, OwnerSource: r.OwnerSource,
		StewardUserID: r.StewardUserID, StewardName: r.StewardName, StewardSource: r.StewardSource,
		IsSecure: r.IsSecure, PolicyCount: r.PolicyCount,
	}
}

func toCatalogAssetItem(r catalogListItem) catalogAssetItem {
	item := catalogAssetItem{
		ID:                  uuid.UUID(r.ID.Bytes).String(),
		AssetKey:            r.AssetKey,
		FQN:                 r.AssetKey,
		ServiceName:         r.ServiceName,
		Name:                r.Name,
		Platform:            r.Platform,
		DatabaseName:        r.DatabaseName,
		SchemaName:          r.SchemaName,
		AssetType:           r.AssetType,
		Description:         r.Description,
		SourceOrigin:        nonNilStrings(r.SourceOrigin),
		Tags:                nonNilStrings(r.Tags),
		ColumnCount:         int(r.ColumnCount),
		CertificationStatus: r.CertificationStatus,
		HasPii:              r.HasPii,
		OwnerSource:         r.OwnerSource,
		StewardSource:       r.StewardSource,
		IsSecure:            r.IsSecure,
		PolicyCount:         int(r.PolicyCount),
	}
	if r.Tier.Valid {
		t := r.Tier.String
		item.Tier = &t
	}
	if r.OwnerName.Valid {
		n := r.OwnerName.String
		item.OwnerName = &n
	}
	if r.OwnerUserID.Valid {
		id := uuid.UUID(r.OwnerUserID.Bytes).String()
		item.OwnerUserID = &id
	}
	if r.StewardName.Valid {
		n := r.StewardName.String
		item.StewardName = &n
	}
	if r.StewardUserID.Valid {
		id := uuid.UUID(r.StewardUserID.Bytes).String()
		item.StewardUserID = &id
	}
	if r.DomainID.Valid {
		id := uuid.UUID(r.DomainID.Bytes).String()
		item.DomainID = &id
	}
	if r.DomainSlug.Valid {
		s := r.DomainSlug.String
		item.DomainSlug = &s
	}
	if r.DomainName.Valid {
		n := r.DomainName.String
		item.DomainName = &n
	}
	if r.Materialization.Valid {
		s := r.Materialization.String
		item.Materialization = &s
	}
	if r.LatestRunStatus.Valid {
		s := r.LatestRunStatus.String
		item.LatestRunStatus = &s
	}
	if r.LatestRunDurationMs.Valid {
		v := r.LatestRunDurationMs.Float64
		item.LatestRunDuration = &v
	}
	if r.LatestRunAt.Valid {
		s := r.LatestRunAt.Time.UTC().Format(time.RFC3339)
		item.LatestRunAt = &s
	}
	return item
}

// --- Detail ---

type catalogColumnDTO struct {
	ID              string          `json:"id"`
	Name            string          `json:"name"`
	OrdinalPosition *int            `json:"ordinal_position"`
	DataType        *string         `json:"data_type"`
	Description     string          `json:"description"`
	Tags            []tagItemDTO    `json:"tags"`
	Meta            json.RawMessage `json:"meta"`
	IsNullable      *bool           `json:"is_nullable"`
	DefaultValue    *string         `json:"default_value"`
	IsPrimaryKey    bool            `json:"is_primary_key"`
	IsForeignKey    bool            `json:"is_foreign_key"`
	ForeignKeyRef   json.RawMessage `json:"foreign_key_ref"`
	IsMasked        bool            `json:"is_masked"`
	MaskingPolicies []string        `json:"masking_policies"`
}

type assetPolicyDTO struct {
	ID                string   `json:"id"`
	PolicyName        string   `json:"policy_name"`
	PolicyDB          string   `json:"policy_db"`
	PolicySchema      string   `json:"policy_schema"`
	PolicyFQN         string   `json:"policy_fqn"`
	PolicyKind        string   `json:"policy_kind"`
	RefColumnName     *string  `json:"ref_column_name"`
	RefArgColumnNames []string `json:"ref_arg_column_names"`
	TagDB             *string  `json:"tag_db"`
	TagSchema         *string  `json:"tag_schema"`
	TagName           *string  `json:"tag_name"`
	TagValue          *string  `json:"tag_value"`
	PolicyStatus      string   `json:"policy_status"`
	BodyExcerpt       *string  `json:"body_excerpt"`
	Source            string   `json:"source"`
	UpdatedAt         string   `json:"updated_at"`
}

type assetGrantDTO struct {
	ID          string  `json:"id"`
	GranteeName string  `json:"grantee_name"`
	GranteeType string  `json:"grantee_type"`
	Privilege   string  `json:"privilege"`
	GrantOption bool    `json:"grant_option"`
	GrantedBy   *string `json:"granted_by"`
	UpdatedAt   string  `json:"updated_at"`
}

type assetSecurityCounts struct {
	Total       int `json:"policy_count"`
	Masking     int `json:"masking_policy_count"`
	RowAccess   int `json:"row_access_policy_count"`
	Aggregation int `json:"aggregation_policy_count"`
	Projection  int `json:"projection_policy_count"`
	Privacy     int `json:"privacy_policy_count"`
	Other       int `json:"other_policy_count"`
	Grants      int `json:"grant_count"`
}

type lineageNodeDTO struct {
	AssetID    string  `json:"asset_id"`
	AssetKey   string  `json:"asset_key"`
	Name       string  `json:"name"`
	AssetType  string  `json:"asset_type"`
	DomainID   *string `json:"domain_id"`
	DomainSlug *string `json:"domain_slug"`
	DomainName *string `json:"domain_name"`
	Level      int     `json:"level"`
}

func (s *Server) handleCatalogAssetDetail(w http.ResponseWriter, r *http.Request) {
	_, scope, ok := s.requireCatalogAccess(w, r)
	if !ok {
		return
	}
	idStr := chi.URLParam(r, "id")
	assetID, err := uuid.Parse(idStr)
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid asset id")
		return
	}
	depth, ok := parseDepthParam(w, r)
	if !ok {
		return
	}
	s.writeAssetDetail(w, r, assetID, depth, scope)
}

// handleCatalogAssetByFQN resolves an asset by FQN (case-insensitive asset_key).
func (s *Server) handleCatalogAssetByFQN(w http.ResponseWriter, r *http.Request) {
	_, scope, ok := s.requireCatalogAccess(w, r)
	if !ok {
		return
	}
	rawFQN := chi.URLParam(r, "fqn")
	if decoded, err := url.PathUnescape(rawFQN); err == nil {
		rawFQN = decoded
	}
	fqn := strings.TrimSpace(rawFQN)
	if !fqnRe.MatchString(strings.ToLower(fqn)) {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid FQN (expected <service>.<database>.<schema>.<name>)")
		return
	}
	depth, ok := parseDepthParam(w, r)
	if !ok {
		return
	}
	row, err := s.pool.Queries.GetCatalogAssetByFQN(r.Context(), strings.ToLower(fqn))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Asset not found")
			return
		}
		s.logger.Error("catalog_detail_by_fqn_failed", "request_id", RequestIDFromContext(r.Context()), "error", err)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load asset")
		return
	}
	s.writeAssetDetail(w, r, uuid.UUID(row.ID.Bytes), depth, scope)
}

func parseDepthParam(w http.ResponseWriter, r *http.Request) (int, bool) {
	depth := defaultDepth
	if v := r.URL.Query().Get("depth"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid depth")
			return 0, false
		}
		if n > maxDepth {
			n = maxDepth
		}
		depth = n
	}
	return depth, true
}

func (s *Server) writeAssetDetail(w http.ResponseWriter, r *http.Request, assetID uuid.UUID, depth int, scope catalogScope) {
	ctx := r.Context()
	asset, err := s.pool.Queries.GetCatalogAsset(ctx, pgUUID(assetID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Asset not found")
			return
		}
		s.logger.Error("catalog_detail_failed", "request_id", RequestIDFromContext(ctx), "error", err)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load asset")
		return
	}
	if !scope.allows(asset.DomainID) {
		WriteError(w, r, http.StatusForbidden, "forbidden", "You do not have metadata:read access to this asset's domain")
		return
	}

	cols, err := s.pool.Queries.ListCatalogColumns(ctx, pgUUID(assetID))
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load columns")
		return
	}
	up, err := s.pool.Queries.UpstreamLineage(ctx, sqlcdb.UpstreamLineageParams{AssetID: pgUUID(assetID), MaxDepth: int32(depth)})
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load upstream lineage")
		return
	}
	down, err := s.pool.Queries.DownstreamLineage(ctx, sqlcdb.DownstreamLineageParams{AssetID: pgUUID(assetID), MaxDepth: int32(depth)})
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load downstream lineage")
		return
	}

	tagAssignments, _ := s.pool.Queries.ListTagAssignmentsForAsset(ctx, pgUUID(assetID))
	assetTagItems := make([]tagItemDTO, 0)
	colTagItems := map[string][]tagItemDTO{}
	for _, ta := range tagAssignments {
		item := tagItemFromAssignment(ta)
		if ta.ColumnName.Valid && strings.TrimSpace(ta.ColumnName.String) != "" {
			key := strings.ToLower(strings.TrimSpace(ta.ColumnName.String))
			colTagItems[key] = append(colTagItems[key], item)
		} else {
			assetTagItems = append(assetTagItems, item)
		}
	}

	policyRows, _ := s.pool.Queries.ListAssetPoliciesByAssetID(ctx, pgUUID(assetID))
	grantCount, _ := s.pool.Queries.CountAssetGrantsByAssetID(ctx, pgUUID(assetID))
	policiesOut, secCounts, colMaskingPolicies := buildPolicySummary(policyRows, int(grantCount))

	colsOut := make([]catalogColumnDTO, 0, len(cols))
	for _, c := range cols {
		ctags := colTagItems[strings.ToLower(c.Name)]
		if ctags == nil {
			ctags = []tagItemDTO{}
		}
		mpols := colMaskingPolicies[strings.ToLower(c.Name)]
		if mpols == nil {
			mpols = []string{}
		}
		dto := catalogColumnDTO{
			ID:              uuid.UUID(c.ID.Bytes).String(),
			Name:            c.Name,
			Description:     c.Description,
			Tags:            ctags,
			Meta:            json.RawMessage(c.Meta),
			IsPrimaryKey:    c.IsPrimaryKey,
			IsForeignKey:    c.IsForeignKey,
			ForeignKeyRef:   json.RawMessage(c.ForeignKeyRef),
			IsMasked:        c.IsMasked || len(mpols) > 0,
			MaskingPolicies: mpols,
		}
		if len(dto.Meta) == 0 || string(dto.Meta) == "{}" {
			dto.Meta = json.RawMessage("{}")
		}
		if len(dto.ForeignKeyRef) == 0 || string(dto.ForeignKeyRef) == "null" {
			dto.ForeignKeyRef = nil
		}
		if c.OrdinalPosition.Valid {
			v := int(c.OrdinalPosition.Int32)
			dto.OrdinalPosition = &v
		}
		if c.DataType.Valid {
			v := c.DataType.String
			dto.DataType = &v
		}
		if c.IsNullable.Valid {
			v := c.IsNullable.Bool
			dto.IsNullable = &v
		}
		if c.DefaultValue.Valid && strings.TrimSpace(c.DefaultValue.String) != "" {
			v := c.DefaultValue.String
			dto.DefaultValue = &v
		}
		colsOut = append(colsOut, dto)
	}

	upOut := make([]lineageNodeDTO, 0, len(up))
	for _, row := range up {
		if dto, ok := lineageDTO(row.ID, row.AssetKey, row.Name, row.AssetType, row.DomainID, row.DomainSlug, row.DomainName, row.Level, scope); ok {
			upOut = append(upOut, dto)
		}
	}
	downOut := make([]lineageNodeDTO, 0, len(down))
	for _, row := range down {
		if dto, ok := lineageDTO(row.ID, row.AssetKey, row.Name, row.AssetType, row.DomainID, row.DomainSlug, row.DomainName, row.Level, scope); ok {
			downOut = append(downOut, dto)
		}
	}

	assetOut := map[string]any{
		"id":                   uuid.UUID(asset.ID.Bytes).String(),
		"asset_key":            asset.AssetKey,
		"fqn":                  asset.AssetKey,
		"service_name":         asset.ServiceName,
		"platform":             asset.Platform,
		"database_name":        asset.DatabaseName,
		"schema_name":          asset.SchemaName,
		"name":                 asset.Name,
		"asset_type":           asset.AssetType,
		"domain_id":            nullableUUIDStr(asset.DomainID),
		"domain_slug":          nullableText(asset.DomainSlug),
		"domain_name":          nullableText(asset.DomainName),
		"description":          asset.Description,
		"source_origin":        nonNilStrings(asset.SourceOrigin),
		"dbt_unique_id":        nullableText(asset.DbtUniqueID),
		"materialization":      nullableText(asset.Materialization),
		"package_name":         nullableText(asset.PackageName),
		"tags":                 nonNilStrings(asset.Tags),
		"meta":                 rawOrEmptyObject(asset.Meta),
		"owner_hint":           nullableText(asset.OwnerHint),
		"latest_run_status":    nullableText(asset.LatestRunStatus),
		"latest_run_duration_ms": nullableFloat(asset.LatestRunDurationMs),
		"latest_run_at":        nullableTime(asset.LatestRunAt),
		"created_at":           asset.CreatedAt.Time.UTC().Format(time.RFC3339),
		"updated_at":           asset.UpdatedAt.Time.UTC().Format(time.RFC3339),
		"edit_version":         int(asset.EditVersion),
		"can_direct_save":      s.canDirectSaveFromCtx(r, asset.DomainID),
		"table_type":           nullableText(asset.TableType),
		"ddl":                  nullableText(asset.Ddl),
		"last_altered_at":      nullableTime(asset.LastAlteredAt),
		"deleted_in_source_at": nullableTime(asset.DeletedInSourceAt),
		"manual_overrides":     nonNilStrings(asset.ManualOverrides),
		"service_id":           nullableUUIDStr(asset.ServiceID),
		"is_secure":            asset.IsSecure,
		"snowflake_owner_role": nullableText(asset.SnowflakeOwnerRole),
	}

	var semanticView any
	if len(asset.Meta) > 0 {
		var metaMap map[string]any
		if err := json.Unmarshal(asset.Meta, &metaMap); err == nil {
			if sf, ok := metaMap["snowflake"].(map[string]any); ok {
				if sv, ok := sf["semantic_view"]; ok && sv != nil {
					semanticView = sv
				}
			}
		}
	}
	securitySummary := map[string]any{
		"is_secure":                asset.IsSecure,
		"snowflake_owner_role":     nullableText(asset.SnowflakeOwnerRole),
		"policy_count":             secCounts.Total,
		"masking_policy_count":     secCounts.Masking,
		"row_access_policy_count":  secCounts.RowAccess,
		"aggregation_policy_count": secCounts.Aggregation,
		"projection_policy_count":  secCounts.Projection,
		"privacy_policy_count":     secCounts.Privacy,
		"grant_count":              secCounts.Grants,
		"policies":                 policiesOut,
	}

	// Governance fields (Fase 2/3.6): effective owner/steward with source + explicit overrides.
	gov, _ := s.pool.Queries.GetAssetGovernance(ctx, pgUUID(assetID))
	assetOut["certification_status"] = gov.CertificationStatus
	assetOut["tier"] = nullableText(gov.Tier)
	assetOut["owner_user_id"] = uuidPtrFromPg(asset.OwnerUserID)
	assetOut["owner_name"] = nullableText(asset.OwnerName)
	assetOut["owner_source"] = asset.OwnerSource
	assetOut["explicit_owner_user_id"] = uuidPtrFromPg(asset.ExplicitOwnerUserID)
	assetOut["steward_user_id"] = uuidPtrFromPg(asset.StewardUserID)
	assetOut["steward_name"] = nullableText(asset.StewardName)
	assetOut["steward_source"] = asset.StewardSource
	assetOut["explicit_steward_user_id"] = uuidPtrFromPg(asset.ExplicitStewardUserID)

	clsRows, _ := s.pool.Queries.ListAssetClassifications(ctx, pgUUID(assetID))
	classifications := make([]map[string]any, 0, len(clsRows))
	for _, c := range clsRows {
		classifications = append(classifications, map[string]any{
			"id":                      uuid.UUID(c.ID.Bytes).String(),
			"column_name":             nullableText(c.ColumnName),
			"classification_code":     c.ClassificationCode,
			"classification_name":     c.ClassificationName,
			"severity":                c.Severity,
			"color_key":               c.ColorKey,
			"source":                  c.Source,
			"propagated_from_asset_id": uuidPtrFromPg(c.PropagatedFromAssetID),
			"propagated_from_name":    nullableText(c.PropagatedFromName),
			"created_at":              c.CreatedAt.Time.UTC().Format(time.RFC3339),
		})
	}
	termLinks, _ := s.pool.Queries.ListGlossaryTermsForAsset(ctx, pgUUID(assetID))
	linkedTerms := make([]map[string]any, 0, len(termLinks))
	for _, l := range termLinks {
		linkedTerms = append(linkedTerms, map[string]any{
			"link_id":     uuid.UUID(l.LinkID.Bytes).String(),
			"column_name": nullableText(l.ColumnName),
			"term_id":     uuid.UUID(l.TermID.Bytes).String(),
			"slug":        l.Slug,
			"name":        l.Name,
			"status":      l.Status,
			"domain_slug": l.DomainSlug,
		})
	}

	WriteJSON(w, http.StatusOK, map[string]any{
		"asset":           assetOut,
		"columns":         colsOut,
		"upstream":        upOut,
		"downstream":      downOut,
		"graph":           s.buildLineageGraph(ctx, asset, up, down, scope),
		"classifications": classifications,
		"glossary_terms":  linkedTerms,
		"asset_tags":      assetTagItems,
		"security":        securitySummary,
		"semantic_view":   semanticView,
		"depth":           depth,
	})
}

func buildPolicySummary(rows []sqlcdb.AssetPolicy, grantCount int) ([]assetPolicyDTO, assetSecurityCounts, map[string][]string) {
	out := make([]assetPolicyDTO, 0, len(rows))
	counts := assetSecurityCounts{Total: len(rows), Grants: grantCount}
	colMasking := map[string][]string{}
	for _, r := range rows {
		dto := assetPolicyDTO{
			ID:                uuid.UUID(r.ID.Bytes).String(),
			PolicyName:        r.PolicyName,
			PolicyDB:          r.PolicyDb,
			PolicySchema:      r.PolicySchema,
			PolicyFQN:         r.PolicyFqn,
			PolicyKind:        r.PolicyKind,
			RefColumnName:     nullableText(r.RefColumnName),
			RefArgColumnNames: nonNilStrings(r.RefArgColumnNames),
			TagDB:             nullableText(r.TagDb),
			TagSchema:         nullableText(r.TagSchema),
			TagName:           nullableText(r.TagName),
			TagValue:          nullableText(r.TagValue),
			PolicyStatus:      r.PolicyStatus,
			BodyExcerpt:       nullableText(r.BodyExcerpt),
			Source:            r.Source,
			UpdatedAt:         r.UpdatedAt.Time.UTC().Format(time.RFC3339),
		}
		out = append(out, dto)
		switch strings.ToUpper(r.PolicyKind) {
		case "MASKING_POLICY":
			counts.Masking++
			if r.RefColumnName.Valid && strings.TrimSpace(r.RefColumnName.String) != "" {
				col := strings.ToLower(strings.TrimSpace(r.RefColumnName.String))
				colMasking[col] = append(colMasking[col], r.PolicyName)
			}
		case "ROW_ACCESS_POLICY":
			counts.RowAccess++
		case "AGGREGATION_POLICY":
			counts.Aggregation++
		case "PROJECTION_POLICY":
			counts.Projection++
		case "PRIVACY_POLICY":
			counts.Privacy++
		default:
			counts.Other++
		}
	}
	return out, counts, colMasking
}

// handleCatalogAssetSecurity returns full policies applied and grants/privileges for an asset.
func (s *Server) handleCatalogAssetSecurity(w http.ResponseWriter, r *http.Request) {
	_, scope, ok := s.requireCatalogAccess(w, r)
	if !ok {
		return
	}
	assetID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid asset id")
		return
	}
	ctx := r.Context()
	asset, err := s.pool.Queries.GetCatalogAsset(ctx, pgUUID(assetID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Asset not found")
			return
		}
		s.logger.Error("catalog_security_failed", "request_id", RequestIDFromContext(ctx), "error", err)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load asset security")
		return
	}
	if !scope.allows(asset.DomainID) {
		WriteError(w, r, http.StatusForbidden, "forbidden", "You do not have metadata:read access to this asset's domain")
		return
	}
	policyRows, err := s.pool.Queries.ListAssetPoliciesByAssetID(ctx, pgUUID(assetID))
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load asset policies")
		return
	}
	grantRows, err := s.pool.Queries.ListAssetGrantsByAssetID(ctx, pgUUID(assetID))
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load asset grants")
		return
	}
	policiesOut, counts, _ := buildPolicySummary(policyRows, len(grantRows))
	grantsOut := make([]assetGrantDTO, 0, len(grantRows))
	for _, g := range grantRows {
		grantsOut = append(grantsOut, assetGrantDTO{
			ID:          uuid.UUID(g.ID.Bytes).String(),
			GranteeName: g.GranteeName,
			GranteeType: g.GranteeType,
			Privilege:   g.Privilege,
			GrantOption: g.GrantOption,
			GrantedBy:   nullableText(g.GrantedBy),
			UpdatedAt:   g.UpdatedAt.Time.UTC().Format(time.RFC3339),
		})
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"asset_id":             uuid.UUID(asset.ID.Bytes).String(),
		"fqn":                  asset.AssetKey,
		"is_secure":            asset.IsSecure,
		"snowflake_owner_role": nullableText(asset.SnowflakeOwnerRole),
		"counts":               counts,
		"policies":             policiesOut,
		"grants":               grantsOut,
	})
}

type graphNodeDTO struct {
	ID                  string           `json:"id"`
	AssetKey            string           `json:"asset_key"`
	Name                string           `json:"name"`
	AssetType           string           `json:"asset_type"`
	Platform            string           `json:"platform,omitempty"`
	SourceOrigin        []string         `json:"source_origin,omitempty"`
	ServiceName         string           `json:"service_name,omitempty"`
	DatabaseName        string           `json:"database_name,omitempty"`
	SchemaName          string           `json:"schema_name,omitempty"`
	IsStub              bool             `json:"is_stub,omitempty"`
	DomainID            *string          `json:"domain_id"`
	DomainSlug          *string          `json:"domain_slug"`
	DomainName          *string          `json:"domain_name"`
	Level               int              `json:"level"`
	Columns             []graphColumnDTO `json:"columns"`
	CertificationStatus string           `json:"certification_status"`
	Tier                *string          `json:"tier"`
	HasPii              bool             `json:"has_pii"`
}

type graphColumnDTO struct {
	Name     string  `json:"name"`
	DataType *string `json:"data_type"`
}

type graphEdgeDTO struct {
	From        string   `json:"from"`
	To          string   `json:"to"`
	EdgeSource  string   `json:"edge_source,omitempty"`
	EdgeSources []string `json:"edge_sources,omitempty"`
}

type graphColumnEdgeDTO struct {
	From        string   `json:"from"`
	FromCol     string   `json:"from_column"`
	To          string   `json:"to"`
	ToCol       string   `json:"to_column"`
	Transform   string   `json:"transform"`
	EdgeSource  string   `json:"edge_source,omitempty"`
	EdgeSources []string `json:"edge_sources,omitempty"`
}

type lineageMetaDTO struct {
	SourcesAvailable        []string `json:"sources_available"`
	AccountUsageLatencyNote string   `json:"account_usage_latency_note"`
}

type lineageGraphDTO struct {
	Nodes       []graphNodeDTO       `json:"nodes"`
	Edges       []graphEdgeDTO       `json:"edges"`
	ColumnEdges []graphColumnEdgeDTO `json:"column_edges"`
	Truncated   bool                 `json:"truncated"`
	LineageMeta *lineageMetaDTO      `json:"lineage_meta,omitempty"`
}

const maxGraphNodes = 200

// buildLineageGraph returns the scoped subgraph around the focused asset:
// reachable upstream/downstream nodes (with columns), table edges and column edges.
func (s *Server) buildLineageGraph(
	ctx context.Context,
	focus sqlcdb.GetCatalogAssetRow,
	up []sqlcdb.UpstreamLineageRow,
	down []sqlcdb.DownstreamLineageRow,
	scope catalogScope,
) lineageGraphDTO {
	type nodeAcc struct {
		id         pgtype.UUID
		assetKey   string
		name       string
		assetType  string
		domainID   pgtype.UUID
		domainSlug pgtype.Text
		domainName pgtype.Text
		level      int
	}
	byID := map[string]*nodeAcc{}
	order := make([]string, 0)

	add := func(id pgtype.UUID, assetKey, name, assetType string, domainID pgtype.UUID, domainSlug, domainName pgtype.Text, level int) {
		key := uuid.UUID(id.Bytes).String()
		if existing, ok := byID[key]; ok {
			if level < existing.level {
				existing.level = level
			}
			return
		}
		byID[key] = &nodeAcc{id: id, assetKey: assetKey, name: name, assetType: assetType, domainID: domainID, domainSlug: domainSlug, domainName: domainName, level: level}
		order = append(order, key)
	}

	add(focus.ID, focus.AssetKey, focus.Name, focus.AssetType, focus.DomainID, focus.DomainSlug, focus.DomainName, 0)
	for _, row := range up {
		if scope.allows(row.DomainID) {
			add(row.ID, row.AssetKey, row.Name, row.AssetType, row.DomainID, row.DomainSlug, row.DomainName, int(row.Level))
		}
	}
	for _, row := range down {
		if scope.allows(row.DomainID) {
			add(row.ID, row.AssetKey, row.Name, row.AssetType, row.DomainID, row.DomainSlug, row.DomainName, int(row.Level))
		}
	}

	truncated := false
	if len(order) > maxGraphNodes {
		// Keep focus (index 0) then the closest nodes.
		type rank struct{ key string; level int }
		ranks := make([]rank, 0, len(order))
		for _, k := range order {
			ranks = append(ranks, rank{k, byID[k].level})
		}
		for i := 1; i < len(ranks); i++ {
			for j := i; j > 0 && ranks[j].level < ranks[j-1].level; j-- {
				ranks[j], ranks[j-1] = ranks[j-1], ranks[j]
			}
		}
		order = order[:0]
		for i, r := range ranks {
			if i >= maxGraphNodes {
				break
			}
			order = append(order, r.key)
		}
		truncated = true
	}

	ids := make([]pgtype.UUID, 0, len(order))
	for _, k := range order {
		ids = append(ids, byID[k].id)
	}

	nodes := make([]graphNodeDTO, 0, len(order))
	for _, k := range order {
		n := byID[k]
		dto := graphNodeDTO{
			ID:        k,
			AssetKey:  n.assetKey,
			Name:      n.name,
			AssetType: n.assetType,
			Level:     n.level,
			Columns:   []graphColumnDTO{},
		}
		if n.domainID.Valid {
			s := uuid.UUID(n.domainID.Bytes).String()
			dto.DomainID = &s
		}
		if n.domainSlug.Valid {
			slug := n.domainSlug.String
			dto.DomainSlug = &slug
		}
		if n.domainName.Valid {
			name := n.domainName.String
			dto.DomainName = &name
		}
		nodes = append(nodes, dto)
	}

	// Attach columns + governance flags per node.
	if len(ids) > 0 {
		idxByID := map[string]int{}
		for i, n := range nodes {
			idxByID[n.ID] = i
		}
		if flags, ferr := s.pool.Queries.ListAssetFlagsForGraph(ctx, ids); ferr == nil {
			for _, f := range flags {
				idx, ok := idxByID[uuid.UUID(f.ID.Bytes).String()]
				if !ok {
					continue
				}
				nodes[idx].CertificationStatus = f.CertificationStatus
				nodes[idx].HasPii = f.HasPii
				nodes[idx].Platform = f.Platform
				nodes[idx].SourceOrigin = f.SourceOrigin
				nodes[idx].ServiceName = f.ServiceName
				nodes[idx].DatabaseName = f.DatabaseName
				nodes[idx].SchemaName = f.SchemaName
				nodes[idx].IsStub = f.IsStub
				if f.Tier.Valid {
					t := f.Tier.String
					nodes[idx].Tier = &t
				}
			}
		}
		if cols, err := s.pool.Queries.ListCatalogColumnsForAssets(ctx, ids); err == nil {
			for _, c := range cols {
				aid := uuid.UUID(c.AssetID.Bytes).String()
				idx, ok := idxByID[aid]
				if !ok {
					continue
				}
				col := graphColumnDTO{Name: c.Name}
				if c.DataType.Valid {
					dt := c.DataType.String
					col.DataType = &dt
				}
				nodes[idx].Columns = append(nodes[idx].Columns, col)
			}
		}
	}

	edges := make([]graphEdgeDTO, 0)
	colEdges := make([]graphColumnEdgeDTO, 0)
	priority := map[string]int{
		"dbt":                      5,
		"snowflake_ddl":            4,
		"snowflake_semantic_view":  4,
		"snowflake_dependency":     3,
		"query_history":            2,
		"snowflake_access_history": 2,
		"snowflake_get_lineage":    1,
	}
	appendUniqueSource := func(list []string, src string) []string {
		if src == "" {
			return list
		}
		for _, x := range list {
			if x == src {
				return list
			}
		}
		list = append(list, src)
		// Keep sorted by priority descending, then alphabetically for determinism.
		for i := len(list) - 1; i > 0; i-- {
			pi, pj := priority[list[i]], priority[list[i-1]]
			if pi > pj || (pi == pj && list[i] < list[i-1]) {
				list[i], list[i-1] = list[i-1], list[i]
			} else {
				break
			}
		}
		return list
	}
	allSources := make([]string, 0)
	if len(ids) > 0 {
		if rows, err := s.pool.Queries.ListLineageEdgesAmongAssets(ctx, ids); err == nil {
			// Dedupe parallel edges per (from,to): keep the highest-priority source
			// as EdgeSource and retain all unique sources in EdgeSources[].
			idxByPair := map[string]int{}
			for _, e := range rows {
				from := uuid.UUID(e.SourceAssetID.Bytes).String()
				to := uuid.UUID(e.TargetAssetID.Bytes).String()
				pair := from + ">" + to
				rank := priority[e.EdgeSource]
				allSources = appendUniqueSource(allSources, e.EdgeSource)
				if idx, ok := idxByPair[pair]; ok {
					edges[idx].EdgeSources = appendUniqueSource(edges[idx].EdgeSources, e.EdgeSource)
					if rank > priority[edges[idx].EdgeSource] {
						edges[idx].EdgeSource = e.EdgeSource
					}
					continue
				}
				idxByPair[pair] = len(edges)
				edges = append(edges, graphEdgeDTO{
					From:        from,
					To:          to,
					EdgeSource:  e.EdgeSource,
					EdgeSources: appendUniqueSource(nil, e.EdgeSource),
				})
			}
		}
		if rows, err := s.pool.Queries.ListLineageColumnEdgesInGraph(ctx, ids); err == nil {
			idxByKey := map[string]int{}
			for _, e := range rows {
				from := uuid.UUID(e.FromAssetID.Bytes).String()
				to := uuid.UUID(e.ToAssetID.Bytes).String()
				key := from + "::" + e.FromColumn + ">" + to + "::" + e.ToColumn
				allSources = appendUniqueSource(allSources, e.EdgeSource)
				if idx, ok := idxByKey[key]; ok {
					colEdges[idx].EdgeSources = appendUniqueSource(colEdges[idx].EdgeSources, e.EdgeSource)
					if priority[e.EdgeSource] > priority[colEdges[idx].EdgeSource] {
						colEdges[idx].EdgeSource = e.EdgeSource
						colEdges[idx].Transform = e.Transform
					}
					continue
				}
				idxByKey[key] = len(colEdges)
				colEdges = append(colEdges, graphColumnEdgeDTO{
					From:        from,
					FromCol:     e.FromColumn,
					To:          to,
					ToCol:       e.ToColumn,
					Transform:   e.Transform,
					EdgeSource:  e.EdgeSource,
					EdgeSources: appendUniqueSource(nil, e.EdgeSource),
				})
			}
		}
	}

	meta := &lineageMetaDTO{
		SourcesAvailable:        allSources,
		AccountUsageLatencyNote: "Snowflake ACCOUNT_USAGE views (OBJECT_DEPENDENCIES, QUERY_HISTORY, ACCESS_HISTORY) have typical latency of 45 minutes to 3 hours.",
	}
	return lineageGraphDTO{Nodes: nodes, Edges: edges, ColumnEdges: colEdges, Truncated: truncated, LineageMeta: meta}
}

func lineageDTO(id pgtype.UUID, assetKey, name, assetType string, domainID pgtype.UUID, domainSlug pgtype.Text, domainName pgtype.Text, level int32, scope catalogScope) (lineageNodeDTO, bool) {
	if !scope.allows(domainID) {
		return lineageNodeDTO{}, false
	}
	dto := lineageNodeDTO{
		AssetID:   uuid.UUID(id.Bytes).String(),
		AssetKey:  assetKey,
		Name:      name,
		AssetType: assetType,
		Level:     int(level),
	}
	if domainID.Valid {
		s := uuid.UUID(domainID.Bytes).String()
		dto.DomainID = &s
	}
	if domainSlug.Valid {
		s := domainSlug.String
		dto.DomainSlug = &s
	}
	if domainName.Valid {
		n := domainName.String
		dto.DomainName = &n
	}
	return dto, true
}

// --- Summary ---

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

// --- small helpers ---

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func nullableUUIDStr(id pgtype.UUID) *string {
	if !id.Valid {
		return nil
	}
	s := uuid.UUID(id.Bytes).String()
	return &s
}

func nullableText(t pgtype.Text) *string {
	if !t.Valid {
		return nil
	}
	s := t.String
	return &s
}

func nullableFloat(f pgtype.Float8) *float64 {
	if !f.Valid {
		return nil
	}
	v := f.Float64
	return &v
}

func nullableTime(t pgtype.Timestamptz) *string {
	if !t.Valid {
		return nil
	}
	s := t.Time.UTC().Format(time.RFC3339)
	return &s
}

func rawOrEmptyObject(b []byte) json.RawMessage {
	if len(b) == 0 {
		return json.RawMessage("{}")
	}
	return json.RawMessage(b)
}


// canDirectSaveFromCtx reports whether the authenticated user may save edits directly
// (global admin, or data_owner for the asset's domain).
func (s *Server) canDirectSaveFromCtx(r *http.Request, domainID pgtype.UUID) bool {
	u, ok := auth.UserFromContext(r.Context())
	if !ok {
		return false
	}
	if isGlobalAdmin(u) {
		return true
	}
	if !domainID.Valid {
		return false
	}
	return hasRoleInDomain(u, "data_owner", uuid.UUID(domainID.Bytes))
}
