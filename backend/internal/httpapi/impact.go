package httpapi

import (
	"cmp"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	sqlcdb "lensadata/backend/internal/db"
)

type impactAssetDTO struct {
	AssetID             string   `json:"asset_id"`
	AssetKey            string   `json:"asset_key"`
	Name                string   `json:"name"`
	AssetType           string   `json:"asset_type"`
	DomainID            *string  `json:"domain_id"`
	DomainSlug          *string  `json:"domain_slug"`
	Level               int      `json:"level"`
	CertificationStatus string   `json:"certification_status"`
	HasPii              bool     `json:"has_pii"`
	MatchedColumns      []string `json:"matched_columns"`
}

func (s *Server) handleAssetImpact(w http.ResponseWriter, r *http.Request) {
	_, scope, ok := s.requireDomainScope(w, r, "catalog:lineage:read", "metadata:read")
	if !ok {
		return
	}
	assetID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid asset id")
		return
	}
	depth := 5
	if v := r.URL.Query().Get("depth"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid depth")
			return
		}
		if n > 10 {
			n = 10
		}
		depth = n
	}
	column := strings.TrimSpace(r.URL.Query().Get("column"))
	ctx := r.Context()
	asset, err := s.pool.Queries.GetCatalogAsset(ctx, pgUUID(assetID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Asset not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load asset")
		return
	}
	if !scope.allows(asset.DomainID) {
		WriteError(w, r, http.StatusForbidden, "forbidden", "No metadata:read access to this asset's domain")
		return
	}

	byID := map[string]*impactAssetDTO{}
	order := make([]string, 0)
	add := func(id pgtype.UUID, assetKey, name, assetType string, domainID pgtype.UUID, domainSlug pgtype.Text, level int32, cert string, hasPii bool, columnMatch string) {
		key := uuidString(id)
		if !scope.allows(domainID) {
			return
		}
		existing, ok := byID[key]
		if !ok {
			dto := &impactAssetDTO{
				AssetID: key, AssetKey: assetKey, Name: name, AssetType: assetType,
				Level: int(level), CertificationStatus: cert, HasPii: hasPii, MatchedColumns: []string{},
			}
			if domainID.Valid {
				idStr := uuidString(domainID)
				dto.DomainID = &idStr
			}
			if domainSlug.Valid {
				slug := domainSlug.String
				dto.DomainSlug = &slug
			}
			byID[key] = dto
			order = append(order, key)
			existing = dto
		}
		if level < int32(existing.Level) {
			existing.Level = int(level)
		}
		if columnMatch != "" {
			found := false
			for _, c := range existing.MatchedColumns {
				if strings.EqualFold(c, columnMatch) {
					found = true
				}
			}
			if !found {
				existing.MatchedColumns = append(existing.MatchedColumns, columnMatch)
			}
		}
	}

	if column != "" {
		rows, err := s.pool.Queries.ImpactDownstreamColumnAssets(ctx, sqlcdb.ImpactDownstreamColumnAssetsParams{
			AssetID: pgUUID(assetID), ColumnName: column, MaxDepth: int32(depth),
		})
		if err != nil {
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to compute column impact")
			return
		}
		for _, row := range rows {
			add(row.ID, row.AssetKey, row.Name, row.AssetType, row.DomainID, row.DomainSlug, row.Level, row.CertificationStatus, row.HasPii, row.ColumnName)
		}
		// Also include table-level downstream summaries (assets reachable via table edges).
		tableRows, err := s.pool.Queries.ImpactDownstreamAssets(ctx, sqlcdb.ImpactDownstreamAssetsParams{
			AssetID: pgUUID(assetID), MaxDepth: int32(depth),
		})
		if err == nil {
			for _, row := range tableRows {
				add(row.ID, row.AssetKey, row.Name, row.AssetType, row.DomainID, row.DomainSlug, row.Level, row.CertificationStatus, row.HasPii, "")
			}
		}
	} else {
		rows, err := s.pool.Queries.ImpactDownstreamAssets(ctx, sqlcdb.ImpactDownstreamAssetsParams{
			AssetID: pgUUID(assetID), MaxDepth: int32(depth),
		})
		if err != nil {
			s.logger.Error("impact_query_failed", "request_id", RequestIDFromContext(ctx), "error", err)
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to compute impact")
			return
		}
		for _, row := range rows {
			add(row.ID, row.AssetKey, row.Name, row.AssetType, row.DomainID, row.DomainSlug, row.Level, row.CertificationStatus, row.HasPii, "")
		}
	}

	list := sortedAssets(byID, order)
	byDomain := map[string]int{}
	byType := map[string]int{}
	piiCount, verifiedCount, maxDepth := 0, 0, 0
	for _, a := range list {
		dom := "unknown"
		if a.DomainSlug != nil {
			dom = *a.DomainSlug
		}
		byDomain[dom]++
		byType[a.AssetType]++
		if a.HasPii {
			piiCount++
		}
		if a.CertificationStatus == "verified" {
			verifiedCount++
		}
		if a.Level > maxDepth {
			maxDepth = a.Level
		}
	}
	domainOut := make([]map[string]any, 0, len(byDomain))
	for slug, count := range byDomain {
		domainOut = append(domainOut, map[string]any{"domain_slug": slug, "count": count})
	}
	typeOut := make([]map[string]any, 0, len(byType))
	for t, count := range byType {
		typeOut = append(typeOut, map[string]any{"asset_type": t, "count": count})
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"source_asset_id":         uuidString(asset.ID),
		"source_asset_key":        asset.AssetKey,
		"column":                  column,
		"depth":                   depth,
		"total_downstream_assets": len(list),
		"by_domain":               domainOut,
		"by_asset_type":           typeOut,
		"pii_impacted_count":      piiCount,
		"verified_impacted_count": verifiedCount,
		"max_depth":               maxDepth,
		"impacted_assets":         list,
	})
}

func sortedAssets(byID map[string]*impactAssetDTO, order []string) []*impactAssetDTO {
	out := make([]*impactAssetDTO, 0, len(order))
	for _, k := range order {
		out = append(out, byID[k])
	}
	slices.SortFunc(out, func(a, b *impactAssetDTO) int {
		if c := cmp.Compare(a.Level, b.Level); c != 0 {
			return c
		}
		return cmp.Compare(a.AssetKey, b.AssetKey)
	})
	return out
}
