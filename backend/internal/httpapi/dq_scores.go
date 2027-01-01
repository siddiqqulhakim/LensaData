package httpapi

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	sqlcdb "lensadata/backend/internal/db"
)

type dqCurrentScoreDTO struct {
	ID              string   `json:"id"`
	AssetID         string   `json:"asset_id"`
	AssetFQN        string   `json:"asset_fqn"`
	AssetName       string   `json:"asset_name,omitempty"`
	ServiceName     string   `json:"service_name,omitempty"`
	DomainSlug      *string  `json:"domain_slug,omitempty"`
	DomainName      *string  `json:"domain_name,omitempty"`
	DataProductCode *string  `json:"data_product_code"`
	Dimension       string   `json:"dimension"`
	ScorePct        *float64 `json:"score_pct"`
	Status          string   `json:"status"`
	TestsTotal      int      `json:"tests_total"`
	TestsPassed     int      `json:"tests_passed"`
	TestsFailed     int      `json:"tests_failed"`
	TestsWarned     int      `json:"tests_warned"`
	TestsError      int      `json:"tests_error"`
	TestsSkipped    int      `json:"tests_skipped"`
	TestsNotRun     int      `json:"tests_not_run"`
	RunID           *string  `json:"run_id"`
	SourceSystem    string   `json:"source_system"`
	ComputedAt      string   `json:"computed_at"`
	SyncedAt        string   `json:"synced_at"`
}

func (s *Server) handleListDqScores(w http.ResponseWriter, r *http.Request) {
	_, scope, ok := s.requireDomainScope(w, r, "quality:read", "metadata:read")
	if !ok {
		return
	}
	q := r.URL.Query()
	pageSize := 25
	if raw := q.Get("page_size"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 1 {
			pageSize = min(n, 200)
		}
	} else if raw := q.Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 1 {
			pageSize = min(n, 200)
		}
	}
	page := 1
	if raw := q.Get("page"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 1 {
			page = n
		}
	}
	off := (page - 1) * pageSize
	if raw := q.Get("offset"); raw != "" && q.Get("page") == "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 0 {
			off = n
			page = off/pageSize + 1
		}
	}

	var assetID pgtype.UUID
	if raw := strings.TrimSpace(q.Get("asset_id")); raw != "" {
		id, err := uuid.Parse(raw)
		if err != nil {
			WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid asset_id")
			return
		}
		assetID = pgUUID(id)
	}
	text := func(k string) pgtype.Text {
		v := strings.TrimSpace(q.Get(k))
		return pgtype.Text{String: v, Valid: v != ""}
	}

	ctx := r.Context()
	rows, err := s.pool.Queries.ListDqCurrentScores(ctx, sqlcdb.ListDqCurrentScoresParams{
		IncludeAll:      scope.includeAll,
		DomainIds:       scope.domainIDs,
		DomainSlug:      text("domain"),
		Service:         pgtype.Text{String: strings.ToLower(strings.TrimSpace(q.Get("service"))), Valid: strings.TrimSpace(q.Get("service")) != ""},
		AssetID:         assetID,
		Fqn:             text("fqn"),
		DataProductCode: text("data_product_code"),
		Dimension:       text("dimension"),
		Status:          text("status"),
		SourceSystem:    text("source_system"),
		Q:               text("q"),
		Lim:             int32(pageSize),
		Off:             int32(off),
	})
	if err != nil {
		s.logger.Error("dq_scores_list_failed", "request_id", RequestIDFromContext(ctx), "error", err)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to list DQ scores")
		return
	}
	total, _ := s.pool.Queries.CountDqCurrentScores(ctx, sqlcdb.CountDqCurrentScoresParams{
		IncludeAll:      scope.includeAll,
		DomainIds:       scope.domainIDs,
		DomainSlug:      text("domain"),
		Service:         pgtype.Text{String: strings.ToLower(strings.TrimSpace(q.Get("service"))), Valid: strings.TrimSpace(q.Get("service")) != ""},
		AssetID:         assetID,
		Fqn:             text("fqn"),
		DataProductCode: text("data_product_code"),
		Dimension:       text("dimension"),
		Status:          text("status"),
		SourceSystem:    text("source_system"),
		Q:               text("q"),
	})

	items := make([]dqCurrentScoreDTO, 0, len(rows))
	for _, r := range rows {
		var sp *float64
		if r.HasScore {
			v := r.ScorePct
			sp = &v
		}
		items = append(items, dqCurrentScoreDTO{
			ID:              uuid.UUID(r.ID.Bytes).String(),
			AssetID:         uuid.UUID(r.AssetID.Bytes).String(),
			AssetFQN:        r.AssetFqn,
			AssetName:       r.AssetName,
			ServiceName:     r.ServiceName,
			DomainSlug:      nullableText(r.DomainSlug),
			DomainName:      nullableText(r.DomainName),
			DataProductCode: nullableText(r.DataProductCode),
			Dimension:       r.Dimension,
			ScorePct:        sp,
			Status:          r.Status,
			TestsTotal:      int(r.TestsTotal),
			TestsPassed:     int(r.TestsPassed),
			TestsFailed:     int(r.TestsFailed),
			TestsWarned:     int(r.TestsWarned),
			TestsError:      int(r.TestsError),
			TestsSkipped:    int(r.TestsSkipped),
			TestsNotRun:     int(r.TestsNotRun),
			RunID:           nullableText(r.RunID),
			SourceSystem:    r.SourceSystem,
			ComputedAt:      r.ComputedAt.Time.UTC().Format(time.RFC3339),
			SyncedAt:        r.SyncedAt.Time.UTC().Format(time.RFC3339),
		})
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"items":     items,
		"total":     int(total),
		"page":      page,
		"page_size": pageSize,
	})
}

func (s *Server) handleGetAssetDqScore(w http.ResponseWriter, r *http.Request) {
	_, scope, ok := s.requireDomainScope(w, r, "quality:read", "metadata:read")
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

	rows, err := s.pool.Queries.ListDqCurrentScoresForAsset(ctx, pgUUID(assetID))
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load DQ score")
		return
	}

	var overall *dqCurrentScoreDTO
	byDim := make([]dqCurrentScoreDTO, 0)
	for _, r := range rows {
		var sp *float64
		if r.HasScore {
			v := r.ScorePct
			sp = &v
		}
		dto := dqCurrentScoreDTO{
			ID:              uuid.UUID(r.ID.Bytes).String(),
			AssetID:         uuid.UUID(r.AssetID.Bytes).String(),
			AssetFQN:        r.AssetFqn,
			DataProductCode: nullableText(r.DataProductCode),
			Dimension:       r.Dimension,
			ScorePct:        sp,
			Status:          r.Status,
			TestsTotal:      int(r.TestsTotal),
			TestsPassed:     int(r.TestsPassed),
			TestsFailed:     int(r.TestsFailed),
			TestsWarned:     int(r.TestsWarned),
			TestsError:      int(r.TestsError),
			TestsSkipped:    int(r.TestsSkipped),
			TestsNotRun:     int(r.TestsNotRun),
			RunID:           nullableText(r.RunID),
			SourceSystem:    r.SourceSystem,
			ComputedAt:      r.ComputedAt.Time.UTC().Format(time.RFC3339),
			SyncedAt:        r.SyncedAt.Time.UTC().Format(time.RFC3339),
		}
		if strings.EqualFold(r.Dimension, "overall") {
			if overall == nil {
				c := dto
				overall = &c
			}
		} else {
			byDim = append(byDim, dto)
		}
	}

	WriteJSON(w, http.StatusOK, map[string]any{
		"asset_id":               uuid.UUID(asset.ID.Bytes).String(),
		"fqn":                    asset.AssetKey,
		"overall":                overall,
		"by_dimension":           byDim,
		"source_system_priority": "dbt",
	})
}
