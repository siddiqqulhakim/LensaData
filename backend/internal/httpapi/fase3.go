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
	"lensadata/backend/internal/authz"
	"lensadata/backend/internal/catalog"
	sqlcdb "lensadata/backend/internal/db"
)

// ---------- Impact Analysis ----------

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
	_, scope, ok := s.requireCatalogAccess(w, r)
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
		"source_asset_id":      uuidString(asset.ID),
		"source_asset_key":     asset.AssetKey,
		"column":               column,
		"depth":                depth,
		"total_downstream_assets": len(list),
		"by_domain":            domainOut,
		"by_asset_type":        typeOut,
		"pii_impacted_count":   piiCount,
		"verified_impacted_count": verifiedCount,
		"max_depth":            maxDepth,
		"impacted_assets":      list,
	})
}

func sortedAssets(byID map[string]*impactAssetDTO, order []string) []*impactAssetDTO {
	out := make([]*impactAssetDTO, 0, len(order))
	for _, k := range order {
		out = append(out, byID[k])
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0; j-- {
			a, b := out[j-1], out[j]
			if a.Level > b.Level || (a.Level == b.Level && a.AssetKey > b.AssetKey) {
				out[j-1], out[j] = b, a
			} else {
				break
			}
		}
	}
	return out
}

// ---------- Inline edits ----------

type columnPatch struct {
	Name        string   `json:"name"`
	Description *string  `json:"description"`
	Tags        []string `json:"tags"`
}

type assetEditReq struct {
	BaseEditVersion      *int          `json:"base_edit_version"`
	BaseUpdatedAt        *string       `json:"base_updated_at"`
	Description          *string       `json:"description"`
	Tags                 []string      `json:"tags"`
	HasTags              bool          `json:"-"`
	Tier                 *string       `json:"tier"`
	CertificationStatus  *string       `json:"certification_status"`
	OwnerUserID          *string       `json:"owner_user_id"`
	StewardUserID        *string       `json:"steward_user_id"`
	ClassificationsAdd    []classChange `json:"classifications_add"`
	ClassificationsRemove []classChange `json:"classifications_remove"`
	Columns              []columnPatch `json:"columns"`
	GlossaryAdd          []glossaryLinkPatch `json:"glossary_add"`
	GlossaryRemove       []string      `json:"glossary_remove"`
	Reason               string        `json:"reason"`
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
	if req.BaseUpdatedAt != nil && strings.TrimSpace(*req.BaseUpdatedAt) != "" {
		// optional check: base_updated_at is informational; edit_version is authoritative.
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
	canEditRole := isGlobalAdmin(user) ||
		hasRoleInDomain(user, "data_owner", domUUID) ||
		hasRoleInDomain(user, "data_steward", domUUID) ||
		hasRoleInDomain(user, "data_engineer", domUUID) ||
		hasRoleInDomain(user, "custodian", domUUID)
	if !canEditRole {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Your role cannot edit assets (allowed: admin, data_owner, data_steward, data_engineer, custodian)")
		return
	}
	direct := isGlobalAdmin(user) || hasRoleInDomain(user, "data_owner", domUUID)
	if direct {
		if err := s.applyAssetEditBatch(ctx, tx, q, asset, req, user.ID); err != nil {
			if errors.Is(err, errConflict) {
				WriteError(w, r, http.StatusConflict, "conflict", "Asset was modified concurrently")
				return
			}
			s.logger.Error("asset_direct_edit_failed", "request_id", RequestIDFromContext(ctx), "error", err)
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to apply edit")
			return
		}
		_, _ = q.InsertAuditLog(ctx, insertAuditParams(&user.ID, "asset.direct_edit", "catalog_asset", assetID.String(), map[string]any{"reason": req.Reason, "edit_version": int(asset.EditVersion) + 1}))
		if err := tx.Commit(ctx); err != nil {
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit")
			return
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
	_, _ = q.InsertAuditLog(ctx, insertAuditParams(&user.ID, "asset.metadata_edit.requested", "catalog_asset", assetID.String(), map[string]any{"request_id": uuidString(areq.ID), "reason": req.Reason}))
	if err := tx.Commit(ctx); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit")
		return
	}
	WriteJSON(w, http.StatusCreated, map[string]any{
		"mode": "pending_approval", "approval_request_id": uuidString(areq.ID), "status": "pending_owner",
	})
}

// applyAssetEditBatch applies all inline edits atomically in one transaction.
func (s *Server) applyAssetEditBatch(ctx context.Context, tx pgx.Tx, q *sqlcdb.Queries, asset sqlcdb.GetCatalogAssetEditVersionRow, req assetEditReq, actor uuid.UUID) error {
	cur, err := q.GetCatalogAssetEditVersion(ctx, asset.ID)
	if err != nil {
		return err
	}
	if req.BaseEditVersion != nil && int(cur.EditVersion) != *req.BaseEditVersion {
		return errConflict
	}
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
			if _, merr := q.MarkOwnerManual(ctx, asset.ID); merr != nil {
				return merr
			}
		} else {
			if _, merr := q.ClearOwnerManual(ctx, asset.ID); merr != nil {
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
		OwnerUserID: owner, StewardUserID: steward, ID: asset.ID,
	}); err != nil {
		return err
	}
	// Maintain explicit manual override locks: non-empty manual values lock the field
	// against ingestion overwrite; clearing the value releases the lock again.
	updateLock := func(key string, locked bool) error {
		if locked {
			_, lerr := q.AddManualOverride(ctx, sqlcdb.AddManualOverrideParams{ID: asset.ID, Keys: []string{key}})
			return lerr
		}
		_, lerr := q.RemoveManualOverride(ctx, sqlcdb.RemoveManualOverrideParams{ID: asset.ID, Key: key})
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
		if terr := catalog.SyncGeneralTags(ctx, q, asset.ID, "", req.Tags, "manual"); terr != nil {
			return terr
		}
	}
	for _, c := range req.Columns {
		cdesc := ""
		if c.Description != nil {
			cdesc = strings.TrimSpace(*c.Description)
		}
		if _, cerr := q.UpdateColumnDescriptionTags(ctx, sqlcdb.UpdateColumnDescriptionTagsParams{
			Description: cdesc, Tags: c.Tags, AssetID: asset.ID, Name: c.Name,
		}); cerr != nil {
			return cerr
		}
		if c.Description != nil {
			lockKey := "column_description:" + strings.ToLower(strings.TrimSpace(c.Name))
			if strings.TrimSpace(cdesc) != "" {
				if _, lerr := q.AddManualOverride(ctx, sqlcdb.AddManualOverrideParams{ID: asset.ID, Keys: []string{lockKey}}); lerr != nil {
					return lerr
				}
			} else {
				if _, lerr := q.RemoveManualOverride(ctx, sqlcdb.RemoveManualOverrideParams{ID: asset.ID, Key: lockKey}); lerr != nil {
					return lerr
				}
			}
		}
		if c.Tags != nil {
			if terr := catalog.SyncGeneralTags(ctx, q, asset.ID, c.Name, c.Tags, "manual"); terr != nil {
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
		if cerr := s.applyClassificationAdd(ctx, q, asset.ID, col, cls, actor, true); cerr != nil {
			return cerr
		}
	}
	for _, cc := range req.ClassificationsRemove {
		cls, cerr := q.GetClassificationByCode(ctx, strings.ToLower(strings.TrimSpace(cc.Code)))
		if cerr != nil {
			return cerr
		}
		col := strings.TrimSpace(cc.ColumnName)
		if cerr := s.applyClassificationRemove(ctx, tx, q, asset.ID, col, cls); cerr != nil {
			return cerr
		}
	}
	// Glossary links add/remove
	for _, gl := range req.GlossaryAdd {
		tid, _ := uuid.Parse(gl.TermID)
		col := strings.TrimSpace(gl.ColumnName)
		if _, cerr := q.InsertAssetGlossaryLink(ctx, sqlcdb.InsertAssetGlossaryLinkParams{
			TermID: pgUUID(tid), AssetID: asset.ID, ColumnName: pgtype.Text{String: col, Valid: col != ""}, CreatedBy: pgUUID(actor),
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
		if uuid.UUID(link.AssetID.Bytes) != uuid.UUID(asset.ID.Bytes) {
			continue
		}
		if _, derr := q.DeleteAssetGlossaryLink(ctx, sqlcdb.DeleteAssetGlossaryLinkParams{ID: pgUUID(lid), TermID: link.TermID}); derr != nil {
			return derr
		}
	}
	return nil
}

// ---------- Quality ----------

// qualityFilter is the shared set of filters for list + summary endpoints.
type qualityFilter struct {
	DomainSlug pgtype.Text
	Service    pgtype.Text
	Status     pgtype.Text
	Dimension  pgtype.Text
	Severity   pgtype.Text
	Blocking   pgtype.Bool
	Level      pgtype.Text
	Q          pgtype.Text
	AssetID    pgtype.UUID
	Lim        int
	Off        int
}

func parseQualityFilter(r *http.Request, scope catalogScope) (qualityFilter, error) {
	q := r.URL.Query()
	f := qualityFilter{Lim: 25}
	for _, key := range []string{"limit", "page_size"} {
		if v := q.Get(key); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n >= 1 {
				f.Lim = min(n, 200)
			}
		}
	}
	if v := q.Get("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			f.Off = n
		}
	}
	if v := q.Get("page"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 {
			f.Off = (n - 1) * f.Lim
		}
	}
	text := func(key string) pgtype.Text {
		v := strings.TrimSpace(q.Get(key))
		return pgtype.Text{String: v, Valid: v != ""}
	}
	f.DomainSlug = text("domain")
	f.Service = pgtype.Text{String: strings.ToLower(strings.TrimSpace(q.Get("service"))), Valid: strings.TrimSpace(q.Get("service")) != ""}
	f.Status = text("status")
	f.Dimension = text("dimension")
	f.Severity = text("severity")
	f.Level = text("level")
	f.Q = text("q")
	if v := strings.ToLower(strings.TrimSpace(q.Get("blocking"))); v == "true" || v == "false" {
		f.Blocking = pgtype.Bool{Bool: v == "true", Valid: true}
	}
	if v := strings.TrimSpace(q.Get("asset_id")); v != "" {
		if id, err := uuid.Parse(v); err == nil {
			f.AssetID = pgUUID(id)
		}
	}
	return f, nil
}

// resolveQualityFQN maps ?fqn= to asset_id (case-insensitive) when asset_id is absent.
func (s *Server) resolveQualityFQN(r *http.Request, f *qualityFilter) bool {
	if f.AssetID.Valid {
		return true
	}
	fqn := strings.TrimSpace(r.URL.Query().Get("fqn"))
	if fqn == "" {
		return true
	}
	row, err := s.pool.Queries.GetCatalogAssetByFQN(r.Context(), strings.ToLower(fqn))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false
		}
		return true
	}
	f.AssetID = row.ID
	return true
}

func (f qualityFilter) listParams(scope catalogScope) sqlcdb.ListQualityAssertionsParams {
	return sqlcdb.ListQualityAssertionsParams{
		IncludeAll: scope.includeAll, DomainIds: scope.domainIDs,
		DomainSlug: f.DomainSlug, Service: f.Service, Status: f.Status, AssetID: f.AssetID,
		Dimension: f.Dimension, Severity: f.Severity, Blocking: f.Blocking, Level: f.Level, Q: f.Q,
		Lim: int32(f.Lim), Off: int32(f.Off),
	}
}

func (f qualityFilter) countParams(scope catalogScope) sqlcdb.CountQualityAssertionsParams {
	return sqlcdb.CountQualityAssertionsParams{
		IncludeAll: scope.includeAll, DomainIds: scope.domainIDs,
		DomainSlug: f.DomainSlug, Service: f.Service, Status: f.Status, AssetID: f.AssetID,
		Dimension: f.Dimension, Severity: f.Severity, Blocking: f.Blocking, Level: f.Level, Q: f.Q,
	}
}

func (f qualityFilter) summaryParams(scope catalogScope) sqlcdb.QualitySummaryParams {
	return sqlcdb.QualitySummaryParams{
		IncludeAll: scope.includeAll, DomainIds: scope.domainIDs,
		DomainSlug: f.DomainSlug, Service: f.Service, Status: f.Status, AssetID: f.AssetID,
		Dimension: f.Dimension, Severity: f.Severity, Blocking: f.Blocking, Level: f.Level, Q: f.Q,
	}
}

func (f qualityFilter) dimensionParams(scope catalogScope) sqlcdb.QualitySummaryByDimensionParams {
	return sqlcdb.QualitySummaryByDimensionParams{
		IncludeAll: scope.includeAll, DomainIds: scope.domainIDs,
		DomainSlug: f.DomainSlug, Service: f.Service, Status: f.Status, AssetID: f.AssetID,
		Dimension: f.Dimension, Severity: f.Severity, Blocking: f.Blocking, Level: f.Level, Q: f.Q,
	}
}

func (f qualityFilter) blockingParams(scope catalogScope) sqlcdb.QualityBlockingCountParams {
	return sqlcdb.QualityBlockingCountParams{
		IncludeAll: scope.includeAll, DomainIds: scope.domainIDs,
		DomainSlug: f.DomainSlug, Service: f.Service, Status: f.Status, AssetID: f.AssetID,
		Dimension: f.Dimension, Severity: f.Severity, Level: f.Level, Q: f.Q,
	}
}

func qualityAssertionDTO(row sqlcdb.ListQualityAssertionsRow) map[string]any {
	dto := map[string]any{
		"id": uuidString(row.ID), "asset_id": uuidString(row.AssetID),
		"asset_key": row.AssetKey, "asset_name": row.AssetName,
		"domain_slug": nullableText(row.DomainSlug),
		"column_name": nullableText(row.ColumnName),
		"assertion_type": row.AssertionType, "name": row.Name,
		"config": rawOrEmptyObject(row.Config), "status": row.Status,
		"last_result": rawOrEmptyObject(row.LastResult),
		"last_run_at": nullableTime(row.LastRunAt),
		"created_at": row.CreatedAt.Time.UTC().Format(time.RFC3339),
		"dimension": nullableText(row.Dimension),
		"severity": nullableText(row.Severity),
		"blocking": nullableBool(row.Blocking),
		"threshold_pct": nullableFloat(row.ThresholdPct),
		"level": nullableText(row.Level),
		"dbt_unique_id": nullableText(row.DbtUniqueID),
		"attached_node": nullableText(row.AttachedNode),
		"alias": nullableText(row.Alias),
		"original_file_path": nullableText(row.OriginalFilePath),
		"fail_calc": nullableText(row.FailCalc),
		"warn_if": nullableText(row.WarnIf),
		"error_if": nullableText(row.ErrorIf),
		"filter": nullableText(row.WhereClause),
		"where": nullableText(row.WhereClause),
		"raw_code": nullableText(row.RawCode),
		"compiled_code": nullableText(row.CompiledCode),
		"tags": nonNilStrings(row.Tags),
		"failures": nullableInt(row.Failures),
		"execution_time": nullableFloat(row.ExecutionTime),
		"message": nullableText(row.Message),
		"source": row.Source,
		"kwargs": rawOrEmptyObject(row.Kwargs),
		"test_metadata": rawOrEmptyObject(row.TestMetadata),
		"meta": rawOrEmptyObject(row.Meta),
		"timing": rawOrArray(row.Timing),
	}
	return dto
}

func nullableBool(b pgtype.Bool) *bool {
	if !b.Valid {
		return nil
	}
	v := b.Bool
	return &v
}

func nullableInt(v pgtype.Int4) *int {
	if !v.Valid {
		return nil
	}
	n := int(v.Int32)
	return &n
}

func rawOrArray(b []byte) json.RawMessage {
	if len(b) == 0 || string(b) == "null" {
		return json.RawMessage("[]")
	}
	return json.RawMessage(b)
}

func (s *Server) handleQualityAssertions(w http.ResponseWriter, r *http.Request) {
	_, scope, ok := s.requireCatalogAccess(w, r)
	if !ok {
		return
	}
	f, err := parseQualityFilter(r, scope)
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	// Resolve optional ?fqn= to an asset id (case-insensitive).
	if strings.TrimSpace(r.URL.Query().Get("fqn")) != "" && !f.AssetID.Valid {
		if !s.resolveQualityFQN(r, &f) {
			WriteJSON(w, http.StatusOK, map[string]any{"assertions": []any{}, "total": 0, "limit": f.Lim, "offset": f.Off, "page": 1, "page_size": f.Lim})
			return
		}
	}
	ctx := r.Context()
	rows, err := s.pool.Queries.ListQualityAssertions(ctx, f.listParams(scope))
	if err != nil {
		s.logger.Error("quality_list_failed", "error", err)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to list quality assertions")
		return
	}
	total, _ := s.pool.Queries.CountQualityAssertions(ctx, f.countParams(scope))
	items := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		items = append(items, qualityAssertionDTO(row))
	}
	page := 1
	if f.Lim > 0 {
		page = f.Off/f.Lim + 1
	}
	WriteJSON(w, http.StatusOK, map[string]any{"assertions": items, "total": total, "limit": f.Lim, "offset": f.Off, "page": page, "page_size": f.Lim})
}

func (s *Server) qualitySummaryResponse(r *http.Request, w http.ResponseWriter, scope catalogScope, f qualityFilter) {
	ctx := r.Context()
	rows, err := s.pool.Queries.QualitySummary(ctx, f.summaryParams(scope))
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to compute quality summary")
		return
	}
	counts := map[string]int{"pass": 0, "fail": 0, "warn": 0, "error": 0, "skipped": 0, "not_run": 0, "unknown": 0}
	total := 0
	for _, row := range rows {
		if _, ok := counts[row.Status]; !ok {
			counts["unknown"] += int(row.Count)
		} else {
			counts[row.Status] += int(row.Count)
		}
		total += int(row.Count)
	}
	passRate := 0.0
	if total > 0 {
		passRate = float64(counts["pass"]) * 100.0 / float64(total)
	}
	dims, _ := s.pool.Queries.QualitySummaryByDimension(ctx, f.dimensionParams(scope))
	byDimension := make([]map[string]any, 0, len(dims))
	for _, d := range dims {
		byDimension = append(byDimension, map[string]any{"dimension": d.Dimension, "count": d.Count})
	}
	blocking, _ := s.pool.Queries.QualityBlockingCount(ctx, f.blockingParams(scope))
	avgRow, avgErr := s.pool.Queries.GetDqScoreAverageSummary(ctx, sqlcdb.GetDqScoreAverageSummaryParams{
		IncludeAll: scope.includeAll,
		DomainIds:  scope.domainIDs,
		DomainSlug: f.DomainSlug,
		Service:    f.Service,
		AssetID:    f.AssetID,
	})
	var dqScoreAvgPct *float64
	scoredAssetsTotal := 0
	if avgErr == nil {
		scoredAssetsTotal = int(avgRow.ScoredAssetsTotal)
		if avgRow.HasAvg {
			v := avgRow.AvgScorePct
			dqScoreAvgPct = &v
		}
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"total": total, "pass": counts["pass"], "fail": counts["fail"], "warn": counts["warn"],
		"error": counts["error"], "skipped": counts["skipped"], "not_run": counts["not_run"],
		"unknown": counts["unknown"], "pass_rate_pct": passRate,
		"blocking_total": int(blocking), "by_dimension": byDimension,
		"dq_score_avg_pct": dqScoreAvgPct, "scored_assets_total": scoredAssetsTotal,
	})
}

func (s *Server) handleQualitySummary(w http.ResponseWriter, r *http.Request) {
	_, scope, ok := s.requireCatalogAccess(w, r)
	if !ok {
		return
	}
	f, err := parseQualityFilter(r, scope)
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if strings.TrimSpace(r.URL.Query().Get("fqn")) != "" && !f.AssetID.Valid {
		if !s.resolveQualityFQN(r, &f) {
			// Unknown FQN -> empty summary rather than error.
			WriteJSON(w, http.StatusOK, map[string]any{
				"total": 0, "pass": 0, "fail": 0, "warn": 0, "error": 0, "skipped": 0, "not_run": 0, "unknown": 0,
				"pass_rate_pct": 0, "blocking_total": 0, "by_dimension": []any{},
			})
			return
		}
	}
	s.qualitySummaryResponse(r, w, scope, f)
}

func (s *Server) handleQualitySummaryForAsset(w http.ResponseWriter, r *http.Request) {
	_, scope, ok := s.requireCatalogAccess(w, r)
	if !ok {
		return
	}
	assetID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid asset id")
		return
	}
	asset, err := s.pool.Queries.GetCatalogAsset(r.Context(), pgUUID(assetID))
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
	f, _ := parseQualityFilter(r, scope)
	f.AssetID = pgUUID(assetID)
	s.qualitySummaryResponse(r, w, scope, f)
}

type qualityAssertionCreateReq struct {
	AssetID       string         `json:"asset_id"`
	ColumnName    string         `json:"column_name"`
	AssertionType string         `json:"assertion_type"`
	Name          string         `json:"name"`
	Config        map[string]any `json:"config"`
	Status        string         `json:"status"`
	LastResult    map[string]any `json:"last_result"`
	Dimension     string         `json:"dimension"`
	Severity      string         `json:"severity"`
	Blocking      *bool          `json:"blocking"`
	ThresholdPct  *float64       `json:"threshold_pct"`
	Level         string         `json:"level"`
}

func (s *Server) handleQualityAssertionCreate(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, "unauthenticated", "A valid session is required")
		return
	}
	var req qualityAssertionCreateReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid JSON body")
		return
	}
	assetID, err := uuid.Parse(req.AssetID)
	if err != nil {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Invalid asset_id")
		return
	}
	atype := strings.TrimSpace(req.AssertionType)
	switch atype {
	case "freshness", "row_count_min", "not_null", "unique", "schema_drift", "custom":
	default:
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "assertion_type must be freshness|row_count_min|not_null|unique|schema_drift|custom")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "name is required")
		return
	}
	status := strings.ToLower(strings.TrimSpace(req.Status))
	switch status {
	case "pass", "fail", "warn", "error", "skipped", "not_run", "unknown":
	case "":
		status = "not_run"
	default:
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "status must be pass|fail|warn|error|skipped|not_run|unknown")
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
		WriteError(w, r, http.StatusNotFound, "not_found", "Asset not found")
		return
	}
	if !asset.DomainID.Valid || !s.canInDomain(user, "metadata:write", uuid.UUID(asset.DomainID.Bytes)) {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Missing metadata:write in asset domain")
		return
	}
	col := strings.TrimSpace(req.ColumnName)
	if col != "" {
		exists, cerr := q.ColumnExists(ctx, sqlcdb.ColumnExistsParams{AssetID: pgUUID(assetID), ColumnName: col})
		if cerr != nil || !exists {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Column does not exist on asset")
			return
		}
	}
	cfgJSON, _ := json.Marshal(nonNilMap(req.Config))
	resJSON, _ := json.Marshal(nonNilMap(req.LastResult))
	dimension := strings.ToLower(strings.TrimSpace(req.Dimension))
	severity := strings.ToLower(strings.TrimSpace(req.Severity))
	level := strings.ToLower(strings.TrimSpace(req.Level))
	if level == "" {
		if col != "" {
			level = "column"
		} else {
			level = "model"
		}
	}
	var blocking pgtype.Bool
	if req.Blocking != nil {
		blocking = pgtype.Bool{Bool: *req.Blocking, Valid: true}
	}
	var threshold pgtype.Float8
	if req.ThresholdPct != nil {
		threshold = pgtype.Float8{Float64: *req.ThresholdPct, Valid: true}
	}
	row, err := q.UpsertQualityAssertion(ctx, sqlcdb.UpsertQualityAssertionParams{
		AssetID: pgUUID(assetID), ColumnName: pgtype.Text{String: col, Valid: col != ""},
		AssertionType: atype, Name: req.Name, Config: cfgJSON, Status: status,
		LastResult: resJSON, CreatedBy: pgUUID(user.ID),
		Dimension: pgtype.Text{String: dimension, Valid: dimension != ""},
		Severity: pgtype.Text{String: severity, Valid: severity != ""},
		Blocking: blocking, ThresholdPct: threshold,
		Level: pgtype.Text{String: level, Valid: level != ""},
		Source: "manual", Tags: []string{},
		Kwargs: []byte("{}"), TestMetadata: []byte("{}"), Meta: []byte("{}"), Timing: []byte("[]"),
	})
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to save assertion")
		return
	}
	if _, dqErr := catalog.RecomputeDqCurrentScores(ctx, tx, []pgtype.UUID{pgUUID(assetID)}, "", "manual"); dqErr != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to recompute DQ score")
		return
	}
	_, _ = q.InsertAuditLog(ctx, insertAuditParams(&user.ID, "quality.assertion.created", "catalog_asset", assetID.String(), map[string]any{"assertion_id": uuidString(row.ID), "name": req.Name}))
	if err := tx.Commit(ctx); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit")
		return
	}
	WriteJSON(w, http.StatusCreated, map[string]any{
		"id": uuidString(row.ID), "asset_id": assetID.String(), "column_name": col,
		"assertion_type": atype, "name": req.Name, "status": status,
	})
}

func nonNilMap(in map[string]any) map[string]any {
	if in == nil {
		return map[string]any{}
	}
	return in
}

// helper used by quality handlers (placeholder for future use of catalog).
var _ = catalog.ColumnRef{}
var _ = authz.Can
var _ = context.Background

// handleAssetProfile returns the asset_profiles row plus catalog.json stats /
// per-column metadata for the Profile tab.
func (s *Server) handleAssetProfile(w http.ResponseWriter, r *http.Request) {
	_, scope, ok := s.requireCatalogAccess(w, r)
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