package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"lensadata/backend/internal/auth"
	"lensadata/backend/internal/catalog"
	sqlcdb "lensadata/backend/internal/db"
	"lensadata/backend/internal/jobs"
)

type columnPatch struct {
	Name        string   `json:"name"`
	Description *string  `json:"description"`
	Tags        []string `json:"tags"`
}

type assetEditReq struct {
	BaseEditVersion       *int                `json:"base_edit_version"`
	BaseUpdatedAt         *string             `json:"base_updated_at"`
	Description           *string             `json:"description"`
	Tags                  []string            `json:"tags"`
	Tier                  *string             `json:"tier"`
	CertificationStatus   *string             `json:"certification_status"`
	OwnerUserID           *string             `json:"owner_user_id"`
	StewardUserID         *string             `json:"steward_user_id"`
	ClassificationsAdd    []classChange       `json:"classifications_add"`
	ClassificationsRemove []classChange       `json:"classifications_remove"`
	Columns               []columnPatch       `json:"columns"`
	GlossaryAdd           []glossaryLinkPatch `json:"glossary_add"`
	GlossaryRemove        []string            `json:"glossary_remove"`
	Reason                string              `json:"reason"`
}

type classChange struct {
	Code       string `json:"code"`
	ColumnName string `json:"column_name"`
}

type glossaryLinkPatch struct {
	TermID     string `json:"term_id"`
	ColumnName string `json:"column_name"`
}

func (s *Server) handleAssetEdits(w http.ResponseWriter, r *http.Request) {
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
	var req assetEditReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid JSON body")
		return
	}
	if req.BaseEditVersion == nil {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "base_edit_version is required", ErrorDetail{Path: "/base_edit_version", Message: "required"})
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

	asset, err := q.GetCatalogAssetEditVersion(ctx, pgUUID(assetID))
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
	if !s.canInDomain(user, "metadata:write", uuid.UUID(asset.DomainID.Bytes)) {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Missing metadata:write in asset domain")
		return
	}
	if int(asset.EditVersion) != *req.BaseEditVersion {
		WriteError(w, r, http.StatusConflict, "conflict", "Asset was modified by another user; reload and retry")
		return
	}

	// Validate referenced users/classifications/columns/glossary terms.
	if req.OwnerUserID != nil && strings.TrimSpace(*req.OwnerUserID) != "" {
		if _, err := uuid.Parse(*req.OwnerUserID); err != nil {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Invalid owner_user_id")
			return
		}
	}
	if req.StewardUserID != nil && strings.TrimSpace(*req.StewardUserID) != "" {
		if _, err := uuid.Parse(*req.StewardUserID); err != nil {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Invalid steward_user_id")
			return
		}
	}
	if req.Tier != nil {
		if err := validateTier(*req.Tier); err != nil {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", err.Error())
			return
		}
	}
	if req.CertificationStatus != nil {
		st := strings.ToLower(strings.TrimSpace(*req.CertificationStatus))
		if st != "none" && st != "verified" && st != "deprecated" {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "certification_status must be none|verified|deprecated")
			return
		}
	}
	for _, c := range req.Columns {
		if strings.TrimSpace(c.Name) == "" {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "column name is required")
			return
		}
		exists, cerr := q.ColumnExists(ctx, sqlcdb.ColumnExistsParams{AssetID: pgUUID(assetID), ColumnName: c.Name})
		if cerr != nil || !exists {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Column does not exist on asset: "+c.Name)
			return
		}
	}
	for _, cc := range append(append([]classChange{}, req.ClassificationsAdd...), req.ClassificationsRemove...) {
		code := strings.ToLower(strings.TrimSpace(cc.Code))
		if code == "" {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "classification code is required")
			return
		}
		if _, cerr := q.GetClassificationByCode(ctx, code); cerr != nil {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Unknown classification code: "+code)
			return
		}
		if strings.TrimSpace(cc.ColumnName) != "" {
			exists, cerr := q.ColumnExists(ctx, sqlcdb.ColumnExistsParams{AssetID: pgUUID(assetID), ColumnName: cc.ColumnName})
			if cerr != nil || !exists {
				WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Column does not exist: "+cc.ColumnName)
				return
			}
		}
	}
	for _, gl := range req.GlossaryAdd {
		if _, err := uuid.Parse(gl.TermID); err != nil {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Invalid glossary term_id")
			return
		}
		if strings.TrimSpace(gl.ColumnName) != "" {
			exists, cerr := q.ColumnExists(ctx, sqlcdb.ColumnExistsParams{AssetID: pgUUID(assetID), ColumnName: gl.ColumnName})
			if cerr != nil || !exists {
				WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Column does not exist: "+gl.ColumnName)
				return
			}
		}
	}

	domUUID := uuid.UUID(asset.DomainID.Bytes)
	if !canEditAssetRole(user, domUUID) {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Your role cannot edit assets (allowed: admin, data_owner, data_steward, data_engineer, custodian)")
		return
	}
	direct := isGlobalAdmin(user) || hasRoleInDomain(user, "data_owner", domUUID)
	if direct {
		beforeSnap := map[string]any{
			"description":          asset.Description,
			"owner_user_id":        uuidPtrFromPg(asset.OwnerUserID),
			"steward_user_id":      uuidPtrFromPg(asset.StewardUserID),
			"tier":                 nullableText(asset.Tier),
			"certification_status": asset.CertificationStatus,
			"edit_version":         int(asset.EditVersion),
		}
		if err := s.applyAssetEditBatch(ctx, tx, q, asset, req, user.ID); err != nil {
			if errors.Is(err, errConflict) {
				WriteError(w, r, http.StatusConflict, "conflict", "Asset was modified concurrently")
				return
			}
			s.logger.Error("asset_direct_edit_failed", "request_id", RequestIDFromContext(ctx), "error", err)
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to apply edit")
			return
		}
		afterSnap := map[string]any{
			"description":          asset.Description,
			"owner_user_id":        uuidPtrFromPg(asset.OwnerUserID),
			"steward_user_id":      uuidPtrFromPg(asset.StewardUserID),
			"tier":                 nullableText(asset.Tier),
			"certification_status": asset.CertificationStatus,
			"edit_version":         int(asset.EditVersion) + 1,
		}
		if updatedAsset, uerr := q.GetCatalogAssetEditVersion(ctx, pgUUID(assetID)); uerr == nil {
			afterSnap["description"] = updatedAsset.Description
			afterSnap["owner_user_id"] = uuidPtrFromPg(updatedAsset.OwnerUserID)
			afterSnap["steward_user_id"] = uuidPtrFromPg(updatedAsset.StewardUserID)
			afterSnap["tier"] = nullableText(updatedAsset.Tier)
			afterSnap["certification_status"] = updatedAsset.CertificationStatus
			afterSnap["edit_version"] = int(updatedAsset.EditVersion)
		}
		_ = RecordAudit(ctx, tx, AuditEntry{
			Actor:        user,
			Action:       "asset.direct_edit",
			ResourceType: "catalog_asset",
			ResourceID:   assetID.String(),
			Before:       beforeSnap,
			After:        afterSnap,
			Metadata: map[string]any{
				"asset_id":     assetID.String(),
				"reason":       req.Reason,
				"edit_version": int(asset.EditVersion) + 1,
			},
		})
		if err := tx.Commit(ctx); err != nil {
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit")
			return
		}
		s.enqueueEmbedAsync(ctx, jobs.EmbedEntityAssets, []string{assetID.String()}, false)
		if len(req.Columns) > 0 {
			s.enqueueEmbedAsync(ctx, jobs.EmbedEntityColumns, []string{assetID.String()}, false)
		}
		WriteJSON(w, http.StatusOK, map[string]any{"mode": "applied", "edit_version": int(asset.EditVersion) + 1})
		return
	}

	// Non-admin with metadata:write -> approval_requests (asset_metadata_edit).
	payload, _ := json.Marshal(req)
	areq, err := createApprovalWithSteps(ctx, q, createApprovalInput{
		RequestType: "asset_metadata_edit", TargetType: "catalog_asset", TargetID: pgUUID(assetID),
		DomainID: asset.DomainID, BaseVersion: req.BaseEditVersion, Payload: payload, RequestedBy: user.ID,
		SkipSteward: true,
	})
	if errors.Is(err, errConflict) {
		WriteError(w, r, http.StatusConflict, "conflict", "An active approval request already exists for this asset and type")
		return
	}
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to create approval request")
		return
	}
	_ = RecordAudit(ctx, tx, AuditEntry{
		Actor:        user,
		Action:       "asset.metadata_edit.requested",
		ResourceType: "catalog_asset",
		ResourceID:   assetID.String(),
		After:        req,
		Metadata: map[string]any{
			"asset_id":            assetID.String(),
			"approval_request_id": uuidString(areq.ID),
			"reason":              req.Reason,
		},
	})
	if err := tx.Commit(ctx); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit")
		return
	}
	WriteJSON(w, http.StatusCreated, map[string]any{
		"mode": "pending_approval", "approval_request_id": uuidString(areq.ID), "status": "pending_owner",
	})
}

// applyAssetEditBatch applies all inline edits atomically in one transaction.
// Callers must pass the row already locked via GetCatalogAssetEditVersion (FOR UPDATE).
func (s *Server) applyAssetEditBatch(ctx context.Context, tx pgx.Tx, q *sqlcdb.Queries, cur sqlcdb.GetCatalogAssetEditVersionRow, req assetEditReq, actor uuid.UUID) error {
	if req.BaseEditVersion != nil && int(cur.EditVersion) != *req.BaseEditVersion {
		return errConflict
	}
	var err error
	desc := cur.Description
	if req.Description != nil {
		desc = strings.TrimSpace(*req.Description)
	}
	tags := cur.Tags
	if req.Tags != nil {
		tags = req.Tags
	}
	tier := cur.Tier
	if req.Tier != nil {
		tier = textOrNull(*req.Tier)
	}
	cert := cur.CertificationStatus
	if req.CertificationStatus != nil {
		cert = strings.ToLower(strings.TrimSpace(*req.CertificationStatus))
	}
	owner := cur.OwnerUserID
	if req.OwnerUserID != nil {
		owner, err = pgFromUUIDPtr(req.OwnerUserID)
		if err != nil {
			return err
		}
		// Manual override: protects the owner from being overwritten by dbt re-ingest.
		if owner.Valid {
			if _, merr := q.MarkOwnerManual(ctx, cur.ID); merr != nil {
				return merr
			}
		} else {
			if _, merr := q.ClearOwnerManual(ctx, cur.ID); merr != nil {
				return merr
			}
		}
	}
	steward := cur.StewardUserID
	if req.StewardUserID != nil {
		steward, err = pgFromUUIDPtr(req.StewardUserID)
		if err != nil {
			return err
		}
	}
	if _, err := q.ApplyAssetMetadataEdit(ctx, sqlcdb.ApplyAssetMetadataEditParams{
		Description: desc, Tags: nonNilStrings(tags), Tier: tier, CertificationStatus: cert,
		OwnerUserID: owner, StewardUserID: steward, ID: cur.ID,
	}); err != nil {
		return err
	}
	// Maintain explicit manual override locks: non-empty manual values lock the field
	// against ingestion overwrite; clearing the value releases the lock again.
	updateLock := func(key string, locked bool) error {
		if locked {
			_, lerr := q.AddManualOverride(ctx, sqlcdb.AddManualOverrideParams{ID: cur.ID, Keys: []string{key}})
			return lerr
		}
		_, lerr := q.RemoveManualOverride(ctx, sqlcdb.RemoveManualOverrideParams{ID: cur.ID, Key: key})
		return lerr
	}
	if req.Description != nil {
		if err := updateLock("description", strings.TrimSpace(desc) != ""); err != nil {
			return err
		}
	}
	if req.Tier != nil {
		if err := updateLock("tier", tier.Valid && strings.TrimSpace(tier.String) != ""); err != nil {
			return err
		}
	}
	if req.CertificationStatus != nil {
		if err := updateLock("certification_status", cert != "" && cert != "none"); err != nil {
			return err
		}
	}
	if req.OwnerUserID != nil {
		if err := updateLock("owner_user_id", owner.Valid); err != nil {
			return err
		}
	}
	if req.StewardUserID != nil {
		if err := updateLock("steward_user_id", steward.Valid); err != nil {
			return err
		}
	}
	if req.Tags != nil {
		if terr := catalog.SyncGeneralTags(ctx, q, cur.ID, "", req.Tags, "manual"); terr != nil {
			return terr
		}
	}
	for _, c := range req.Columns {
		cdesc := ""
		if c.Description != nil {
			cdesc = strings.TrimSpace(*c.Description)
		}
		if _, cerr := q.UpdateColumnDescriptionTags(ctx, sqlcdb.UpdateColumnDescriptionTagsParams{
			Description: cdesc, Tags: c.Tags, AssetID: cur.ID, Name: c.Name,
		}); cerr != nil {
			return cerr
		}
		if c.Description != nil {
			lockKey := "column_description:" + strings.ToLower(strings.TrimSpace(c.Name))
			if strings.TrimSpace(cdesc) != "" {
				if _, lerr := q.AddManualOverride(ctx, sqlcdb.AddManualOverrideParams{ID: cur.ID, Keys: []string{lockKey}}); lerr != nil {
					return lerr
				}
			} else {
				if _, lerr := q.RemoveManualOverride(ctx, sqlcdb.RemoveManualOverrideParams{ID: cur.ID, Key: lockKey}); lerr != nil {
					return lerr
				}
			}
		}
		if c.Tags != nil {
			if terr := catalog.SyncGeneralTags(ctx, q, cur.ID, c.Name, c.Tags, "manual"); terr != nil {
				return terr
			}
		}
	}
	// Classifications add/remove
	for _, cc := range req.ClassificationsAdd {
		cls, cerr := q.GetClassificationByCode(ctx, strings.ToLower(strings.TrimSpace(cc.Code)))
		if cerr != nil {
			return cerr
		}
		col := strings.TrimSpace(cc.ColumnName)
		if cerr := s.applyClassificationAdd(ctx, tx, q, cur.ID, col, cls, actor); cerr != nil {
			return cerr
		}
	}
	for _, cc := range req.ClassificationsRemove {
		cls, cerr := q.GetClassificationByCode(ctx, strings.ToLower(strings.TrimSpace(cc.Code)))
		if cerr != nil {
			return cerr
		}
		col := strings.TrimSpace(cc.ColumnName)
		if cerr := s.applyClassificationRemove(ctx, tx, q, cur.ID, col, cls); cerr != nil {
			return cerr
		}
	}
	// Glossary links add/remove
	for _, gl := range req.GlossaryAdd {
		tid, _ := uuid.Parse(gl.TermID)
		col := strings.TrimSpace(gl.ColumnName)
		if _, cerr := q.InsertAssetGlossaryLink(ctx, sqlcdb.InsertAssetGlossaryLinkParams{
			TermID: pgUUID(tid), AssetID: cur.ID, ColumnName: pgtype.Text{String: col, Valid: col != ""}, CreatedBy: pgUUID(actor),
		}); cerr != nil && !errors.Is(cerr, pgx.ErrNoRows) {
			return cerr
		}
	}
	for _, linkIDStr := range req.GlossaryRemove {
		lid, perr := uuid.Parse(linkIDStr)
		if perr != nil {
			continue
		}
		link, gerr := q.GetAssetGlossaryLink(ctx, pgUUID(lid))
		if gerr != nil {
			if errors.Is(gerr, pgx.ErrNoRows) {
				continue
			}
			return gerr
		}
		// Only delete links that belong to this asset.
		if uuid.UUID(link.AssetID.Bytes) != uuid.UUID(cur.ID.Bytes) {
			continue
		}
		if _, derr := q.DeleteAssetGlossaryLink(ctx, sqlcdb.DeleteAssetGlossaryLinkParams{ID: pgUUID(lid), TermID: link.TermID}); derr != nil {
			return derr
		}
	}
	return nil
}
