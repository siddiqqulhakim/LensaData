package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"lensadata/backend/internal/auth"
	"lensadata/backend/internal/authz"
	sqlcdb "lensadata/backend/internal/db"
)

func (s *Server) handleGovernanceUsers(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, "unauthenticated", "A valid session is required")
		return
	}
	if !authz.Can(user.Subject, "metadata:write", nil) && !authz.Can(user.Subject, "glossary:approve", nil) &&
		len(s.readableDomains(user)) == 0 && !authz.Can(user.Subject, "metadata:read", nil) {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Missing metadata:write or glossary:approve")
		return
	}
	rows, err := s.pool.Queries.ListGovernanceUsers(r.Context())
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to list users")
		return
	}
	out := make([]map[string]any, 0, len(rows))
	for _, u := range rows {
		out = append(out, map[string]any{
			"id": uuid.UUID(u.ID.Bytes).String(), "email": u.Email, "display_name": u.DisplayName, "is_active": u.IsActive,
		})
	}
	WriteJSON(w, http.StatusOK, map[string]any{"users": out})
}

type assetGovernanceReq struct {
	Action              string  `json:"action"` // certification | ownership | classification
	CertificationStatus *string `json:"certification_status"`
	Tier                *string `json:"tier"`
	OwnerUserID         *string `json:"owner_user_id"`
	StewardUserID       *string `json:"steward_user_id"`
	Operation           *string `json:"operation"` // add | remove
	ColumnName          *string `json:"column_name"`
	ClassificationCode  *string `json:"classification_code"`
}

func (s *Server) handleAssetGovernanceRequest(w http.ResponseWriter, r *http.Request) {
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
	var req assetGovernanceReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid JSON body")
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
	if !asset.DomainID.Valid {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Asset has no domain")
		return
	}
	domID := uuid.UUID(asset.DomainID.Bytes)
	if !s.canInDomain(user, "metadata:write", domID) {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Missing metadata:write in asset domain")
		return
	}
	var reqType string
	var payload map[string]any
	switch req.Action {
	case "certification":
		st := strings.ToLower(strings.TrimSpace(derefStr(req.CertificationStatus)))
		if st != "verified" && st != "deprecated" && st != "none" {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "certification_status must be verified|deprecated|none")
			return
		}
		reqType = "asset_certification"
		payload = map[string]any{"certification_status": st}
		if req.Tier != nil {
			if err := validateTier(*req.Tier); err != nil {
				WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", err.Error())
				return
			}
			payload["tier"] = *req.Tier
		}
	case "ownership":
		if req.OwnerUserID == nil && req.StewardUserID == nil && req.Tier == nil {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "owner_user_id, steward_user_id or tier required")
			return
		}
		reqType = "asset_ownership"
		payload = map[string]any{}
		if req.OwnerUserID != nil {
			payload["owner_user_id"] = req.OwnerUserID
		}
		if req.StewardUserID != nil {
			payload["steward_user_id"] = req.StewardUserID
		}
		if req.Tier != nil {
			if err := validateTier(*req.Tier); err != nil {
				WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", err.Error())
				return
			}
			payload["tier"] = *req.Tier
		}
	case "classification":
		op := strings.ToLower(strings.TrimSpace(derefStr(req.Operation)))
		if op != "add" && op != "remove" {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "operation must be add|remove")
			return
		}
		code := strings.ToLower(strings.TrimSpace(derefStr(req.ClassificationCode)))
		if code == "" {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "classification_code is required")
			return
		}
		if _, cerr := s.pool.Queries.GetClassificationByCode(ctx, code); cerr != nil {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Unknown classification_code")
			return
		}
		col := strings.TrimSpace(derefStr(req.ColumnName))
		if col != "" {
			exists, cerr := s.pool.Queries.ColumnExists(ctx, sqlcdb.ColumnExistsParams{AssetID: pgUUID(assetID), ColumnName: col})
			if cerr != nil || !exists {
				WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Column does not exist on asset")
				return
			}
		}
		reqType = "classification_change"
		payload = map[string]any{
			"operation": op, "classification_code": code, "column_name": col,
		}
	default:
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "action must be certification|ownership|classification")
		return
	}

	payloadJSON, _ := json.Marshal(payload)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to start transaction")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := sqlcdb.New(tx)
	reqRow, err := createApprovalWithSteps(ctx, q, createApprovalInput{
		RequestType: reqType, TargetType: "catalog_asset", TargetID: pgUUID(assetID),
		DomainID: asset.DomainID, Payload: payloadJSON, RequestedBy: user.ID,
	})
	if errors.Is(err, errConflict) {
		WriteError(w, r, http.StatusConflict, "conflict", "An active approval request already exists for this asset and type")
		return
	}
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to create approval request")
		return
	}
	_ = recordAuditQ(ctx, q, AuditEntry{
		Actor:        user,
		Action:       "governance." + reqType + ".requested",
		ResourceType: "catalog_asset",
		ResourceID:   assetID.String(),
		Metadata:     map[string]any{"asset_id": assetID.String(), "request_id": uuid.UUID(reqRow.ID.Bytes).String()},
	})
	if err := tx.Commit(ctx); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit")
		return
	}
	WriteJSON(w, http.StatusCreated, map[string]any{"request_id": uuid.UUID(reqRow.ID.Bytes).String(), "status": "pending_steward"})
}

func (s *Server) handleGovernanceScorecard(w http.ResponseWriter, r *http.Request) {
	_, scope, ok := s.requireDomainScope(w, r, "scorecard:read", "metadata:read")
	if !ok {
		return
	}
	ctx := r.Context()
	var domainID pgtype.UUID
	if slug := strings.TrimSpace(r.URL.Query().Get("domain")); slug != "" {
		dom, err := s.domainBySlug(ctx, slug)
		if err != nil {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Unknown domain")
			return
		}
		if !scope.includeAll && !scope.allows(dom) {
			WriteError(w, r, http.StatusForbidden, "forbidden", "No access to this domain")
			return
		}
		domainID = dom
	}
	sc, err := s.pool.Queries.GovernanceScorecard(ctx, sqlcdb.GovernanceScorecardParams{
		IncludeAll: scope.includeAll, DomainIds: scope.domainIDs, DomainID: domainID,
	})
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to compute scorecard")
		return
	}
	ex, err := s.pool.Queries.ScorecardExtras(ctx, sqlcdb.ScorecardExtrasParams{
		IncludeAll: scope.includeAll, DomainIds: scope.domainIDs, DomainID: domainID,
	})
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to compute scorecard")
		return
	}
	openPiiGaps, _ := s.pool.Queries.CountOpenPiiGapsInScope(ctx, sqlcdb.CountOpenPiiGapsInScopeParams{
		IncludeAll: scope.includeAll, DomainIds: scope.domainIDs, DomainID: domainID,
	})
	WriteJSON(w, http.StatusOK, map[string]any{
		"assets_total":            sc.AssetsTotal,
		"with_description_pct":    sc.WithDescriptionPct,
		"with_owner_pct":          sc.WithOwnerPct,
		"with_steward_pct":        sc.WithStewardPct,
		"verified_pct":            sc.VerifiedPct,
		"pii_assets_count":        ex.PiiAssetsCount,
		"approved_terms_count":    ex.ApprovedTermsCount,
		"pending_approvals_count": ex.PendingApprovalsCount,
		"open_pii_gaps_count":     openPiiGaps,
	})
}

func intPtr(v int) *int { return &v }

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func validateTier(t string) error {
	switch t {
	case "", "tier_1", "tier_2", "tier_3":
		return nil
	}
	return errors.New("tier must be tier_1|tier_2|tier_3")
}
