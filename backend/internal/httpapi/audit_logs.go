package httpapi

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"net/http"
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

const (
	auditDefaultLimit = 50
	auditMaxLimit     = 200
	auditExportLimit  = 10000
)

func parseAuditListParams(r *http.Request, defaultLim, maxLim int) (sqlcdb.ListAuditLogsParams, int, int, error) {
	q := r.URL.Query()
	lim := defaultLim
	off := 0
	if v := strings.TrimSpace(q.Get("limit")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 {
			lim = min(n, maxLim)
		}
	}
	if v := strings.TrimSpace(q.Get("offset")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			off = n
		}
	}

	var actorID pgtype.UUID
	if v := strings.TrimSpace(q.Get("actor_user_id")); v != "" {
		id, err := uuid.Parse(v)
		if err != nil {
			return sqlcdb.ListAuditLogsParams{}, 0, 0, errors.New("invalid actor_user_id")
		}
		actorID = pgUUID(id)
	}

	var actionPrefix, actionExact pgtype.Text
	if act := strings.TrimSpace(q.Get("action")); act != "" {
		if strings.HasSuffix(act, "*") {
			actionPrefix = textOrNull(strings.TrimSuffix(act, "*"))
		} else if strings.HasSuffix(act, ".") {
			actionPrefix = textOrNull(act)
		} else {
			actionExact = textOrNull(act)
		}
	}

	var fromTS, toTS pgtype.Timestamptz
	if v := strings.TrimSpace(q.Get("from")); v != "" {
		t, err := parseFlexibleTime(v, false)
		if err != nil {
			return sqlcdb.ListAuditLogsParams{}, 0, 0, errors.New("invalid from timestamp (expected RFC3339 or YYYY-MM-DD)")
		}
		fromTS = pgtype.Timestamptz{Time: t, Valid: true}
	}
	if v := strings.TrimSpace(q.Get("to")); v != "" {
		t, err := parseFlexibleTime(v, true)
		if err != nil {
			return sqlcdb.ListAuditLogsParams{}, 0, 0, errors.New("invalid to timestamp (expected RFC3339 or YYYY-MM-DD)")
		}
		toTS = pgtype.Timestamptz{Time: t, Valid: true}
	}

	params := sqlcdb.ListAuditLogsParams{
		ActorUserID:  actorID,
		ActorEmail:   textOrNull(q.Get("actor_email")),
		ActionPrefix: actionPrefix,
		ActionExact:  actionExact,
		ResourceType: textOrNull(q.Get("resource_type")),
		ResourceID:   textOrNull(q.Get("resource_id")),
		Status:       textOrNull(strings.ToLower(strings.TrimSpace(q.Get("status")))),
		FromTs:       fromTS,
		ToTs:         toTS,
		Q:            textOrNull(q.Get("q")),
		Lim:          int32(lim),
		Off:          int32(off),
	}
	return params, lim, off, nil
}

func parseFlexibleTime(raw string, endOfDay bool) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t.UTC(), nil
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.UTC(), nil
	}
	if t, err := time.Parse("2006-01-02", raw); err == nil {
		if endOfDay {
			return t.UTC().Add(24*time.Hour - time.Nanosecond), nil
		}
		return t.UTC(), nil
	}
	return time.Time{}, errors.New("invalid time")
}

func auditDTOFromListRow(r sqlcdb.ListAuditLogsRow) auditLogDTO {
	return toAuditDTO(sqlcdb.AuditLog{
		ID:               r.ID,
		ActorUserID:      r.ActorUserID,
		ActorEmail:       r.ActorEmail,
		ActorDisplayName: r.ActorDisplayName,
		Action:           r.Action,
		ResourceType:     r.ResourceType,
		ResourceID:       r.ResourceID,
		Metadata:         r.Metadata,
		BeforeState:      r.BeforeState,
		AfterState:       r.AfterState,
		Diff:             r.Diff,
		RequestID:        r.RequestID,
		IpAddress:        r.IpAddress,
		UserAgent:        r.UserAgent,
		Status:           r.Status,
		CreatedAt:        r.CreatedAt,
	})
}

func auditDTOFromHistoryRow(r sqlcdb.ListAssetAuditHistoryRow) auditLogDTO {
	return toAuditDTO(sqlcdb.AuditLog{
		ID:               r.ID,
		ActorUserID:      r.ActorUserID,
		ActorEmail:       r.ActorEmail,
		ActorDisplayName: r.ActorDisplayName,
		Action:           r.Action,
		ResourceType:     r.ResourceType,
		ResourceID:       r.ResourceID,
		Metadata:         r.Metadata,
		BeforeState:      r.BeforeState,
		AfterState:       r.AfterState,
		Diff:             r.Diff,
		RequestID:        r.RequestID,
		IpAddress:        r.IpAddress,
		UserAgent:        r.UserAgent,
		Status:           r.Status,
		CreatedAt:        r.CreatedAt,
	})
}

func (s *Server) handleListAuditLogs(w http.ResponseWriter, r *http.Request) {
	params, lim, off, err := parseAuditListParams(r, auditDefaultLimit, auditMaxLimit)
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	rows, qerr := s.pool.Queries.ListAuditLogs(r.Context(), params)
	if qerr != nil {
		s.logger.Error("audit_logs_list_failed", "request_id", RequestIDFromContext(r.Context()), "error", qerr)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to list audit logs")
		return
	}
	items := make([]auditLogDTO, 0, len(rows))
	total := 0
	for _, row := range rows {
		items = append(items, auditDTOFromListRow(row))
		if int(row.Total) > total {
			total = int(row.Total)
		}
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"items":  items,
		"total":  total,
		"limit":  lim,
		"offset": off,
	})
}

func (s *Server) handleAuditLogFacets(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	actions, err := s.pool.Queries.ListAuditLogActions(ctx)
	if err != nil {
		s.logger.Error("audit_log_actions_failed", "request_id", RequestIDFromContext(ctx), "error", err)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load audit log facets")
		return
	}
	resourceTypes, err := s.pool.Queries.ListAuditLogResourceTypes(ctx)
	if err != nil {
		s.logger.Error("audit_log_resource_types_failed", "request_id", RequestIDFromContext(ctx), "error", err)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load audit log facets")
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"actions":        nonNilStrings(actions),
		"resource_types": nonNilStrings(resourceTypes),
		"statuses":       []string{"success", "denied", "failed"},
	})
}

func (s *Server) handleExportAuditLogs(w http.ResponseWriter, r *http.Request) {
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if format == "" {
		format = "csv"
	}
	if format != "csv" && format != "json" {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "format must be csv or json")
		return
	}
	params, _, _, err := parseAuditListParams(r, auditExportLimit, auditExportLimit)
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	params.Off = 0
	rows, qerr := s.pool.Queries.ListAuditLogs(r.Context(), params)
	if qerr != nil {
		s.logger.Error("audit_logs_export_failed", "request_id", RequestIDFromContext(r.Context()), "error", qerr)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to export audit logs")
		return
	}

	items := make([]auditLogDTO, 0, len(rows))
	for _, row := range rows {
		items = append(items, auditDTOFromListRow(row))
	}

	if format == "json" {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="lensadata-audit-logs.json"`)
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"exported_at": time.Now().UTC().Format(time.RFC3339),
			"count":       len(items),
			"items":       items,
		})
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="lensadata-audit-logs.csv"`)
	w.WriteHeader(http.StatusOK)
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{
		"created_at", "id", "status", "action", "resource_type", "resource_id",
		"actor_email", "actor_display_name", "actor_user_id", "request_id", "ip_address",
		"diff", "metadata",
	})
	for _, item := range items {
		deref := func(p *string) string {
			if p == nil {
				return ""
			}
			return *p
		}
		diffStr := ""
		if len(item.Diff) > 0 && string(item.Diff) != "null" {
			diffStr = string(item.Diff)
		}
		metaStr := ""
		if len(item.Metadata) > 0 && string(item.Metadata) != "null" {
			metaStr = string(item.Metadata)
		}
		_ = cw.Write([]string{
			SanitizeCSVCell(item.CreatedAt.UTC().Format(time.RFC3339)),
			SanitizeCSVCell(item.ID),
			SanitizeCSVCell(item.Status),
			SanitizeCSVCell(item.Action),
			SanitizeCSVCell(item.ResourceType),
			SanitizeCSVCell(deref(item.ResourceID)),
			SanitizeCSVCell(deref(item.ActorEmail)),
			SanitizeCSVCell(deref(item.ActorDisplayName)),
			SanitizeCSVCell(deref(item.ActorUserID)),
			SanitizeCSVCell(deref(item.RequestID)),
			SanitizeCSVCell(deref(item.IPAddress)),
			SanitizeCSVCell(diffStr),
			SanitizeCSVCell(metaStr),
		})
	}
	cw.Flush()
}

func (s *Server) handleAssetAuditHistory(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, "unauthenticated", "A valid session is required")
		return
	}
	assetID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid asset id")
		return
	}
	ctx := r.Context()
	var domID pgtype.UUID
	if aerr := s.pool.QueryRow(ctx, `SELECT domain_id FROM catalog_assets WHERE id = $1`, pgUUID(assetID)).Scan(&domID); aerr != nil {
		if errors.Is(aerr, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Asset not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load asset")
		return
	}
	var domPtr *uuid.UUID
	if domID.Valid {
		d := uuid.UUID(domID.Bytes)
		domPtr = &d
	}
	if !authzCanAny(user, domPtr, "catalog:read", "metadata:read", "audit:read", "admin:manage") {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Forbidden")
		return
	}

	lim, off := 30, 0
	if v := strings.TrimSpace(r.URL.Query().Get("limit")); v != "" {
		if n, perr := strconv.Atoi(v); perr == nil && n >= 1 {
			lim = min(n, 100)
		}
	}
	if v := strings.TrimSpace(r.URL.Query().Get("offset")); v != "" {
		if n, perr := strconv.Atoi(v); perr == nil && n >= 0 {
			off = n
		}
	}
	rows, qerr := s.pool.Queries.ListAssetAuditHistory(ctx, sqlcdb.ListAssetAuditHistoryParams{
		AssetID: assetID.String(),
		Lim:     int32(lim),
		Off:     int32(off),
	})
	if qerr != nil {
		s.logger.Error("asset_audit_history_failed", "request_id", RequestIDFromContext(ctx), "asset_id", assetID.String(), "error", qerr)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load asset history")
		return
	}
	items := make([]auditLogDTO, 0, len(rows))
	total := 0
	for _, row := range rows {
		items = append(items, auditDTOFromHistoryRow(row))
		if int(row.Total) > total {
			total = int(row.Total)
		}
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"asset_id": assetID.String(),
		"items":    items,
		"total":    total,
		"limit":    lim,
		"offset":   off,
	})
}
