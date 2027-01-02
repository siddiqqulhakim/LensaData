package httpapi

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"

	sqlcdb "lensadata/backend/internal/db"
)

type catalogColumnSearchItem struct {
	ID                  string  `json:"id"`
	ColumnName          string  `json:"column_name"`
	DataType            *string `json:"data_type"`
	ColumnDescription   string  `json:"column_description"`
	IsPrimaryKey        bool    `json:"is_primary_key"`
	IsForeignKey        bool    `json:"is_foreign_key"`
	IsMasked            bool    `json:"is_masked"`
	AssetID             string  `json:"asset_id"`
	AssetKey            string  `json:"asset_key"`
	AssetName           string  `json:"asset_name"`
	AssetType           string  `json:"asset_type"`
	Platform            string  `json:"platform"`
	ServiceName         string  `json:"service_name"`
	DatabaseName        string  `json:"database_name"`
	SchemaName          string  `json:"schema_name"`
	DomainSlug          *string `json:"domain_slug"`
	DomainName          *string `json:"domain_name"`
	CertificationStatus string   `json:"certification_status"`
	OwnerName           *string  `json:"owner_name"`
	SimilarityScore     *float64 `json:"similarity_score,omitempty"`
}

func (s *Server) handleCatalogColumnsSearch(w http.ResponseWriter, r *http.Request) {
	_, scope, ok := s.requireCatalogAccess(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	lim := defaultListLimit
	if v := q.Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 {
			lim = min(n, maxListLimit)
		}
	}
	off := 0
	if v := q.Get("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			off = n
		}
	}
	qText := strings.Join(strings.Fields(strings.TrimSpace(q.Get("q"))), " ")
	searchMode, merr := parseSearchMode(q.Get("search_mode"))
	if merr != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", merr.Error())
		return
	}
	domains := parseCSVParam(q.Get("domain"), false)
	platforms := parseCSVParam(q.Get("platform"), false)
	dataProducts := parseCSVParam(q.Get("data_product"), false)
	owners := parseCSVParam(q.Get("owner"), false)
	certs := parseCSVParam(q.Get("certification"), false)
	tags := parseCSVParam(q.Get("tag"), false)

	ctx := r.Context()
	if qText != "" && searchMode != "lexical" {
		items, total, effectiveMode, handled, herr := s.searchCatalogColumnsHybrid(
			ctx, scope, qText, domains, platforms, dataProducts, owners, certs, tags, searchMode, lim, off,
		)
		if herr != nil {
			s.logger.Error("catalog_columns_hybrid_search_failed", "request_id", RequestIDFromContext(ctx), "error", herr)
		} else if handled {
			WriteJSON(w, http.StatusOK, map[string]any{
				"columns":     items,
				"total":       total,
				"limit":       lim,
				"offset":      off,
				"search_mode": effectiveMode,
			})
			return
		}
	}

	rows, err := s.pool.Queries.SearchCatalogColumns(ctx, sqlcdb.SearchCatalogColumnsParams{
		IncludeAll:     scope.includeAll,
		DomainIds:      scope.domainIDs,
		Q:              textOrNull(qText),
		DomainSlugs:    domains,
		Platforms:      platforms,
		DataProducts:   dataProducts,
		Owners:         owners,
		Certifications: certs,
		Tags:           tags,
		Off:            int32(off),
		Lim:            int32(lim),
	})
	if err != nil {
		s.logger.Error("catalog_columns_search_failed", "request_id", RequestIDFromContext(ctx), "error", err)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to search columns")
		return
	}
	total, err := s.pool.Queries.CountCatalogColumns(ctx, sqlcdb.CountCatalogColumnsParams{
		IncludeAll:     scope.includeAll,
		DomainIds:      scope.domainIDs,
		Q:              textOrNull(qText),
		DomainSlugs:    domains,
		Platforms:      platforms,
		DataProducts:   dataProducts,
		Owners:         owners,
		Certifications: certs,
		Tags:           tags,
	})
	if err != nil {
		s.logger.Error("catalog_columns_count_failed", "request_id", RequestIDFromContext(ctx), "error", err)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to count columns")
		return
	}

	items := make([]catalogColumnSearchItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, catalogColumnSearchItem{
			ID:                  uuid.UUID(row.ID.Bytes).String(),
			ColumnName:          row.ColumnName,
			DataType:            nullableText(row.DataType),
			ColumnDescription:   row.ColumnDescription,
			IsPrimaryKey:        row.IsPrimaryKey,
			IsForeignKey:        row.IsForeignKey,
			IsMasked:            row.IsMasked,
			AssetID:             uuid.UUID(row.AssetID.Bytes).String(),
			AssetKey:            row.AssetKey,
			AssetName:           row.AssetName,
			AssetType:           row.AssetType,
			Platform:            row.Platform,
			ServiceName:         row.ServiceName,
			DatabaseName:        row.DatabaseName,
			SchemaName:          row.SchemaName,
			DomainSlug:          nullableText(row.DomainSlug),
			DomainName:          nullableText(row.DomainName),
			CertificationStatus: row.CertificationStatus,
			OwnerName:           nullableText(row.OwnerName),
		})
	}
	resp := map[string]any{
		"columns": items,
		"total":   int(total),
		"limit":   lim,
		"offset":  off,
	}
	if qText != "" {
		resp["search_mode"] = "lexical"
	}
	WriteJSON(w, http.StatusOK, resp)
}
