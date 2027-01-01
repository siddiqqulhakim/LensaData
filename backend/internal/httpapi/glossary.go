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

type glossaryTermDTO struct {
	ID            string   `json:"id"`
	Slug          string   `json:"slug"`
	Name          string   `json:"name"`
	Definition    string   `json:"definition"`
	Synonyms      []string `json:"synonyms"`
	DomainID      string   `json:"domain_id"`
	DomainSlug    string   `json:"domain_slug"`
	DomainName    string   `json:"domain_name"`
	Status        string   `json:"status"`
	OwnerUserID   *string  `json:"owner_user_id"`
	OwnerName     *string  `json:"owner_name"`
	StewardUserID *string  `json:"steward_user_id"`
	StewardName   *string  `json:"steward_name"`
	Version       int      `json:"version"`
	CreatedAt     string   `json:"created_at"`
	UpdatedAt     string   `json:"updated_at"`
}

func toGlossaryDTO(t sqlcdb.GetGlossaryTermRow) glossaryTermDTO {
	return glossaryTermDTO{
		ID:            uuid.UUID(t.ID.Bytes).String(),
		Slug:          t.Slug,
		Name:          t.Name,
		Definition:    t.Definition,
		Synonyms:      nonNilStrings(t.Synonyms),
		DomainID:      uuid.UUID(t.DomainID.Bytes).String(),
		DomainSlug:    t.DomainSlug,
		DomainName:    t.DomainName,
		Status:        t.Status,
		OwnerUserID:   uuidPtrFromPg(t.OwnerUserID),
		OwnerName:     nullableText(t.OwnerName),
		StewardUserID: uuidPtrFromPg(t.StewardUserID),
		StewardName:   nullableText(t.StewardName),
		Version:       int(t.Version),
		CreatedAt:     t.CreatedAt.Time.UTC().Format(time.RFC3339),
		UpdatedAt:     t.UpdatedAt.Time.UTC().Format(time.RFC3339),
	}
}

func slugify(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	var b strings.Builder
	lastDash := false
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			lastDash = false
		case r == ' ' || r == '_' || r == '-' || r == '/':
			if !lastDash && b.Len() > 0 {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	return strings.Trim(b.String(), "-")
}

func (s *Server) handleGlossaryList(w http.ResponseWriter, r *http.Request) {
	_, scope, ok := s.requireDomainScope(w, r, "glossary:read", "metadata:read")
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
	base := sqlcdb.ListGlossaryTermsParams{
		IncludeAll: scope.includeAll,
		DomainIds:  scope.domainIDs,
		Q:          textOrNull(q.Get("q")),
		DomainSlug: textOrNull(q.Get("domain")),
		Status:     textOrNull(q.Get("status")),
		Lim:        int32(lim),
		Off:        int32(off),
	}
	ctx := r.Context()
	items, total, err := s.glossaTermsList(ctx, base)
	if err != nil {
		s.logger.Error("glossary_list_failed", "request_id", RequestIDFromContext(ctx), "error", err)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to list glossary terms")
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"terms":  items,
		"total":  total,
		"limit":  lim,
		"offset": off,
	})
}

func (s *Server) glossaTermsList(ctx context.Context, p sqlcdb.ListGlossaryTermsParams) ([]glossaryTermDTO, int, error) {
	rows, err := s.pool.Queries.ListGlossaryTerms(ctx, p)
	if err == nil {
		total, cerr := s.pool.Queries.CountGlossaryTerms(ctx, sqlcdb.CountGlossaryTermsParams{
			IncludeAll: p.IncludeAll, DomainIds: p.DomainIds, Q: p.Q, DomainSlug: p.DomainSlug, Status: p.Status,
		})
		if cerr != nil {
			return nil, 0, cerr
		}
		out := make([]glossaryTermDTO, 0, len(rows))
		for _, r := range rows {
			out = append(out, glossaryTermDTO{
				ID: uuid.UUID(r.ID.Bytes).String(), Slug: r.Slug, Name: r.Name, Definition: r.Definition,
				Synonyms: nonNilStrings(r.Synonyms), DomainID: uuid.UUID(r.DomainID.Bytes).String(),
				DomainSlug: r.DomainSlug, DomainName: r.DomainName, Status: r.Status,
				OwnerUserID: uuidPtrFromPg(r.OwnerUserID), OwnerName: nullableText(r.OwnerName),
				StewardUserID: uuidPtrFromPg(r.StewardUserID), StewardName: nullableText(r.StewardName),
				Version: int(r.Version), CreatedAt: r.CreatedAt.Time.UTC().Format(time.RFC3339),
				UpdatedAt: r.UpdatedAt.Time.UTC().Format(time.RFC3339),
			})
		}
		return out, int(total), nil
	}
	s.logger.Info("glossary_search_fallback_ilike", "error", err)
	ilikeRows, err := s.pool.Queries.ListGlossaryTermsILike(ctx, sqlcdb.ListGlossaryTermsILikeParams(p))
	if err != nil {
		return nil, 0, err
	}
	total, err := s.pool.Queries.CountGlossaryTermsILike(ctx, sqlcdb.CountGlossaryTermsILikeParams{
		IncludeAll: p.IncludeAll, DomainIds: p.DomainIds, Q: p.Q, DomainSlug: p.DomainSlug, Status: p.Status,
	})
	if err != nil {
		return nil, 0, err
	}
	out := make([]glossaryTermDTO, 0, len(ilikeRows))
	for _, r := range ilikeRows {
		out = append(out, glossaryTermDTO{
			ID: uuid.UUID(r.ID.Bytes).String(), Slug: r.Slug, Name: r.Name, Definition: r.Definition,
			Synonyms: nonNilStrings(r.Synonyms), DomainID: uuid.UUID(r.DomainID.Bytes).String(),
			DomainSlug: r.DomainSlug, DomainName: r.DomainName, Status: r.Status,
			OwnerUserID: uuidPtrFromPg(r.OwnerUserID), OwnerName: nullableText(r.OwnerName),
			StewardUserID: uuidPtrFromPg(r.StewardUserID), StewardName: nullableText(r.StewardName),
			Version: int(r.Version), CreatedAt: r.CreatedAt.Time.UTC().Format(time.RFC3339),
			UpdatedAt: r.UpdatedAt.Time.UTC().Format(time.RFC3339),
		})
	}
	return out, int(total), nil
}

func (s *Server) handleGlossaryGet(w http.ResponseWriter, r *http.Request) {
	_, scope, ok := s.requireDomainScope(w, r, "glossary:read", "metadata:read")
	if !ok {
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid term id")
		return
	}
	ctx := r.Context()
	term, err := s.pool.Queries.GetGlossaryTerm(ctx, pgUUID(id))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Term not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load term")
		return
	}
	if !scope.allows(term.DomainID) {
		WriteError(w, r, http.StatusForbidden, "forbidden", "No metadata:read access to this term's domain")
		return
	}
	links, _ := s.pool.Queries.ListLinksForTerm(ctx, pgUUID(id))
	linksOut := make([]map[string]any, 0, len(links))
	for _, l := range links {
		linksOut = append(linksOut, map[string]any{
			"id":          uuid.UUID(l.ID.Bytes).String(),
			"term_id":     uuid.UUID(l.TermID.Bytes).String(),
			"asset_id":    uuid.UUID(l.AssetID.Bytes).String(),
			"asset_key":   l.AssetKey,
			"asset_name":  l.AssetName,
			"asset_type":  l.AssetType,
			"domain_slug": nullableText(l.DomainSlug),
			"column_name": nullableText(l.ColumnName),
		})
	}
	pending, _ := s.pool.Queries.ListApprovalRequests(ctx, sqlcdb.ListApprovalRequestsParams{
		IncludeAll: scope.includeAll, DomainIds: scope.domainIDs, PendingOnly: pgtype.Bool{Bool: true, Valid: true},
		Lim: 50, Off: 0,
	})
	pendingOut := make([]map[string]any, 0)
	for _, p := range pending {
		if p.TargetType == "glossary_term" && p.TargetID.Valid && uuid.UUID(p.TargetID.Bytes) == id {
			pendingOut = append(pendingOut, map[string]any{
				"id":                uuid.UUID(p.ID.Bytes).String(),
				"request_type":      p.RequestType,
				"status":            p.Status,
				"requested_by_name": p.RequestedByName,
				"created_at":        p.CreatedAt.Time.UTC().Format(time.RFC3339),
			})
		}
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"term":              toGlossaryDTO(term),
		"links":             linksOut,
		"pending_approvals": pendingOut,
	})
}

type glossaryCreateReq struct {
	Slug          string   `json:"slug"`
	Name          string   `json:"name"`
	Definition    string   `json:"definition"`
	Synonyms      []string `json:"synonyms"`
	Domain        string   `json:"domain"`
	OwnerUserID   *string  `json:"owner_user_id"`
	StewardUserID *string  `json:"steward_user_id"`
}

func (s *Server) handleGlossaryCreate(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, "unauthenticated", "A valid session is required")
		return
	}
	var req glossaryCreateReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid JSON body")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Definition = strings.TrimSpace(req.Definition)
	req.Domain = strings.ToLower(strings.TrimSpace(req.Domain))
	if req.Domain == "" {
		req.Domain = "default"
	}
	if req.Slug == "" {
		req.Slug = slugify(req.Name)
	} else {
		req.Slug = slugify(req.Slug)
	}
	var details []ErrorDetail
	if req.Name == "" {
		details = append(details, ErrorDetail{Path: "/name", Message: "name is required"})
	}
	if req.Definition == "" {
		details = append(details, ErrorDetail{Path: "/definition", Message: "definition is required"})
	}
	if req.Slug == "" {
		details = append(details, ErrorDetail{Path: "/slug", Message: "slug is required"})
	}
	if len(details) > 0 {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Validation failed", details...)
		return
	}

	dom, err := s.domainBySlug(r.Context(), req.Domain)
	if err != nil {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Unknown domain", ErrorDetail{Path: "/domain", Message: "unknown domain slug"})
		return
	}
	domID := uuid.UUID(dom.Bytes)
	if !s.canInDomain(user, "metadata:write", domID) {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Missing metadata:write in target domain")
		return
	}
	if _, err := s.pool.Queries.GetGlossaryTermBySlug(r.Context(), req.Slug); err == nil {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Slug already exists", ErrorDetail{Path: "/slug", Message: "slug must be unique"})
		return
	}

	ownerPg, err := pgFromUUIDPtr(req.OwnerUserID)
	if err != nil {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Invalid owner_user_id")
		return
	}
	stewardPg, err := pgFromUUIDPtr(req.StewardUserID)
	if err != nil {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Invalid steward_user_id")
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

	term, err := q.CreateGlossaryTerm(ctx, sqlcdb.CreateGlossaryTermParams{
		Slug:          req.Slug,
		Name:          req.Name,
		Definition:    req.Definition,
		Synonyms:      nonNilStrings(req.Synonyms),
		DomainID:      dom,
		Status:        "pending_approval",
		OwnerUserID:   ownerPg,
		StewardUserID: stewardPg,
		CreatedBy:     pgUUID(user.ID),
	})
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to create term")
		return
	}

	payload, _ := json.Marshal(map[string]any{
		"slug": term.Slug, "name": term.Name, "definition": term.Definition,
		"synonyms": req.Synonyms, "domain_slug": req.Domain,
		"owner_user_id": req.OwnerUserID, "steward_user_id": req.StewardUserID,
	})
	reqRow, err := createApprovalWithSteps(ctx, q, createApprovalInput{
		RequestType: "glossary_create", TargetType: "glossary_term", TargetID: pgUUID(term.ID.Bytes),
		DomainID: dom, BaseVersion: intPtr(1), Payload: payload, RequestedBy: user.ID,
	})
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to create approval request")
		return
	}
	_, _ = q.InsertAuditLog(ctx, insertAuditParams(&user.ID, "glossary.create.requested", "glossary_term", uuid.UUID(term.ID.Bytes).String(), map[string]any{"slug": term.Slug, "request_id": uuid.UUID(reqRow.ID.Bytes).String()}))
	if err := tx.Commit(ctx); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit")
		return
	}
	WriteJSON(w, http.StatusCreated, map[string]any{
		"term_id":    uuid.UUID(term.ID.Bytes).String(),
		"request_id": uuid.UUID(reqRow.ID.Bytes).String(),
		"status":     "pending_steward",
	})
}

type glossaryUpdateReq struct {
	Name          *string  `json:"name"`
	Definition    *string  `json:"definition"`
	Synonyms      []string `json:"synonyms"`
	OwnerUserID   *string  `json:"owner_user_id"`
	StewardUserID *string  `json:"steward_user_id"`
	BaseVersion   *int     `json:"base_version"`
}

func (s *Server) handleGlossaryProposeUpdate(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, "unauthenticated", "A valid session is required")
		return
	}
	termID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid term id")
		return
	}
	var req glossaryUpdateReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid JSON body")
		return
	}
	ctx := r.Context()
	term, err := s.pool.Queries.GetGlossaryTerm(ctx, pgUUID(termID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Term not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load term")
		return
	}
	domID := uuid.UUID(term.DomainID.Bytes)
	if !s.canInDomain(user, "metadata:write", domID) {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Missing metadata:write in term domain")
		return
	}
	if req.BaseVersion == nil {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "base_version is required", ErrorDetail{Path: "/base_version", Message: "base_version is required"})
		return
	}

	newName := term.Name
	newDef := term.Definition
	newSynonyms := term.Synonyms
	if req.Name != nil {
		newName = strings.TrimSpace(*req.Name)
	}
	if req.Definition != nil {
		newDef = strings.TrimSpace(*req.Definition)
	}
	if req.Synonyms != nil {
		newSynonyms = req.Synonyms
	}
	if newName == "" || newDef == "" {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "name and definition must not be empty")
		return
	}
	ownerPg := term.OwnerUserID
	stewardPg := term.StewardUserID
	if req.OwnerUserID != nil {
		if ownerPg, err = pgFromUUIDPtr(req.OwnerUserID); err != nil {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Invalid owner_user_id")
			return
		}
	}
	if req.StewardUserID != nil {
		if stewardPg, err = pgFromUUIDPtr(req.StewardUserID); err != nil {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Invalid steward_user_id")
			return
		}
	}
	changed := newName != term.Name || newDef != term.Definition ||
		strings.Join(newSynonyms, "\x00") != strings.Join(term.Synonyms, "\x00") ||
		ownerPg != term.OwnerUserID || stewardPg != term.StewardUserID
	if !changed {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "No-op update: nothing changed")
		return
	}
	payload, _ := json.Marshal(map[string]any{
		"name": newName, "definition": newDef, "synonyms": newSynonyms,
		"owner_user_id": uuidPtrFromPg(ownerPg), "steward_user_id": uuidPtrFromPg(stewardPg),
	})
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to start transaction")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := sqlcdb.New(tx)
	reqRow, err := createApprovalWithSteps(ctx, q, createApprovalInput{
		RequestType: "glossary_update", TargetType: "glossary_term", TargetID: term.ID,
		DomainID: term.DomainID, BaseVersion: req.BaseVersion, Payload: payload, RequestedBy: user.ID,
	})
	if errors.Is(err, errConflict) {
		WriteError(w, r, http.StatusConflict, "conflict", "An active approval request already exists for this term and type")
		return
	}
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to create approval request")
		return
	}
	_, _ = q.InsertAuditLog(ctx, insertAuditParams(&user.ID, "glossary.update.requested", "glossary_term", termID.String(), map[string]any{"request_id": uuid.UUID(reqRow.ID.Bytes).String()}))
	if err := tx.Commit(ctx); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit")
		return
	}
	WriteJSON(w, http.StatusCreated, map[string]any{"request_id": uuid.UUID(reqRow.ID.Bytes).String(), "status": "pending_steward"})
}

type glossaryDeprecateReq struct {
	BaseVersion *int `json:"base_version"`
}

func (s *Server) handleGlossaryProposeDeprecate(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, "unauthenticated", "A valid session is required")
		return
	}
	termID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid term id")
		return
	}
	var req glossaryDeprecateReq
	_ = json.NewDecoder(r.Body).Decode(&req)
	ctx := r.Context()
	term, err := s.pool.Queries.GetGlossaryTerm(ctx, pgUUID(termID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Term not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load term")
		return
	}
	if !s.canInDomain(user, "metadata:write", uuid.UUID(term.DomainID.Bytes)) {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Missing metadata:write in term domain")
		return
	}
	if req.BaseVersion == nil {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "base_version is required")
		return
	}
	if term.Status == "deprecated" {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Term is already deprecated")
		return
	}
	payload, _ := json.Marshal(map[string]any{})
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to start transaction")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := sqlcdb.New(tx)
	reqRow, err := createApprovalWithSteps(ctx, q, createApprovalInput{
		RequestType: "glossary_deprecate", TargetType: "glossary_term", TargetID: term.ID,
		DomainID: term.DomainID, BaseVersion: req.BaseVersion, Payload: payload, RequestedBy: user.ID,
	})
	if errors.Is(err, errConflict) {
		WriteError(w, r, http.StatusConflict, "conflict", "An active approval request already exists for this term and type")
		return
	}
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to create approval request")
		return
	}
	_, _ = q.InsertAuditLog(ctx, insertAuditParams(&user.ID, "glossary.deprecate.requested", "glossary_term", termID.String(), map[string]any{"request_id": uuid.UUID(reqRow.ID.Bytes).String()}))
	if err := tx.Commit(ctx); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit")
		return
	}
	WriteJSON(w, http.StatusCreated, map[string]any{"request_id": uuid.UUID(reqRow.ID.Bytes).String(), "status": "pending_steward"})
}

// --- Glossary links ---

type glossaryLinkReq struct {
	AssetID    string  `json:"asset_id"`
	ColumnName *string `json:"column_name"`
}

func (s *Server) handleGlossaryAddLink(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, "unauthenticated", "A valid session is required")
		return
	}
	termID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid term id")
		return
	}
	var req glossaryLinkReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid JSON body")
		return
	}
	assetID, err := uuid.Parse(req.AssetID)
	if err != nil {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Invalid asset_id")
		return
	}
	ctx := r.Context()
	term, err := s.pool.Queries.GetGlossaryTerm(ctx, pgUUID(termID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Term not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load term")
		return
	}
	if !s.canInDomain(user, "metadata:write", uuid.UUID(term.DomainID.Bytes)) {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Missing metadata:write in term domain")
		return
	}
	asset, err := s.pool.Queries.GetCatalogAsset(ctx, pgUUID(assetID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Asset not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load asset")
		return
	}
	if asset.DomainID.Valid && !s.canInDomain(user, "metadata:write", uuid.UUID(asset.DomainID.Bytes)) {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Missing metadata:write in asset domain")
		return
	}
	col := ""
	if req.ColumnName != nil {
		col = strings.TrimSpace(*req.ColumnName)
	}
	if col != "" {
		exists, cerr := s.pool.Queries.ColumnExists(ctx, sqlcdb.ColumnExistsParams{AssetID: pgUUID(assetID), ColumnName: col})
		if cerr != nil || !exists {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Column does not exist on asset", ErrorDetail{Path: "/column_name", Message: "unknown column"})
			return
		}
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to start transaction")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := sqlcdb.New(tx)
	inserted, ierr := q.InsertAssetGlossaryLink(ctx, sqlcdb.InsertAssetGlossaryLinkParams{
		TermID: pgUUID(termID), AssetID: pgUUID(assetID),
		ColumnName: pgtype.Text{String: col, Valid: col != ""}, CreatedBy: pgUUID(user.ID),
	})
	var linkID uuid.UUID
	if ierr == nil {
		linkID = uuid.UUID(inserted.ID.Bytes)
	} else {
		existing, gerr := q.GetAssetGlossaryLinkByKey(ctx, sqlcdb.GetAssetGlossaryLinkByKeyParams{
			TermID: pgUUID(termID), AssetID: pgUUID(assetID), ColumnName: col,
		})
		if gerr != nil {
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to link asset")
			return
		}
		linkID = uuid.UUID(existing.ID.Bytes)
	}
	_, _ = q.InsertAuditLog(ctx, insertAuditParams(&user.ID, "glossary.link.added", "glossary_term", termID.String(), map[string]any{"link_id": linkID.String(), "asset_id": assetID.String(), "column_name": col}))
	if err := tx.Commit(ctx); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit")
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"id": linkID.String(), "term_id": termID.String(), "asset_id": assetID.String(), "column_name": col})
}

func (s *Server) handleGlossaryRemoveLink(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, "unauthenticated", "A valid session is required")
		return
	}
	termID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid term id")
		return
	}
	linkID, err := uuid.Parse(chi.URLParam(r, "link_id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid link id")
		return
	}
	ctx := r.Context()
	term, err := s.pool.Queries.GetGlossaryTerm(ctx, pgUUID(termID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Term not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load term")
		return
	}
	if !s.canInDomain(user, "metadata:write", uuid.UUID(term.DomainID.Bytes)) {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Missing metadata:write in term domain")
		return
	}
	link, err := s.pool.Queries.GetAssetGlossaryLink(ctx, pgUUID(linkID))
	if err != nil {
		WriteError(w, r, http.StatusNotFound, "not_found", "Link not found")
		return
	}
	asset, aerr := s.pool.Queries.GetCatalogAsset(ctx, link.AssetID)
	if aerr == nil && asset.DomainID.Valid && !s.canInDomain(user, "metadata:write", uuid.UUID(asset.DomainID.Bytes)) {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Missing metadata:write in asset domain")
		return
	}
	rows, err := s.pool.Queries.DeleteAssetGlossaryLink(ctx, sqlcdb.DeleteAssetGlossaryLinkParams{ID: pgUUID(linkID), TermID: pgUUID(termID)})
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to remove link")
		return
	}
	if rows == 0 {
		WriteError(w, r, http.StatusNotFound, "not_found", "Link not found")
		return
	}
	_, _ = s.pool.Queries.InsertAuditLog(ctx, insertAuditParams(&user.ID, "glossary.link.removed", "glossary_term", termID.String(), map[string]any{"link_id": linkID.String()}))
	w.WriteHeader(http.StatusNoContent)
}
