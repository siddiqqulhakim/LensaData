package httpapi

import (
	"context"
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

// createApprovalInput builds a 2-step approval request (data_steward -> data_owner).
type createApprovalInput struct {
	RequestType string
	TargetType  string
	TargetID    pgtype.UUID
	DomainID    pgtype.UUID
	BaseVersion *int
	Payload     []byte
	RequestedBy uuid.UUID
	// SkipSteward starts the request at pending_owner with step 1 skipped
	// (used by inline asset edits from steward/engineer/custodian roles).
	SkipSteward bool
}

// createApprovalWithSteps inserts the request + steps in the current tx and guards
// against duplicate active requests for (target_id, request_type).
func createApprovalWithSteps(ctx context.Context, q *sqlcdb.Queries, in createApprovalInput) (sqlcdb.ApprovalRequest, error) {
	if in.TargetID.Valid {
		exists, err := q.HasActiveApprovalRequest(ctx, sqlcdb.HasActiveApprovalRequestParams{
			TargetID: in.TargetID, RequestType: in.RequestType,
		})
		if err != nil {
			return sqlcdb.ApprovalRequest{}, err
		}
		if exists {
			return sqlcdb.ApprovalRequest{}, errConflict
		}
	}
	var bv pgtype.Int4
	if in.BaseVersion != nil {
		bv = pgtype.Int4{Int32: int32(*in.BaseVersion), Valid: true}
	}
	status := "pending_steward"
	step1Status := "pending"
	if in.SkipSteward {
		status = "pending_owner"
		step1Status = "skipped"
	}
	req, err := q.CreateApprovalRequest(ctx, sqlcdb.CreateApprovalRequestParams{
		RequestType: in.RequestType,
		TargetType:  in.TargetType,
		TargetID:    in.TargetID,
		DomainID:    in.DomainID,
		Status:      status,
		BaseVersion: bv,
		Payload:     in.Payload,
		RequestedBy: pgUUID(in.RequestedBy),
	})
	if err != nil {
		return sqlcdb.ApprovalRequest{}, err
	}
	if _, err := q.CreateApprovalStep(ctx, sqlcdb.CreateApprovalStepParams{
		RequestID: req.ID, StepOrder: 1, RequiredRole: "data_steward", Status: step1Status,
	}); err != nil {
		return sqlcdb.ApprovalRequest{}, err
	}
	if _, err := q.CreateApprovalStep(ctx, sqlcdb.CreateApprovalStepParams{
		RequestID: req.ID, StepOrder: 2, RequiredRole: "data_owner", Status: "pending",
	}); err != nil {
		return sqlcdb.ApprovalRequest{}, err
	}
	return req, nil
}

var errConflict = errors.New("conflict")

func (s *Server) handleApprovalsList(w http.ResponseWriter, r *http.Request) {
	user, scope, ok := s.requireDomainScope(w, r, "approvals:read", "metadata:read")
	if !ok {
		return
	}
	q := r.URL.Query()
	lim := 25
	if v := q.Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 {
			lim = min(n, 100)
		}
	}
	off := 0
	if v := q.Get("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			off = n
		}
	}
	status := textOrNull(q.Get("status"))
	if status.String == "pending" {
		status = pgtype.Text{}
	}
	ctx := r.Context()
	var items []map[string]any
	total := 0
	if q.Get("actionable_only") == "true" || q.Get("actionable_only") == "1" {
		rows, err := s.pool.Queries.ListActionableApprovalRequests(ctx, sqlcdb.ListActionableApprovalRequestsParams{
			IncludeAll: scope.includeAll, DomainIds: scope.domainIDs, Status: status,
			DomainSlug: textOrNull(q.Get("domain")), IsAdmin: isGlobalAdmin(user), ActorUser: pgUUID(user.ID),
			Lim: int32(lim), Off: int32(off),
		})
		if err != nil {
			s.logger.Error("approvals_list_failed", "error", err)
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to list approvals")
			return
		}
		items = make([]map[string]any, 0, len(rows))
		for _, row := range rows {
			total = int(row.Total)
			items = append(items, approvalListItem(row.ID, row.RequestType, row.TargetType, row.TargetID, row.DomainID, row.DomainSlug, row.DomainName, row.Status, row.BaseVersion, row.Payload, row.RequestedBy, row.RequestedByName, row.DecidedAt, row.CreatedAt, row.StepNo, row.RequiredRole, row.TargetName))
		}
	} else {
		params := sqlcdb.ListApprovalRequestsParams{
			IncludeAll: scope.includeAll, DomainIds: scope.domainIDs, Status: status,
			DomainSlug: textOrNull(q.Get("domain")), Lim: int32(lim), Off: int32(off),
		}
		if q.Get("mine") == "true" || q.Get("mine") == "1" {
			params.MineUser = pgUUID(user.ID)
		}
		if q.Get("status") == "pending" {
			params.PendingOnly = pgtype.Bool{Bool: true, Valid: true}
		}
		rows, err := s.pool.Queries.ListApprovalRequests(ctx, params)
		if err != nil {
			s.logger.Error("approvals_list_failed", "error", err)
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to list approvals")
			return
		}
		items = make([]map[string]any, 0, len(rows))
		for _, row := range rows {
			total = int(row.Total)
			items = append(items, approvalListItem(row.ID, row.RequestType, row.TargetType, row.TargetID, row.DomainID, row.DomainSlug, row.DomainName, row.Status, row.BaseVersion, row.Payload, row.RequestedBy, row.RequestedByName, row.DecidedAt, row.CreatedAt, row.StepNo, row.RequiredRole, row.TargetName))
		}
	}
	WriteJSON(w, http.StatusOK, map[string]any{"requests": items, "total": total, "limit": lim, "offset": off})
}

func approvalListItem(
	id pgtype.UUID, reqType, targetType string, targetID pgtype.UUID, domainID pgtype.UUID, domainSlug, domainName, status string,
	baseVersion pgtype.Int4, payload []byte, requestedBy pgtype.UUID, requestedByName string,
	decidedAt pgtype.Timestamptz, createdAt pgtype.Timestamptz, stepNo int32, requiredRole, targetName string,
) map[string]any {
	var bv any
	if baseVersion.Valid {
		bv = baseVersion.Int32
	}
	return map[string]any{
		"id":                uuid.UUID(id.Bytes).String(),
		"request_type":      reqType,
		"target_type":       targetType,
		"target_id":         uuidPtrFromPg(targetID),
		"domain_id":         uuid.UUID(domainID.Bytes).String(),
		"domain_slug":       domainSlug,
		"domain_name":       domainName,
		"status":            status,
		"base_version":      bv,
		"payload":           json.RawMessage(payload),
		"requested_by":      uuid.UUID(requestedBy.Bytes).String(),
		"requested_by_name": requestedByName,
		"decided_at":        nullableTime(decidedAt),
		"created_at":        createdAt.Time.UTC().Format(time.RFC3339),
		"current_step":      stepNo,
		"required_role":     requiredRole,
		"target_name":       targetName,
	}
}

func (s *Server) handleApprovalDetail(w http.ResponseWriter, r *http.Request) {
	_, scope, ok := s.requireDomainScope(w, r, "approvals:read", "metadata:read")
	if !ok {
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid request id")
		return
	}
	ctx := r.Context()
	req, err := s.pool.Queries.GetApprovalRequest(ctx, pgUUID(id))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Approval request not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load approval request")
		return
	}
	if !scope.allows(req.DomainID) {
		WriteError(w, r, http.StatusForbidden, "forbidden", "No metadata:read access to this request's domain")
		return
	}
	steps, _ := s.pool.Queries.ListApprovalSteps(ctx, pgUUID(id))
	stepsOut := make([]map[string]any, 0, len(steps))
	for _, st := range steps {
		stepsOut = append(stepsOut, map[string]any{
			"id":              uuid.UUID(st.ID.Bytes).String(),
			"step_order":      st.StepOrder,
			"required_role":   st.RequiredRole,
			"status":          st.Status,
			"decided_by":      uuidPtrFromPg(st.DecidedBy),
			"decided_by_name": nullableText(st.DecidedByName),
			"comment":         nullableText(st.Comment),
			"decided_at":      nullableTime(st.DecidedAt),
		})
	}
	current, proposed, diff := s.buildApprovalDiff(ctx, req)
	target := s.buildApprovalTarget(ctx, req)
	var baseVer any
	if req.BaseVersion.Valid {
		baseVer = req.BaseVersion.Int32
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"target": target,
		"request": map[string]any{
			"id":                 uuid.UUID(req.ID.Bytes).String(),
			"request_type":       req.RequestType,
			"target_type":        req.TargetType,
			"target_id":          uuidPtrFromPg(req.TargetID),
			"domain_id":          uuid.UUID(req.DomainID.Bytes).String(),
			"domain_slug":        req.DomainSlug,
			"domain_name":        req.DomainName,
			"status":             req.Status,
			"base_version":       baseVer,
			"payload":            json.RawMessage(req.Payload),
			"requested_by":       uuid.UUID(req.RequestedBy.Bytes).String(),
			"requested_by_name":  req.RequestedByName,
			"requested_by_email": req.RequestedByEmail,
			"decided_at":         nullableTime(req.DecidedAt),
			"created_at":         req.CreatedAt.Time.UTC().Format(time.RFC3339),
			"updated_at":         req.UpdatedAt.Time.UTC().Format(time.RFC3339),
		},
		"steps":    stepsOut,
		"current":  current,
		"proposed": proposed,
		"diff":     diff,
	})
}

// buildApprovalTarget resolves a human-readable summary of the approval target.
func (s *Server) buildApprovalTarget(ctx context.Context, req sqlcdb.GetApprovalRequestRow) map[string]any {
	out := map[string]any{
		"target_type": req.TargetType,
		"target_id":   uuidPtrFromPg(req.TargetID),
	}
	if !req.TargetID.Valid || req.TargetType != "catalog_asset" {
		if req.TargetType == "glossary_term" && req.TargetID.Valid {
			if term, err := s.pool.Queries.GetGlossaryTerm(ctx, req.TargetID); err == nil {
				out["target_name"] = term.Name
				out["slug"] = term.Slug
				out["domain_slug"] = term.DomainSlug
				out["status"] = term.Status
			}
		}
		return out
	}
	if asset, err := s.pool.Queries.GetCatalogAsset(ctx, req.TargetID); err == nil {
		out["target_name"] = asset.Name
		out["asset_key"] = asset.AssetKey
		out["asset_type"] = asset.AssetType
		out["domain_slug"] = nullableText(asset.DomainSlug)
		if gov, gerr := s.pool.Queries.GetAssetGovernance(ctx, req.TargetID); gerr == nil {
			out["certification_status"] = gov.CertificationStatus
			out["tier"] = nullableText(gov.Tier)
		}
	}
	return out
}

// buildApprovalDiff computes current state, proposed values and field-level diff.
func (s *Server) buildApprovalDiff(ctx context.Context, req sqlcdb.GetApprovalRequestRow) (current map[string]any, proposed map[string]any, diff []map[string]any) {
	current = map[string]any{}
	proposed = map[string]any{}
	diff = make([]map[string]any, 0)
	_ = json.Unmarshal(req.Payload, &proposed)

	addDiff := func(field string, from, to any) {
		if to == nil || to == from {
			return
		}
		if fs, ok := to.(string); ok && fs == "" {
			return
		}
		if str(from) == str(to) {
			return
		}
		diff = append(diff, map[string]any{"field": field, "from": from, "to": to})
	}

	switch req.RequestType {
	case "glossary_create":
		if req.TargetID.Valid {
			if term, err := s.pool.Queries.GetGlossaryTerm(ctx, req.TargetID); err == nil {
				current = map[string]any{
					"name": term.Name, "definition": term.Definition, "synonyms": term.Synonyms, "status": term.Status,
				}
			}
		}
	case "glossary_update":
		if req.TargetID.Valid {
			if term, err := s.pool.Queries.GetGlossaryTerm(ctx, req.TargetID); err == nil {
				current = map[string]any{
					"name": term.Name, "definition": term.Definition, "synonyms": term.Synonyms,
					"owner_user_id": uuidPtrFromPg(term.OwnerUserID), "steward_user_id": uuidPtrFromPg(term.StewardUserID),
					"version": term.Version,
				}
				for _, f := range []string{"name", "definition", "synonyms", "owner_user_id", "steward_user_id"} {
					addDiff(f, current[f], proposed[f])
				}
			}
		}
	case "glossary_deprecate":
		if req.TargetID.Valid {
			if term, err := s.pool.Queries.GetGlossaryTerm(ctx, req.TargetID); err == nil {
				current = map[string]any{"status": term.Status}
				proposed = map[string]any{"status": "deprecated"}
				addDiff("status", term.Status, "deprecated")
			}
		}
	case "asset_certification", "asset_ownership", "classification_change":
		if req.TargetType == "catalog_asset" && req.TargetID.Valid {
			if gov, err := s.pool.Queries.GetAssetGovernance(ctx, req.TargetID); err == nil {
				current = map[string]any{
					"certification_status": gov.CertificationStatus,
					"tier":                 nullableText(gov.Tier),
					"owner_user_id":        uuidPtrFromPg(gov.OwnerUserID),
					"steward_user_id":      uuidPtrFromPg(gov.StewardUserID),
				}
				if req.RequestType == "asset_certification" {
					addDiff("certification_status", gov.CertificationStatus, proposed["certification_status"])
					if _, ok := proposed["tier"]; ok {
						addDiff("tier", nullableText(gov.Tier), proposed["tier"])
					}
				} else if req.RequestType == "asset_ownership" {
					if _, ok := proposed["owner_user_id"]; ok {
						addDiff("owner_user_id", uuidPtrFromPg(gov.OwnerUserID), proposed["owner_user_id"])
					}
					if _, ok := proposed["steward_user_id"]; ok {
						addDiff("steward_user_id", uuidPtrFromPg(gov.StewardUserID), proposed["steward_user_id"])
					}
					if _, ok := proposed["tier"]; ok {
						addDiff("tier", nullableText(gov.Tier), proposed["tier"])
					}
				} else {
					cls, _ := s.pool.Queries.ListAssetClassifications(ctx, req.TargetID)
					curList := make([]string, 0, len(cls))
					for _, c := range cls {
						item := c.ClassificationCode
						if c.ColumnName.Valid && c.ColumnName.String != "" {
							item += ":" + c.ColumnName.String
						}
						curList = append(curList, item)
					}
					current["classifications"] = curList
					addDiff("classification", strings.Join(curList, ", "), derefAny(proposed["operation"])+" "+derefAny(proposed["classification_code"])+":"+derefAny(proposed["column_name"]))
				}
			}
		}
	case "asset_metadata_edit":
		if req.TargetType == "catalog_asset" && req.TargetID.Valid {
			if asset, err := s.pool.Queries.GetCatalogAsset(ctx, req.TargetID); err == nil {
				gov, _ := s.pool.Queries.GetAssetGovernance(ctx, req.TargetID)
				current = map[string]any{
					"description":          asset.Description,
					"tags":                 nonNilStrings(asset.Tags),
					"tier":                 nullableText(gov.Tier),
					"certification_status": gov.CertificationStatus,
					"owner_user_id":        uuidPtrFromPg(gov.OwnerUserID),
					"steward_user_id":      uuidPtrFromPg(gov.StewardUserID),
				}
				if v, ok := proposed["description"]; ok && v != nil {
					addDiff("description", asset.Description, v)
				}
				if v, ok := proposed["tags"]; ok && v != nil {
					addDiff("tags", strings.Join(nonNilStrings(asset.Tags), ", "), strings.Join(toStrSlice(v), ", "))
				}
				if v, ok := proposed["tier"]; ok && v != nil {
					addDiff("tier", nullableText(gov.Tier), v)
				}
				if v, ok := proposed["certification_status"]; ok && v != nil {
					addDiff("certification_status", gov.CertificationStatus, v)
				}
				if v, ok := proposed["owner_user_id"]; ok && v != nil {
					addDiff("owner_user_id", uuidPtrFromPg(gov.OwnerUserID), v)
				}
				if v, ok := proposed["steward_user_id"]; ok && v != nil {
					addDiff("steward_user_id", uuidPtrFromPg(gov.StewardUserID), v)
				}
				cls, _ := s.pool.Queries.ListAssetClassifications(ctx, req.TargetID)
				curList := make([]string, 0, len(cls))
				for _, c := range cls {
					item := c.ClassificationCode
					if c.ColumnName.Valid && c.ColumnName.String != "" {
						item += ":" + c.ColumnName.String
					}
					curList = append(curList, item)
				}
				current["classifications"] = curList
				for _, key := range []string{"classifications_add", "classifications_remove"} {
					if v, ok := proposed[key]; ok && v != nil {
						addDiff(key, strings.Join(curList, ", "), str(v))
					}
				}
				for _, key := range []string{"columns", "glossary_add", "glossary_remove"} {
					if v, ok := proposed[key]; ok && v != nil {
						addDiff(key, "", str(v))
					}
				}
			}
		}
	}
	return current, proposed, diff
}

func toStrSlice(v any) []string {
	out := []string{}
	if arr, ok := v.([]any); ok {
		for _, item := range arr {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

func str(v any) string {
	if v == nil {
		return ""
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func derefAny(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return str(v)
}

// --- Decision & cancel ---

type decisionReq struct {
	Decision string `json:"decision"`
	Comment  string `json:"comment"`
}

func (s *Server) handleApprovalDecision(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, "unauthenticated", "A valid session is required")
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid request id")
		return
	}
	var req decisionReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid JSON body")
		return
	}
	req.Decision = strings.ToLower(strings.TrimSpace(req.Decision))
	req.Comment = strings.TrimSpace(req.Comment)
	switch req.Decision {
	case "approve":
	case "reject":
		if req.Comment == "" {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "comment is required when rejecting", ErrorDetail{Path: "/comment", Message: "reason required"})
			return
		}
	default:
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "decision must be approve|reject")
		return
	}

	ctx := r.Context()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to start transaction")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := sqlcdb.New(tx)

	areq, err := q.GetApprovalRequestForUpdate(ctx, pgUUID(id))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Approval request not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load approval request")
		return
	}
	if areq.Status != "pending_steward" && areq.Status != "pending_owner" {
		WriteError(w, r, http.StatusConflict, "conflict", "Approval request is no longer pending")
		return
	}
	domID := uuid.UUID(areq.DomainID.Bytes)
	stepOrder := 1
	requiredRole := "data_steward"
	if areq.Status == "pending_owner" {
		stepOrder = 2
		requiredRole = "data_owner"
	}
	allowed := isGlobalAdmin(user) || hasRoleInDomain(user, requiredRole, domID)
	if !allowed {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Your role cannot decide this approval step")
		return
	}

	stepStatus := "approved"
	if req.Decision == "reject" {
		stepStatus = "rejected"
	}
	if _, err := q.DecideApprovalStep(ctx, sqlcdb.DecideApprovalStepParams{
		Status:    stepStatus,
		DecidedBy: pgUUID(user.ID),
		Comment:   pgtype.Text{String: req.Comment, Valid: req.Comment != ""},
		RequestID: areq.ID,
		StepOrder: int32(stepOrder),
	}); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to record decision")
		return
	}

	if req.Decision == "reject" {
		if _, err := q.UpdateApprovalRequestStatus(ctx, sqlcdb.UpdateApprovalRequestStatusParams{
			Status: "rejected", DecidedAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true}, ID: areq.ID,
		}); err != nil {
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to update request")
			return
		}
		_, _ = q.SkipPendingApprovalSteps(ctx, areq.ID)
		if areq.RequestType == "glossary_create" && areq.TargetID.Valid {
			_, _ = q.SetGlossaryTermStatus(ctx, sqlcdb.SetGlossaryTermStatusParams{Status: "draft", ID: areq.TargetID})
		}
		_ = recordAuditQ(ctx, q, AuditEntry{
			Actor:        user,
			Action:       "approval.rejected",
			ResourceType: "approval_request",
			ResourceID:   id.String(),
			Before:       map[string]any{"status": areq.Status},
			After:        map[string]any{"status": "rejected"},
			Metadata: map[string]any{
				"step":         stepOrder,
				"comment":      req.Comment,
				"request_type": areq.RequestType,
				"target_type":  areq.TargetType,
				"target_id":    uuidString(areq.TargetID),
			},
		})
		if err := tx.Commit(ctx); err != nil {
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit")
			return
		}
		WriteJSON(w, http.StatusOK, map[string]any{"request_id": id.String(), "status": "rejected"})
		return
	}

	// approve
	if stepOrder == 1 {
		if _, err := q.UpdateApprovalRequestStatus(ctx, sqlcdb.UpdateApprovalRequestStatusParams{
			Status: "pending_owner", ID: areq.ID,
		}); err != nil {
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to update request")
			return
		}
		_ = recordAuditQ(ctx, q, AuditEntry{
			Actor:        user,
			Action:       "approval.step1.approved",
			ResourceType: "approval_request",
			ResourceID:   id.String(),
			Before:       map[string]any{"status": areq.Status},
			After:        map[string]any{"status": "pending_owner"},
			Metadata: map[string]any{
				"step":         1,
				"request_type": areq.RequestType,
				"target_type":  areq.TargetType,
				"target_id":    uuidString(areq.TargetID),
			},
		})
		if err := tx.Commit(ctx); err != nil {
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit")
			return
		}
		WriteJSON(w, http.StatusOK, map[string]any{"request_id": id.String(), "status": "pending_owner"})
		return
	}

	// Step 2 approved: apply the change, bump version, mark approved.
	if err := s.applyApprovedRequest(ctx, tx, q, areq, user.ID); err != nil {
		if errors.Is(err, errConflict) {
			WriteError(w, r, http.StatusConflict, "conflict", "The target record changed since the request was created (version conflict)")
			return
		}
		s.logger.Error("approval_apply_failed", "request_id", RequestIDFromContext(ctx), "error", err)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to apply approved change")
		return
	}
	if _, err := q.UpdateApprovalRequestStatus(ctx, sqlcdb.UpdateApprovalRequestStatusParams{
		Status: "approved", DecidedAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true}, ID: areq.ID,
	}); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to update request")
		return
	}
	_ = recordAuditQ(ctx, q, AuditEntry{
		Actor:        user,
		Action:       "approval.approved",
		ResourceType: "approval_request",
		ResourceID:   id.String(),
		Before:       map[string]any{"status": areq.Status},
		After:        map[string]any{"status": "approved"},
		Metadata: map[string]any{
			"step":         2,
			"request_type": areq.RequestType,
			"target_type":  areq.TargetType,
			"target_id":    uuidString(areq.TargetID),
		},
	})
	if err := tx.Commit(ctx); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit")
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"request_id": id.String(), "status": "approved"})
}

func (s *Server) applyApprovedRequest(ctx context.Context, tx pgx.Tx, q *sqlcdb.Queries, areq sqlcdb.ApprovalRequest, actor uuid.UUID) error {
	switch areq.RequestType {
	case "glossary_create":
		if !areq.TargetID.Valid {
			return errors.New("missing target")
		}
		_, err := q.SetGlossaryTermStatus(ctx, sqlcdb.SetGlossaryTermStatusParams{Status: "approved", ID: areq.TargetID})
		return err
	case "glossary_update":
		if !areq.TargetID.Valid {
			return errors.New("missing target")
		}
		term, err := q.GetGlossaryTermForUpdate(ctx, areq.TargetID)
		if err != nil {
			return err
		}
		if isAdminBaseMismatch(areq, term.Version) {
			return errConflict
		}
		var p struct {
			Name          string   `json:"name"`
			Definition    string   `json:"definition"`
			Synonyms      []string `json:"synonyms"`
			OwnerUserID   *string  `json:"owner_user_id"`
			StewardUserID *string  `json:"steward_user_id"`
		}
		if err := json.Unmarshal(areq.Payload, &p); err != nil {
			return err
		}
		ownerPg, err := pgFromUUIDPtr(p.OwnerUserID)
		if err != nil {
			return err
		}
		stewardPg, err := pgFromUUIDPtr(p.StewardUserID)
		if err != nil {
			return err
		}
		_, err = q.ApplyGlossaryUpdate(ctx, sqlcdb.ApplyGlossaryUpdateParams{
			Name: p.Name, Definition: p.Definition, Synonyms: nonNilStrings(p.Synonyms),
			OwnerUserID: ownerPg, StewardUserID: stewardPg, ID: areq.TargetID,
		})
		return err
	case "glossary_deprecate":
		if !areq.TargetID.Valid {
			return errors.New("missing target")
		}
		term, err := q.GetGlossaryTermForUpdate(ctx, areq.TargetID)
		if err != nil {
			return err
		}
		if areq.BaseVersion.Valid && areq.BaseVersion.Int32 != term.Version {
			return errConflict
		}
		_, err = q.SetGlossaryTermStatus(ctx, sqlcdb.SetGlossaryTermStatusParams{Status: "deprecated", ID: areq.TargetID})
		return err
	case "asset_certification", "asset_ownership":
		if !areq.TargetID.Valid {
			return errors.New("missing target")
		}
		gov, err := q.GetAssetGovernance(ctx, areq.TargetID)
		if err != nil {
			return err
		}
		var p struct {
			CertificationStatus string  `json:"certification_status"`
			Tier                *string `json:"tier"`
			OwnerUserID         *string `json:"owner_user_id"`
			StewardUserID       *string `json:"steward_user_id"`
		}
		if err := json.Unmarshal(areq.Payload, &p); err != nil {
			return err
		}
		cert := gov.CertificationStatus
		if p.CertificationStatus != "" {
			cert = p.CertificationStatus
		}
		tier := gov.Tier
		if p.Tier != nil {
			tier = textOrNull(*p.Tier)
		}
		owner := gov.OwnerUserID
		if p.OwnerUserID != nil {
			if owner, err = pgFromUUIDPtr(p.OwnerUserID); err != nil {
				return err
			}
			if owner.Valid {
				if _, merr := q.MarkOwnerManual(ctx, areq.TargetID); merr != nil {
					return merr
				}
			}
		}
		steward := gov.StewardUserID
		if p.StewardUserID != nil {
			if steward, err = pgFromUUIDPtr(p.StewardUserID); err != nil {
				return err
			}
		}
		if _, err = q.UpdateAssetGovernance(ctx, sqlcdb.UpdateAssetGovernanceParams{
			CertificationStatus: cert, Tier: tier, OwnerUserID: owner, StewardUserID: steward, ID: areq.TargetID,
		}); err != nil {
			return err
		}
		setLock := func(key string, locked bool) error {
			if locked {
				_, lerr := q.AddManualOverride(ctx, sqlcdb.AddManualOverrideParams{ID: areq.TargetID, Keys: []string{key}})
				return lerr
			}
			_, lerr := q.RemoveManualOverride(ctx, sqlcdb.RemoveManualOverrideParams{ID: areq.TargetID, Key: key})
			return lerr
		}
		if err := setLock("owner_user_id", owner.Valid); err != nil {
			return err
		}
		if err := setLock("steward_user_id", steward.Valid); err != nil {
			return err
		}
		if p.Tier != nil {
			if err := setLock("tier", tier.Valid && strings.TrimSpace(tier.String) != ""); err != nil {
				return err
			}
		}
		if p.CertificationStatus != "" {
			if err := setLock("certification_status", cert != "" && cert != "none"); err != nil {
				return err
			}
		}
		return nil
	case "classification_change":
		if !areq.TargetID.Valid {
			return errors.New("missing target")
		}
		var p struct {
			Operation          string `json:"operation"`
			ClassificationCode string `json:"classification_code"`
			ColumnName         string `json:"column_name"`
		}
		if err := json.Unmarshal(areq.Payload, &p); err != nil {
			return err
		}
		cls, err := q.GetClassificationByCode(ctx, p.ClassificationCode)
		if err != nil {
			return err
		}
		col := strings.TrimSpace(p.ColumnName)
		if p.Operation == "add" {
			return s.applyClassificationAdd(ctx, tx, q, areq.TargetID, col, cls, actor)
		}
		if p.Operation == "remove" {
			return s.applyClassificationRemove(ctx, tx, q, areq.TargetID, col, cls)
		}
		return errors.New("unknown operation")
	case "asset_metadata_edit":
		if !areq.TargetID.Valid {
			return errors.New("missing target")
		}
		var req assetEditReq
		if err := json.Unmarshal(areq.Payload, &req); err != nil {
			return err
		}
		cur, err := q.GetCatalogAssetEditVersion(ctx, areq.TargetID)
		if err != nil {
			return err
		}
		if areq.BaseVersion.Valid && int(cur.EditVersion) != int(areq.BaseVersion.Int32) {
			return errConflict
		}
		if req.BaseEditVersion == nil {
			v := int(cur.EditVersion)
			req.BaseEditVersion = &v
		}
		return s.applyAssetEditBatch(ctx, tx, q, cur, req, actor)
	}
	return errors.New("unsupported request type")
}

func isAdminBaseMismatch(areq sqlcdb.ApprovalRequest, currentVersion int32) bool {
	return areq.BaseVersion.Valid && areq.BaseVersion.Int32 != currentVersion
}

func (s *Server) handleApprovalCancel(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, "unauthenticated", "A valid session is required")
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid request id")
		return
	}
	ctx := r.Context()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to start transaction")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := sqlcdb.New(tx)
	areq, err := q.GetApprovalRequestForUpdate(ctx, pgUUID(id))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Approval request not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load approval request")
		return
	}
	if areq.Status != "pending_steward" && areq.Status != "pending_owner" {
		WriteError(w, r, http.StatusConflict, "conflict", "Only pending requests can be cancelled")
		return
	}
	isRequester := uuid.UUID(areq.RequestedBy.Bytes) == user.ID
	if !isRequester && !isGlobalAdmin(user) {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Only the requester or an admin can cancel")
		return
	}
	if _, err := q.UpdateApprovalRequestStatus(ctx, sqlcdb.UpdateApprovalRequestStatusParams{
		Status: "cancelled", DecidedAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true}, ID: areq.ID,
	}); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to cancel request")
		return
	}
	_, _ = q.SkipPendingApprovalSteps(ctx, areq.ID)
	if areq.RequestType == "glossary_create" && areq.TargetID.Valid {
		_, _ = q.SetGlossaryTermStatus(ctx, sqlcdb.SetGlossaryTermStatusParams{Status: "draft", ID: areq.TargetID})
	}
	_ = recordAuditQ(ctx, q, AuditEntry{
		Actor:        user,
		Action:       "approval.cancelled",
		ResourceType: "approval_request",
		ResourceID:   id.String(),
		Before:       map[string]any{"status": areq.Status},
		After:        map[string]any{"status": "cancelled"},
		Metadata: map[string]any{
			"request_type": areq.RequestType,
			"target_type":  areq.TargetType,
			"target_id":    uuidString(areq.TargetID),
		},
	})
	if err := tx.Commit(ctx); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit")
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"request_id": id.String(), "status": "cancelled"})
}
