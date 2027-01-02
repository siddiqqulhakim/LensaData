package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"lensadata/backend/internal/auth"
	"lensadata/backend/internal/catalog"
	sqlcdb "lensadata/backend/internal/db"
)

const redactedPlaceholder = "[REDACTED]"

type sampleDataColumnDTO struct {
	Name         string `json:"name"`
	DataType     string `json:"data_type"`
	IsMasked     bool   `json:"is_masked"`
	Redacted     bool   `json:"redacted"`
	RedactReason string `json:"redact_reason,omitempty"`
}

type sampleDataDTO struct {
	HasSampleData   bool                  `json:"has_sample_data"`
	AssetID         string                `json:"asset_id"`
	Columns         []sampleDataColumnDTO `json:"columns"`
	Rows            []map[string]any      `json:"rows"`
	RowLimit        int                   `json:"row_limit"`
	RowCountSampled int                   `json:"row_count_sampled"`
	RedactedColumns []string              `json:"redacted_columns"`
	Warnings        []string              `json:"warnings"`
	SampledAt       *string               `json:"sampled_at"`
}

type sampleQueryDTO struct {
	ID             string  `json:"id"`
	AssetID        string  `json:"asset_id"`
	Title          string  `json:"title"`
	Description    string  `json:"description"`
	SQLText        string  `json:"sql_text"`
	Language       string  `json:"language"`
	Source         string  `json:"source"`
	ExecutionCount int     `json:"execution_count"`
	AvgDurationMs  *int    `json:"avg_duration_ms"`
	LastExecutedAt *string `json:"last_executed_at"`
	IsPublic       bool    `json:"is_public"`
	CreatedBy      *string `json:"created_by"`
	CreatedByName  *string `json:"created_by_name"`
	CreatedAt      string  `json:"created_at"`
	UpdatedAt      string  `json:"updated_at"`
}

// loadRedactedSampleData loads stored sample data for an asset and applies
// defense-in-depth API-level redaction for every column marked is_masked or
// tagged/classified as pii.sensitive / sensitivity.restricted (manual or propagated).
func (s *Server) loadRedactedSampleData(ctx context.Context, assetID uuid.UUID) (sampleDataDTO, error) {
	empty := sampleDataDTO{
		HasSampleData:   false,
		AssetID:         assetID.String(),
		Columns:         []sampleDataColumnDTO{},
		Rows:            []map[string]any{},
		RowLimit:        10,
		RowCountSampled: 0,
		RedactedColumns: []string{},
		Warnings:        []string{},
	}
	sd, err := s.pool.Queries.GetAssetSampleDataByAssetID(ctx, pgUUID(assetID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return empty, nil
		}
		return empty, err
	}

	sensitiveCols, _ := s.pool.Queries.GetAssetSensitiveColumnNames(ctx, pgUUID(assetID))
	sensitiveSet := map[string]bool{}
	for _, c := range sensitiveCols {
		c = strings.ToLower(strings.TrimSpace(c))
		if c != "" {
			sensitiveSet[c] = true
		}
	}
	for _, c := range sd.RedactedColumns {
		c = strings.ToLower(strings.TrimSpace(c))
		if c != "" {
			sensitiveSet[c] = true
		}
	}

	var cols []sampleDataColumnDTO
	_ = json.Unmarshal(sd.Columns, &cols)
	if cols == nil {
		cols = []sampleDataColumnDTO{}
	}
	for i := range cols {
		low := strings.ToLower(strings.TrimSpace(cols[i].Name))
		if cols[i].IsMasked || cols[i].Redacted || sensitiveSet[low] {
			sensitiveSet[low] = true
			cols[i].Redacted = true
			if cols[i].RedactReason == "" {
				if cols[i].IsMasked {
					cols[i].RedactReason = "masked_policy"
				} else {
					cols[i].RedactReason = "pii_or_restricted"
				}
			}
		}
	}

	var rows []map[string]any
	_ = json.Unmarshal(sd.Rows, &rows)
	if rows == nil {
		rows = []map[string]any{}
	}
	for i := range rows {
		if rows[i] == nil {
			continue
		}
		for k := range rows[i] {
			if sensitiveSet[strings.ToLower(strings.TrimSpace(k))] {
				rows[i][k] = redactedPlaceholder
			}
		}
		// Ensure every sensitive column present in cols is explicitly redacted in each row.
		for _, c := range cols {
			if c.Redacted {
				rows[i][c.Name] = redactedPlaceholder
			}
		}
	}

	redactedList := make([]string, 0, len(sensitiveSet))
	for k := range sensitiveSet {
		redactedList = append(redactedList, k)
	}
	sort.Strings(redactedList)

	sampledAt := sd.SampledAt.Time.UTC().Format(time.RFC3339)
	return sampleDataDTO{
		HasSampleData:   true,
		AssetID:         assetID.String(),
		Columns:         cols,
		Rows:            rows,
		RowLimit:        int(sd.RowLimit),
		RowCountSampled: int(sd.RowCountSampled),
		RedactedColumns: redactedList,
		Warnings:        nonNilStrings(sd.Warnings),
		SampledAt:       &sampledAt,
	}, nil
}

func (s *Server) handleGetAssetSampleData(w http.ResponseWriter, r *http.Request) {
	user, scope, ok := s.requireDomainScope(w, r, "catalog:sample_data:read", "metadata:read")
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
		WriteError(w, r, http.StatusForbidden, "forbidden", "You do not have metadata:read access to this asset's domain")
		return
	}

	dto, err := s.loadRedactedSampleData(ctx, assetID)
	if err != nil {
		s.logger.Error("sample_data_load_failed", "request_id", RequestIDFromContext(ctx), "error", err)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load sample data")
		return
	}

	// Audit read without ever logging row values.
	_ = recordAuditQ(ctx, s.pool.Queries, AuditEntry{
		Actor:        user,
		Action:       "asset.sample_data_viewed",
		ResourceType: "catalog_asset",
		ResourceID:   assetID.String(),
		Metadata: map[string]any{
			"asset_id":          assetID.String(),
			"fqn":               asset.AssetKey,
			"has_sample_data":   dto.HasSampleData,
			"row_count_sampled": dto.RowCountSampled,
			"redacted_count":    len(dto.RedactedColumns),
		},
	})
	WriteJSON(w, http.StatusOK, dto)
}

func (s *Server) handleListAssetSampleQueries(w http.ResponseWriter, r *http.Request) {
	_, scope, ok := s.requireDomainScope(w, r, "catalog:sample_queries:read", "metadata:read")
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
		WriteError(w, r, http.StatusForbidden, "forbidden", "You do not have metadata:read access to this asset's domain")
		return
	}
	rows, err := s.pool.Queries.ListAssetSampleQueriesByAssetID(ctx, pgUUID(assetID))
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load sample queries")
		return
	}
	out := make([]sampleQueryDTO, 0, len(rows))
	for _, q := range rows {
		var avgMs *int
		if q.AvgDurationMs.Valid {
			v := int(q.AvgDurationMs.Int32)
			avgMs = &v
		}
		out = append(out, sampleQueryDTO{
			ID:             uuid.UUID(q.ID.Bytes).String(),
			AssetID:        uuid.UUID(q.AssetID.Bytes).String(),
			Title:          q.Title,
			Description:    q.Description,
			SQLText:        q.SqlText,
			Language:       q.Language,
			Source:         q.Source,
			ExecutionCount: int(q.ExecutionCount),
			AvgDurationMs:  avgMs,
			LastExecutedAt: nullableTime(q.LastExecutedAt),
			IsPublic:       q.IsPublic,
			CreatedBy:      uuidPtrFromPg(q.CreatedBy),
			CreatedByName:  nullableText(q.CreatedByName),
			CreatedAt:      q.CreatedAt.Time.UTC().Format(time.RFC3339),
			UpdatedAt:      q.UpdatedAt.Time.UTC().Format(time.RFC3339),
		})
	}
	WriteJSON(w, http.StatusOK, map[string]any{"queries": out})
}

func (s *Server) requireAssetWrite(w http.ResponseWriter, r *http.Request) (*auth.DBUser, sqlcdb.GetCatalogAssetRow, bool) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, "unauthenticated", "A valid session is required")
		return nil, sqlcdb.GetCatalogAssetRow{}, false
	}
	assetID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid asset id")
		return nil, sqlcdb.GetCatalogAssetRow{}, false
	}
	asset, err := s.pool.Queries.GetCatalogAsset(r.Context(), pgUUID(assetID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Asset not found")
			return nil, sqlcdb.GetCatalogAssetRow{}, false
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load asset")
		return nil, sqlcdb.GetCatalogAssetRow{}, false
	}
	var domainPtr *uuid.UUID
	if asset.DomainID.Valid {
		d := uuid.UUID(asset.DomainID.Bytes)
		domainPtr = &d
	}
	if !authzCanAny(user, domainPtr, "catalog:sample_queries:write", "catalog:write", "metadata:write") {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Missing required permission: catalog:sample_queries:write")
		return nil, sqlcdb.GetCatalogAssetRow{}, false
	}
	return user, asset, true
}

func (s *Server) handleCreateAssetSampleQuery(w http.ResponseWriter, r *http.Request) {
	user, asset, ok := s.requireAssetWrite(w, r)
	if !ok {
		return
	}
	var req struct {
		Title       string `json:"title"`
		Description string `json:"description"`
		SQLText     string `json:"sql_text"`
		IsPublic    bool   `json:"is_public"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid JSON body")
		return
	}
	title := strings.TrimSpace(req.Title)
	sqlText := strings.TrimSpace(req.SQLText)
	if title == "" || sqlText == "" {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "title and sql_text are required")
		return
	}
	if len(sqlText) > 16384 {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "sql_text exceeds 16 KB limit")
		return
	}
	ctx := r.Context()
	created, err := s.pool.Queries.CreateManualSampleQuery(ctx, sqlcdb.CreateManualSampleQueryParams{
		AssetID:     asset.ID,
		Title:       title,
		Description: strings.TrimSpace(req.Description),
		SqlText:     sqlText,
		IsPublic:    req.IsPublic,
		SqlHash:     catalog.NormalizeSQLHash(sqlText),
		CreatedBy:   pgUUID(user.ID),
	})
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "duplicate") || strings.Contains(strings.ToLower(err.Error()), "unique") {
			WriteError(w, r, http.StatusConflict, "conflict", "An identical manual sample query already exists on this asset")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to create sample query")
		return
	}
	qid := uuid.UUID(created.ID.Bytes).String()
	_ = recordAuditQ(ctx, s.pool.Queries, AuditEntry{
		Actor:        user,
		Action:       "asset.sample_query_created",
		ResourceType: "asset_sample_query",
		ResourceID:   qid,
		After:        map[string]any{"title": title, "is_public": req.IsPublic},
		Metadata: map[string]any{
			"asset_id":  uuid.UUID(asset.ID.Bytes).String(),
			"title":     title,
			"is_public": req.IsPublic,
		},
	})
	name := user.DisplayName
	WriteJSON(w, http.StatusCreated, sampleQueryDTO{
		ID:            qid,
		AssetID:       uuid.UUID(created.AssetID.Bytes).String(),
		Title:         created.Title,
		Description:   created.Description,
		SQLText:       created.SqlText,
		Language:      created.Language,
		Source:        created.Source,
		IsPublic:      created.IsPublic,
		CreatedBy:     uuidPtrFromPg(created.CreatedBy),
		CreatedByName: &name,
		CreatedAt:     created.CreatedAt.Time.UTC().Format(time.RFC3339),
		UpdatedAt:     created.UpdatedAt.Time.UTC().Format(time.RFC3339),
	})
}

func (s *Server) handlePatchAssetSampleQuery(w http.ResponseWriter, r *http.Request) {
	user, asset, ok := s.requireAssetWrite(w, r)
	if !ok {
		return
	}
	qid, err := uuid.Parse(chi.URLParam(r, "qid"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid sample query id")
		return
	}
	ctx := r.Context()
	existing, err := s.pool.Queries.GetSampleQueryByID(ctx, pgUUID(qid))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Sample query not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load sample query")
		return
	}
	if uuid.UUID(existing.AssetID.Bytes) != uuid.UUID(asset.ID.Bytes) {
		WriteError(w, r, http.StatusNotFound, "not_found", "Sample query not found on this asset")
		return
	}
	var req struct {
		Title       *string `json:"title"`
		Description *string `json:"description"`
		SQLText     *string `json:"sql_text"`
		IsPublic    *bool   `json:"is_public"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid JSON body")
		return
	}
	title := existing.Title
	if req.Title != nil {
		title = strings.TrimSpace(*req.Title)
	}
	desc := existing.Description
	if req.Description != nil {
		desc = strings.TrimSpace(*req.Description)
	}
	sqlText := existing.SqlText
	if req.SQLText != nil {
		sqlText = strings.TrimSpace(*req.SQLText)
	}
	isPublic := existing.IsPublic
	if req.IsPublic != nil {
		isPublic = *req.IsPublic
	}
	if title == "" || sqlText == "" {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "title and sql_text cannot be empty")
		return
	}
	updated, err := s.pool.Queries.UpdateManualSampleQuery(ctx, sqlcdb.UpdateManualSampleQueryParams{
		ID:          pgUUID(qid),
		AssetID:     asset.ID,
		Title:       title,
		Description: desc,
		SqlText:     sqlText,
		IsPublic:    isPublic,
		SqlHash:     catalog.NormalizeSQLHash(sqlText),
	})
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "duplicate") || strings.Contains(strings.ToLower(err.Error()), "unique") {
			WriteError(w, r, http.StatusConflict, "conflict", "A sample query with identical SQL already exists on this asset")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to update sample query")
		return
	}
	_ = recordAuditQ(ctx, s.pool.Queries, AuditEntry{
		Actor:        user,
		Action:       "asset.sample_query_updated",
		ResourceType: "asset_sample_query",
		ResourceID:   qid.String(),
		After:        map[string]any{"title": title, "is_public": isPublic},
		Metadata: map[string]any{
			"asset_id":  uuid.UUID(asset.ID.Bytes).String(),
			"title":     title,
			"is_public": isPublic,
		},
	})
	var avgMs *int
	if updated.AvgDurationMs.Valid {
		v := int(updated.AvgDurationMs.Int32)
		avgMs = &v
	}
	WriteJSON(w, http.StatusOK, sampleQueryDTO{
		ID:             uuid.UUID(updated.ID.Bytes).String(),
		AssetID:        uuid.UUID(updated.AssetID.Bytes).String(),
		Title:          updated.Title,
		Description:    updated.Description,
		SQLText:        updated.SqlText,
		Language:       updated.Language,
		Source:         updated.Source,
		ExecutionCount: int(updated.ExecutionCount),
		AvgDurationMs:  avgMs,
		LastExecutedAt: nullableTime(updated.LastExecutedAt),
		IsPublic:       updated.IsPublic,
		CreatedBy:      uuidPtrFromPg(updated.CreatedBy),
		CreatedAt:      updated.CreatedAt.Time.UTC().Format(time.RFC3339),
		UpdatedAt:      updated.UpdatedAt.Time.UTC().Format(time.RFC3339),
	})
}

func (s *Server) handleDeleteAssetSampleQuery(w http.ResponseWriter, r *http.Request) {
	user, asset, ok := s.requireAssetWrite(w, r)
	if !ok {
		return
	}
	qid, err := uuid.Parse(chi.URLParam(r, "qid"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid sample query id")
		return
	}
	ctx := r.Context()
	n, err := s.pool.Queries.DeleteSampleQuery(ctx, sqlcdb.DeleteSampleQueryParams{
		ID:      pgUUID(qid),
		AssetID: asset.ID,
	})
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to delete sample query")
		return
	}
	if n == 0 {
		WriteError(w, r, http.StatusNotFound, "not_found", "Sample query not found")
		return
	}
	_ = recordAuditQ(ctx, s.pool.Queries, AuditEntry{
		Actor:        user,
		Action:       "asset.sample_query_deleted",
		ResourceType: "asset_sample_query",
		ResourceID:   qid.String(),
		Metadata: map[string]any{
			"asset_id": uuid.UUID(asset.ID.Bytes).String(),
		},
	})
	w.WriteHeader(http.StatusNoContent)
}
