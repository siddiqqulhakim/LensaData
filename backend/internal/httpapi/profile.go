package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// handleAssetProfile returns the asset_profiles row plus catalog.json stats /
// per-column metadata for the Profile tab.
func (s *Server) handleAssetProfile(w http.ResponseWriter, r *http.Request) {
	_, scope, ok := s.requireDomainScope(w, r, "catalog:profile:read", "metadata:read")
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
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load asset")
		return
	}
	if !scope.allows(asset.DomainID) {
		WriteError(w, r, http.StatusForbidden, "forbidden", "No metadata:read access to this asset's domain")
		return
	}
	// Extract catalog.json stats stored in asset.meta.dbt.catalog_stats.
	var meta map[string]any
	_ = json.Unmarshal(asset.Meta, &meta)
	var catalogStats map[string]any
	if dbt, ok := meta["dbt"].(map[string]any); ok {
		if cs, ok := dbt["catalog_stats"].(map[string]any); ok {
			catalogStats = cs
		}
	}
	lastModified := ""
	if catalogStats != nil {
		if lm, ok := catalogStats["last_modified"].(map[string]any); ok {
			if v, ok := lm["value"].(string); ok {
				lastModified = v
			}
		}
	}
	// Per-column catalog metadata (type / ordinal / description / comment).
	cols, _ := s.pool.Queries.ListCatalogColumns(ctx, pgUUID(assetID))
	columnsOut := make([]map[string]any, 0, len(cols))
	for _, c := range cols {
		row := map[string]any{
			"name":        c.Name,
			"description": c.Description,
		}
		if c.DataType.Valid {
			row["data_type"] = c.DataType.String
		}
		if c.OrdinalPosition.Valid {
			row["ordinal_position"] = int(c.OrdinalPosition.Int32)
		}
		if len(c.Meta) > 0 && string(c.Meta) != "{}" {
			row["meta"] = rawOrEmptyObject(c.Meta)
		}
		columnsOut = append(columnsOut, row)
	}

	profile, err := s.pool.Queries.GetAssetProfile(ctx, pgUUID(assetID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			resp := map[string]any{
				"asset_id": uuidString(pgUUID(assetID)), "has_profile": false,
				"has_stats": catalogStats != nil, "columns": columnsOut,
			}
			if catalogStats != nil {
				resp["catalog_stats"] = catalogStats
				resp["last_modified"] = lastModified
			}
			WriteJSON(w, http.StatusOK, resp)
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load profile")
		return
	}
	var rowCount any
	if profile.RowCount.Valid {
		rowCount = profile.RowCount.Int64
	}
	var sizeBytes any
	if profile.SizeBytes.Valid {
		sizeBytes = profile.SizeBytes.Int64
	}
	resp := map[string]any{
		"asset_id":     uuidString(profile.AssetID),
		"has_profile":  true,
		"row_count":    rowCount,
		"size_bytes":   sizeBytes,
		"column_stats": rawOrEmptyObject(profile.ColumnStats),
		"profiled_at":  profile.ProfiledAt.Time.UTC().Format(time.RFC3339),
		"has_stats":    catalogStats != nil,
		"columns":      columnsOut,
	}
	if catalogStats != nil {
		resp["catalog_stats"] = catalogStats
		resp["last_modified"] = lastModified
	}
	WriteJSON(w, http.StatusOK, resp)
}
