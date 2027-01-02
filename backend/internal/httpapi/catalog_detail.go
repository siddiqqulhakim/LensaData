package httpapi

import (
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
	sqlcdb "lensadata/backend/internal/db"
)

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
			OrdinalPosition: nullableInt(c.OrdinalPosition),
			DataType:        nullableText(c.DataType),
			Description:     c.Description,
			Tags:            ctags,
			Meta:            rawOrEmptyObject(c.Meta),
			IsNullable:      nullableBool(c.IsNullable),
			IsPrimaryKey:    c.IsPrimaryKey,
			IsForeignKey:    c.IsForeignKey,
			ForeignKeyRef:   rawOrNullJSON(c.ForeignKeyRef),
			IsMasked:        c.IsMasked || len(mpols) > 0,
			MaskingPolicies: mpols,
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
		"id":                     uuid.UUID(asset.ID.Bytes).String(),
		"asset_key":              asset.AssetKey,
		"fqn":                    asset.AssetKey,
		"service_name":           asset.ServiceName,
		"platform":               asset.Platform,
		"database_name":          asset.DatabaseName,
		"schema_name":            asset.SchemaName,
		"name":                   asset.Name,
		"asset_type":             asset.AssetType,
		"domain_id":              uuidPtrFromPg(asset.DomainID),
		"domain_slug":            nullableText(asset.DomainSlug),
		"domain_name":            nullableText(asset.DomainName),
		"description":            asset.Description,
		"source_origin":          nonNilStrings(asset.SourceOrigin),
		"dbt_unique_id":          nullableText(asset.DbtUniqueID),
		"materialization":        nullableText(asset.Materialization),
		"package_name":           nullableText(asset.PackageName),
		"tags":                   nonNilStrings(asset.Tags),
		"meta":                   rawOrEmptyObject(asset.Meta),
		"owner_hint":             nullableText(asset.OwnerHint),
		"latest_run_status":      nullableText(asset.LatestRunStatus),
		"latest_run_duration_ms": nullableFloat(asset.LatestRunDurationMs),
		"latest_run_at":          nullableTime(asset.LatestRunAt),
		"created_at":             asset.CreatedAt.Time.UTC().Format(time.RFC3339),
		"updated_at":             asset.UpdatedAt.Time.UTC().Format(time.RFC3339),
		"edit_version":           int(asset.EditVersion),
		"can_direct_save":        s.canDirectSaveFromCtx(r, asset.DomainID),
		"table_type":             nullableText(asset.TableType),
		"ddl":                    nullableText(asset.Ddl),
		"last_altered_at":        nullableTime(asset.LastAlteredAt),
		"deleted_in_source_at":   nullableTime(asset.DeletedInSourceAt),
		"manual_overrides":       nonNilStrings(asset.ManualOverrides),
		"service_id":             uuidPtrFromPg(asset.ServiceID),
		"is_secure":              asset.IsSecure,
		"snowflake_owner_role":   nullableText(asset.SnowflakeOwnerRole),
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
			"id":                       uuid.UUID(c.ID.Bytes).String(),
			"column_name":              nullableText(c.ColumnName),
			"classification_code":      c.ClassificationCode,
			"classification_name":      c.ClassificationName,
			"severity":                 c.Severity,
			"color_key":                c.ColorKey,
			"source":                   c.Source,
			"propagated_from_asset_id": uuidPtrFromPg(c.PropagatedFromAssetID),
			"propagated_from_name":     nullableText(c.PropagatedFromName),
			"created_at":               c.CreatedAt.Time.UTC().Format(time.RFC3339),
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
	_, scope, ok := s.requireDomainScope(w, r, "catalog:security:read", "metadata:read")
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
	openGapRows, _ := s.pool.Queries.ListOpenPiiPolicyGapsForAsset(ctx, pgUUID(assetID))
	openGaps := make([]assetOpenPiiGapDTO, 0, len(openGapRows))
	for _, g := range openGapRows {
		openGaps = append(openGaps, assetOpenPiiGapDTO{
			ID:                   uuidString(g.ID),
			ColumnName:           g.ColumnName,
			ClassificationCode:   g.ClassificationCode,
			ClassificationName:   g.ClassificationName,
			ClassificationSource: g.ClassificationSource,
			SourceAssetID:        uuidPtrFromPg(g.SourceAssetID),
			SourceAssetFQN:       nullableText(g.SourceAssetFqn),
			Severity:             int(g.Severity),
			GapType:              g.GapType,
			Status:               g.Status,
			DetectedAt:           g.DetectedAt.Time.UTC().Format(time.RFC3339),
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
		"open_pii_gaps_count":  len(openGaps),
		"open_pii_gaps":        openGaps,
	})
}

func lineageDTO(id pgtype.UUID, assetKey, name, assetType string, domainID pgtype.UUID, domainSlug pgtype.Text, domainName pgtype.Text, level int32, scope catalogScope) (lineageNodeDTO, bool) {
	if !scope.allows(domainID) {
		return lineageNodeDTO{}, false
	}
	return lineageNodeDTO{
		AssetID:    uuid.UUID(id.Bytes).String(),
		AssetKey:   assetKey,
		Name:       name,
		AssetType:  assetType,
		DomainID:   uuidPtrFromPg(domainID),
		DomainSlug: nullableText(domainSlug),
		DomainName: nullableText(domainName),
		Level:      int(level),
	}, true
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
