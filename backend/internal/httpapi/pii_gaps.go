package httpapi

import (
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"lensadata/backend/internal/auth"
	"lensadata/backend/internal/catalog"
	sqlcdb "lensadata/backend/internal/db"
	"lensadata/backend/internal/jobs"
)

type piiPolicyGapDTO struct {
	ID                   string  `json:"id"`
	AssetID              string  `json:"asset_id"`
	AssetFQN             string  `json:"asset_fqn"`
	AssetName            string  `json:"asset_name"`
	Platform             string  `json:"platform"`
	ServiceID            *string `json:"service_id,omitempty"`
	DomainID             string  `json:"domain_id"`
	DomainSlug           string  `json:"domain_slug"`
	DomainName           string  `json:"domain_name"`
	ColumnName           string  `json:"column_name"`
	ClassificationID     string  `json:"classification_id"`
	ClassificationCode   string  `json:"classification_code"`
	ClassificationName   string  `json:"classification_name"`
	ClassificationColor  string  `json:"classification_color"`
	ClassificationSource string  `json:"classification_source"`
	SourceAssetID        *string `json:"source_asset_id,omitempty"`
	SourceAssetFQN       *string `json:"source_asset_fqn,omitempty"`
	Severity             int     `json:"severity"`
	GapType              string  `json:"gap_type"`
	Status               string  `json:"status"`
	WaiverReason         *string `json:"waiver_reason,omitempty"`
	WaivedBy             *string `json:"waived_by,omitempty"`
	WaivedByEmail        *string `json:"waived_by_email,omitempty"`
	WaivedUntil          *string `json:"waived_until,omitempty"`
	DetectedAt           string  `json:"detected_at"`
	ResolvedAt           *string `json:"resolved_at,omitempty"`
	LastCheckedAt        string  `json:"last_checked_at"`
}

type assetOpenPiiGapDTO struct {
	ID                   string  `json:"id"`
	ColumnName           string  `json:"column_name"`
	ClassificationCode   string  `json:"classification_code"`
	ClassificationName   string  `json:"classification_name"`
	ClassificationSource string  `json:"classification_source"`
	SourceAssetID        *string `json:"source_asset_id,omitempty"`
	SourceAssetFQN       *string `json:"source_asset_fqn,omitempty"`
	Severity             int     `json:"severity"`
	GapType              string  `json:"gap_type"`
	Status               string  `json:"status"`
	DetectedAt           string  `json:"detected_at"`
}

type piiGapActionReq struct {
	Action      string  `json:"action"` // acknowledge | waive | reopen
	Reason      string  `json:"reason"`
	WaivedUntil *string `json:"waived_until"`
}

func (s *Server) handleListPiiGaps(w http.ResponseWriter, r *http.Request) {
	_, scope, ok := s.requireDomainScope(w, r, "scorecard:read", "catalog:security:read", "metadata:read", "admin:manage")
	if !ok {
		return
	}
	q := r.URL.Query()
	lim, off := 50, 0
	if v := strings.TrimSpace(q.Get("limit")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 {
			lim = min(n, 200)
		}
	}
	if v := strings.TrimSpace(q.Get("offset")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			off = n
		}
	}

	var domID, svcID pgtype.UUID
	if v := strings.TrimSpace(q.Get("domain_id")); v != "" {
		id, err := uuid.Parse(v)
		if err != nil {
			WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid domain_id")
			return
		}
		domID = pgUUID(id)
	}
	if v := strings.TrimSpace(q.Get("service_id")); v != "" {
		id, err := uuid.Parse(v)
		if err != nil {
			WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid service_id")
			return
		}
		svcID = pgUUID(id)
	}
	var minSev pgtype.Int2
	if v := strings.TrimSpace(q.Get("severity")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 && n <= 5 {
			minSev = pgtype.Int2{Int16: int16(n), Valid: true}
		}
	}

	rows, err := s.pool.Queries.ListPiiPolicyGaps(r.Context(), sqlcdb.ListPiiPolicyGapsParams{
		IncludeAll:           scope.includeAll,
		DomainIds:            scope.domainIDs,
		Status:               textOrNull(strings.ToLower(strings.TrimSpace(q.Get("status")))),
		DomainID:             domID,
		ServiceID:            svcID,
		ClassificationSource: textOrNull(strings.ToLower(strings.TrimSpace(q.Get("classification_source")))),
		MinSeverity:          minSev,
		Q:                    textOrNull(q.Get("q")),
		Lim:                  int32(lim),
		Off:                  int32(off),
	})
	if err != nil {
		s.logger.Error("pii_gaps_list_failed", "request_id", RequestIDFromContext(r.Context()), "error", err)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to list PII policy gaps")
		return
	}

	items := make([]piiPolicyGapDTO, 0, len(rows))
	total := 0
	for _, row := range rows {
		items = append(items, piiPolicyGapDTO{
			ID:                   uuidString(row.ID),
			AssetID:              uuidString(row.AssetID),
			AssetFQN:             row.AssetFqn,
			AssetName:            row.AssetName,
			Platform:             row.Platform,
			ServiceID:            uuidPtrFromPg(row.ServiceID),
			DomainID:             uuidString(row.DomainID),
			DomainSlug:           row.DomainSlug,
			DomainName:           row.DomainName,
			ColumnName:           row.ColumnName,
			ClassificationID:     uuidString(row.ClassificationID),
			ClassificationCode:   row.ClassificationCode,
			ClassificationName:   row.ClassificationName,
			ClassificationColor:  row.ClassificationColor,
			ClassificationSource: row.ClassificationSource,
			SourceAssetID:        uuidPtrFromPg(row.SourceAssetID),
			SourceAssetFQN:       nullableText(row.SourceAssetFqn),
			Severity:             int(row.Severity),
			GapType:              row.GapType,
			Status:               row.Status,
			WaiverReason:         nullableText(row.WaiverReason),
			WaivedBy:             uuidPtrFromPg(row.WaivedBy),
			WaivedByEmail:        nullableText(row.WaivedByEmail),
			WaivedUntil:          nullableTime(row.WaivedUntil),
			DetectedAt:           row.DetectedAt.Time.UTC().Format(time.RFC3339),
			ResolvedAt:           nullableTime(row.ResolvedAt),
			LastCheckedAt:        row.LastCheckedAt.Time.UTC().Format(time.RFC3339),
		})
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

func (s *Server) handlePiiGapsSummary(w http.ResponseWriter, r *http.Request) {
	_, scope, ok := s.requireDomainScope(w, r, "scorecard:read", "catalog:security:read", "metadata:read", "admin:manage")
	if !ok {
		return
	}
	ctx := r.Context()

	var openTotal, openPropagated, openManual, ackTotal, waivedTotal, resolved30d int
	if err := s.pool.QueryRow(ctx, `
		SELECT
			COUNT(*) FILTER (WHERE g.status = 'open')::int,
			COUNT(*) FILTER (WHERE g.status = 'open' AND g.classification_source = 'propagated')::int,
			COUNT(*) FILTER (WHERE g.status = 'open' AND g.classification_source = 'manual')::int,
			COUNT(*) FILTER (WHERE g.status = 'acknowledged')::int,
			COUNT(*) FILTER (WHERE g.status = 'waived')::int,
			COUNT(*) FILTER (WHERE g.status = 'resolved' AND g.resolved_at >= now() - interval '30 days')::int
		FROM pii_policy_gaps g
		JOIN catalog_assets a ON a.id = g.asset_id
		WHERE ($1::bool OR a.domain_id = ANY($2::uuid[]))
	`, scope.includeAll, scope.domainIDs).Scan(
		&openTotal, &openPropagated, &openManual, &ackTotal, &waivedTotal, &resolved30d,
	); err != nil {
		s.logger.Error("pii_gaps_summary_failed", "request_id", RequestIDFromContext(ctx), "error", err)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load PII gap summary")
		return
	}

	var totalPiiCols int
	_ = s.pool.QueryRow(ctx, `
		SELECT COUNT(DISTINCT (ac.asset_id, lower(trim(ac.column_name))))::int
		FROM asset_classifications ac
		JOIN catalog_assets a ON a.id = ac.asset_id
		JOIN classifications c ON c.id = ac.classification_id
		WHERE lower(a.platform) = 'snowflake'
		  AND a.deleted_in_source_at IS NULL
		  AND COALESCE(a.meta->>'stub', 'false') <> 'true'
		  AND c.severity >= 2
		  AND ac.column_name IS NOT NULL
		  AND trim(ac.column_name) <> ''
		  AND ($1::bool OR a.domain_id = ANY($2::uuid[]))
	`, scope.includeAll, scope.domainIDs).Scan(&totalPiiCols)

	var unprotectedCols int
	_ = s.pool.QueryRow(ctx, `
		SELECT COUNT(DISTINCT (g.asset_id, lower(g.column_name)))::int
		FROM pii_policy_gaps g
		JOIN catalog_assets a ON a.id = g.asset_id
		WHERE g.status IN ('open', 'acknowledged')
		  AND ($1::bool OR a.domain_id = ANY($2::uuid[]))
	`, scope.includeAll, scope.domainIDs).Scan(&unprotectedCols)

	compliancePct := 100.0
	if totalPiiCols > 0 {
		protected := max(0, totalPiiCols-unprotectedCols)
		compliancePct = math.Round((float64(protected)/float64(totalPiiCols))*1000) / 10
	}

	type domainGapBreakdown struct {
		DomainID   string `json:"domain_id"`
		DomainSlug string `json:"domain_slug"`
		DomainName string `json:"domain_name"`
		OpenCount  int    `json:"open_count"`
		Waived     int    `json:"waived_count"`
	}
	byDomain := []domainGapBreakdown{}
	if drows, derr := s.pool.Query(ctx, `
		SELECT
			d.id, d.slug, d.name,
			COUNT(*) FILTER (WHERE g.status IN ('open', 'acknowledged'))::int AS open_cnt,
			COUNT(*) FILTER (WHERE g.status = 'waived')::int AS waived_cnt
		FROM pii_policy_gaps g
		JOIN catalog_assets a ON a.id = g.asset_id
		JOIN domains d ON d.id = a.domain_id
		WHERE ($1::bool OR a.domain_id = ANY($2::uuid[]))
		  AND g.status IN ('open', 'acknowledged', 'waived')
		GROUP BY d.id, d.slug, d.name
		ORDER BY open_cnt DESC, d.name ASC
	`, scope.includeAll, scope.domainIDs); derr == nil {
		for drows.Next() {
			var did pgtype.UUID
			var item domainGapBreakdown
			if drows.Scan(&did, &item.DomainSlug, &item.DomainName, &item.OpenCount, &item.Waived) == nil {
				item.DomainID = uuidString(did)
				byDomain = append(byDomain, item)
			}
		}
		drows.Close()
	}

	WriteJSON(w, http.StatusOK, map[string]any{
		"open_total":          openTotal,
		"open_propagated":     openPropagated,
		"open_manual":         openManual,
		"acknowledged_total":  ackTotal,
		"waived_total":        waivedTotal,
		"resolved_30d":        resolved30d,
		"total_pii_columns":   totalPiiCols,
		"compliance_rate_pct": compliancePct,
		"by_domain":           byDomain,
	})
}

func (s *Server) handlePiiGapAction(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, "unauthenticated", "A valid session is required")
		return
	}
	gapID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid gap id")
		return
	}
	var req piiGapActionReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid JSON body")
		return
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	var nextStatus string
	switch action {
	case "acknowledge":
		nextStatus = "acknowledged"
	case "waive":
		nextStatus = "waived"
		if strings.TrimSpace(req.Reason) == "" {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "reason is required when waiving a PII gap", ErrorDetail{Path: "/reason", Message: "required"})
			return
		}
	case "reopen":
		nextStatus = "open"
	default:
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "action must be acknowledge, waive, or reopen")
		return
	}

	var waivedUntil pgtype.Timestamptz
	if req.WaivedUntil != nil && strings.TrimSpace(*req.WaivedUntil) != "" {
		t, perr := parseFlexibleTime(strings.TrimSpace(*req.WaivedUntil), true)
		if perr != nil {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Invalid waived_until timestamp")
			return
		}
		waivedUntil = pgtype.Timestamptz{Time: t, Valid: true}
	}

	ctx := r.Context()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to start transaction")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := sqlcdb.New(tx)

	cur, gerr := q.GetPiiPolicyGapByID(ctx, pgUUID(gapID))
	if gerr != nil {
		if errors.Is(gerr, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "PII policy gap not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load PII gap")
		return
	}

	domUUID := uuid.UUID(cur.DomainID.Bytes)
	canAct := isGlobalAdmin(user) ||
		hasRoleInDomain(user, "data_owner", domUUID) ||
		hasRoleInDomain(user, "data_steward", domUUID) ||
		authzCanAny(user, &domUUID, "admin:manage", "approvals:decide", "metadata:write")
	if !canAct {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Data Steward, Data Owner, or Admin role required to update PII gaps")
		return
	}

	var waivedBy pgtype.UUID
	var reason pgtype.Text
	if nextStatus == "waived" {
		waivedBy = pgUUID(user.ID)
		reason = textOrNull(req.Reason)
	} else if nextStatus == "acknowledged" && strings.TrimSpace(req.Reason) != "" {
		reason = textOrNull(req.Reason)
	}

	updated, uerr := q.UpdatePiiPolicyGapAction(ctx, sqlcdb.UpdatePiiPolicyGapActionParams{
		ID:           cur.ID,
		Status:       nextStatus,
		WaiverReason: reason,
		WaivedBy:     waivedBy,
		WaivedUntil:  waivedUntil,
	})
	if uerr != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to update PII gap")
		return
	}

	_ = recordAuditQ(ctx, q, AuditEntry{
		Actor:        user,
		Action:       "governance.pii_gap." + action,
		ResourceType: "pii_policy_gap",
		ResourceID:   gapID.String(),
		Before: map[string]any{
			"status":        cur.Status,
			"waiver_reason": nullableText(cur.WaiverReason),
			"waived_until":  nullableTime(cur.WaivedUntil),
		},
		After: map[string]any{
			"status":        updated.Status,
			"waiver_reason": nullableText(updated.WaiverReason),
			"waived_until":  nullableTime(updated.WaivedUntil),
		},
		Metadata: map[string]any{
			"asset_id":            uuidString(cur.AssetID),
			"asset_fqn":           cur.AssetFqn,
			"column_name":         cur.ColumnName,
			"classification_code": cur.ClassificationCode,
		},
	})

	if err := tx.Commit(ctx); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit PII gap action")
		return
	}

	WriteJSON(w, http.StatusOK, map[string]any{
		"id":            uuidString(updated.ID),
		"status":        updated.Status,
		"waiver_reason": nullableText(updated.WaiverReason),
		"waived_until":  nullableTime(updated.WaivedUntil),
	})
}

func (s *Server) handleScanPiiGaps(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, "unauthenticated", "A valid session is required")
		return
	}
	allowed := isGlobalAdmin(user) ||
		authzCanAny(user, nil, "admin:manage", "metadata:write", "approvals:decide")
	if !allowed {
		for _, b := range user.Subject.Bindings {
			if b.Role == "data_steward" || b.Role == "data_owner" {
				allowed = true
				break
			}
		}
	}
	if !allowed {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Admin, Data Owner, or Data Steward role required to run a PII gap scan")
		return
	}

	ctx := r.Context()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to start scan transaction")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	res, serr := catalog.ReconcilePiiPolicyGaps(ctx, tx, nil)
	if serr != nil {
		s.logger.Error("pii_gap_scan_failed", "request_id", RequestIDFromContext(ctx), "error", serr)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to scan PII policy gaps")
		return
	}
	if len(res.NewlyOpened) > 0 && s.piiGapAlertEnqueue != nil && s.cfg != nil && s.cfg.AlertWebhookURL != "" {
		_, _ = s.piiGapAlertEnqueue(ctx, tx, jobs.PiiGapAlertArgs{
			Trigger: "manual_scan",
			Gaps:    res.NewlyOpened,
		})
	}
	_ = RecordAudit(ctx, tx, AuditEntry{
		Actor:        user,
		Action:       "governance.pii_gap.scan",
		ResourceType: "system",
		ResourceID:   "pii_policy_gaps",
		Metadata: map[string]any{
			"opened":   res.Opened,
			"reopened": res.Reopened,
			"resolved": res.Resolved,
		},
	})
	if err := tx.Commit(ctx); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit scan")
		return
	}

	WriteJSON(w, http.StatusOK, map[string]any{
		"opened":   res.Opened,
		"reopened": res.Reopened,
		"resolved": res.Resolved,
	})
}
