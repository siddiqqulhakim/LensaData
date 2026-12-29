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

// --- helpers ---

func (s *Server) userScopeForRead(w http.ResponseWriter, r *http.Request) (*auth.DBUser, catalogScope, bool) {
	return s.requireCatalogAccess(w, r)
}

// hasRoleInDomain reports whether user has a binding for roleName that applies
// to domainID (global binding or binding scoped to that domain).
func hasRoleInDomain(user *auth.DBUser, roleName string, domainID uuid.UUID) bool {
	for _, b := range user.Subject.Bindings {
		if b.Role != roleName {
			continue
		}
		if b.DomainID == nil || *b.DomainID == domainID {
			return true
		}
	}
	return false
}

func isGlobalAdmin(user *auth.DBUser) bool {
	for _, b := range user.Subject.Bindings {
		if b.Role == "admin" && b.DomainID == nil {
			return true
		}
	}
	return false
}

// domainOfUserAccess checks permission perm (authz.Can semantics) for domain.
func (s *Server) canInDomain(user *auth.DBUser, perm string, domainID uuid.UUID) bool {
	return authz.Can(user.Subject, perm, &domainID)
}

func (s *Server) domainBySlug(ctx context.Context, slug string) (pgtype.UUID, error) {
	dom, err := s.pool.Queries.GetActiveDomainBySlug(ctx, strings.ToLower(strings.TrimSpace(slug)))
	if err != nil {
		return pgtype.UUID{}, err
	}
	return dom.ID, nil
}

func (s *Server) domainByID(ctx context.Context, id uuid.UUID) (pgtype.UUID, error) {
	dom, err := s.pool.Queries.GetDomainByID(ctx, pgUUID(id))
	if err != nil {
		return pgtype.UUID{}, err
	}
	return dom.ID, nil
}

func textOrNull(sv string) pgtype.Text {
	v := strings.TrimSpace(sv)
	return pgtype.Text{String: v, Valid: v != ""}
}

func uuidPtrFromPg(id pgtype.UUID) *string {
	if !id.Valid {
		return nil
	}
	v := uuid.UUID(id.Bytes).String()
	return &v
}

func pgFromUUIDPtr(p *string) (pgtype.UUID, error) {
	if p == nil || strings.TrimSpace(*p) == "" {
		return pgtype.UUID{}, nil
	}
	id, err := uuid.Parse(*p)
	if err != nil {
		return pgtype.UUID{}, err
	}
	return pgUUID(id), nil
}

func pgTextPtr(p *string) pgtype.Text {
	if p == nil {
		return pgtype.Text{}
	}
	return pgtype.Text{String: *p, Valid: true}
}

func (s *Server) writeJSONWithAudit(ctx context.Context, q *sqlcdb.Queries, actor *uuid.UUID, action, resType, resID string, meta map[string]any, status int, w http.ResponseWriter, payload any) {
	_, _ = q.InsertAuditLog(ctx, insertAuditParams(actor, action, resType, resID, meta))
	WriteJSON(w, status, payload)
}

// --- Glossary ---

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
	user, scope, ok := s.userScopeForRead(w, r)
	if !ok {
		return
	}
	_ = user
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
	ilikeRows, err := s.pool.Queries.ListGlossaryTermsILike(ctx, sqlcdb.ListGlossaryTermsILikeParams{
		IncludeAll: p.IncludeAll, DomainIds: p.DomainIds, Q: p.Q, DomainSlug: p.DomainSlug, Status: p.Status,
		Lim: p.Lim, Off: p.Off,
	})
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
	_, scope, ok := s.userScopeForRead(w, r)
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
	var pendingOut []map[string]any
	for _, p := range pending {
		if p.TargetType == "glossary_term" && p.TargetID.Valid && uuid.UUID(p.TargetID.Bytes) == id {
			pendingOut = append(pendingOut, map[string]any{
				"id":           uuid.UUID(p.ID.Bytes).String(),
				"request_type": p.RequestType,
				"status":       p.Status,
				"requested_by_name": p.RequestedByName,
				"created_at":   p.CreatedAt.Time.UTC().Format(time.RFC3339),
			})
		}
	}
	if pendingOut == nil {
		pendingOut = []map[string]any{}
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"term":           toGlossaryDTO(term),
		"links":          linksOut,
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
		"term_id":      uuid.UUID(term.ID.Bytes).String(),
		"request_id":   uuid.UUID(reqRow.ID.Bytes).String(),
		"status":       "pending_steward",
	})
}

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

type glossaryUpdateReq struct {
	Name          *string  `json:"name"`
	Definition    *string  `json:"definition"`
	Synonyms      []string `json:"synonyms"`
	HasSynonyms   bool     `json:"-"`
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
	term, err := s.pool.Queries.GetGlossaryTermForUpdate(ctx, pgUUID(termID))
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
	term, err := s.pool.Queries.GetGlossaryTermForUpdate(ctx, pgUUID(termID))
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

// --- Classifications & users ---

func (s *Server) handleListClassifications(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, "unauthenticated", "A valid session is required")
		return
	}
	if !authz.Can(user.Subject, "metadata:read", nil) && len(s.readableDomains(user)) == 0 {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Missing metadata:read")
		return
	}
	// Compatibility: expose the system sensitivity/pii tag groups in the legacy
	// classifications shape so existing approval/inline-edit flows keep working.
	ctx := r.Context()
	sens, _ := s.pool.Queries.ListTags(ctx, sqlcdb.ListTagsParams{GroupSlug: pgtype.Text{String: "sensitivity", Valid: true}})
	pii, _ := s.pool.Queries.ListTags(ctx, sqlcdb.ListTagsParams{GroupSlug: pgtype.Text{String: "pii", Valid: true}})
	out := make([]map[string]any, 0, len(sens)+len(pii))
	addTag := func(t sqlcdb.ListTagsRow) {
		code, ok := catalog.TagFqnToClassificationCode(t.Fqn)
		if !ok {
			return
		}
		sev := 0
		if cls, cerr := s.pool.Queries.GetClassificationByCode(ctx, code); cerr == nil {
			sev = int(cls.Severity)
		}
		out = append(out, map[string]any{
			"id": uuidString(t.ID), "code": code, "name": t.Name,
			"description": t.Description, "severity": sev, "color_key": t.ColorKey,
		})
	}
	for _, t := range sens {
		addTag(t)
	}
	for _, t := range pii {
		addTag(t)
	}
	WriteJSON(w, http.StatusOK, map[string]any{"classifications": out})
}

func (s *Server) readableDomains(user *auth.DBUser) []uuid.UUID {
	seen := map[uuid.UUID]struct{}{}
	var out []uuid.UUID
	for _, b := range user.Subject.Bindings {
		if b.DomainID == nil {
			continue
		}
		for _, p := range user.Subject.RolePermissions[b.Role] {
			if p == "metadata:read" {
				if _, ok := seen[*b.DomainID]; !ok {
					seen[*b.DomainID] = struct{}{}
					out = append(out, *b.DomainID)
				}
				break
			}
		}
	}
	return out
}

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

// --- Asset governance requests ---

type assetGovernanceReq struct {
	Action               string  `json:"action"` // certification | ownership | classification
	CertificationStatus  *string `json:"certification_status"`
	Tier                 *string `json:"tier"`
	OwnerUserID          *string `json:"owner_user_id"`
	StewardUserID        *string `json:"steward_user_id"`
	Operation            *string `json:"operation"` // add | remove
	ColumnName           *string `json:"column_name"`
	ClassificationCode   *string `json:"classification_code"`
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
	_, _ = q.InsertAuditLog(ctx, insertAuditParams(&user.ID, "governance."+reqType+".requested", "catalog_asset", assetID.String(), map[string]any{"request_id": uuid.UUID(reqRow.ID.Bytes).String()}))
	if err := tx.Commit(ctx); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit")
		return
	}
	WriteJSON(w, http.StatusCreated, map[string]any{"request_id": uuid.UUID(reqRow.ID.Bytes).String(), "status": "pending_steward"})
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

// --- Approvals ---

func (s *Server) handleApprovalsList(w http.ResponseWriter, r *http.Request) {
	user, scope, ok := s.userScopeForRead(w, r)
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
	user, scope, ok := s.userScopeForRead(w, r)
	if !ok {
		return
	}
	_ = user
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
	WriteJSON(w, http.StatusOK, map[string]any{
		"target": target,
		"request": map[string]any{
			"id":                uuid.UUID(req.ID.Bytes).String(),
			"request_type":      req.RequestType,
			"target_type":       req.TargetType,
			"target_id":         uuidPtrFromPg(req.TargetID),
			"domain_id":         uuid.UUID(req.DomainID.Bytes).String(),
			"domain_slug":       req.DomainSlug,
			"domain_name":       req.DomainName,
			"status":            req.Status,
			"base_version":      func() any { if req.BaseVersion.Valid { return req.BaseVersion.Int32 }; return nil }(),
			"payload":           json.RawMessage(req.Payload),
			"requested_by":      uuid.UUID(req.RequestedBy.Bytes).String(),
			"requested_by_name": req.RequestedByName,
			"requested_by_email": req.RequestedByEmail,
			"decided_at":        nullableTime(req.DecidedAt),
			"created_at":        req.CreatedAt.Time.UTC().Format(time.RFC3339),
			"updated_at":        req.UpdatedAt.Time.UTC().Format(time.RFC3339),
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
		// compare numeric/star values via fmt string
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
					addDiff("classification", strings.Join(curList, ", "), proposed["operation"].(string)+" "+derefAny(proposed["classification_code"])+":"+derefAny(proposed["column_name"]))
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
		Status:     stepStatus,
		DecidedBy:  pgUUID(user.ID),
		Comment:    pgtype.Text{String: req.Comment, Valid: req.Comment != ""},
		RequestID:  areq.ID,
		StepOrder:  int32(stepOrder),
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
		_, _ = q.InsertAuditLog(ctx, insertAuditParams(&user.ID, "approval.rejected", "approval_request", id.String(), map[string]any{"step": stepOrder, "comment": req.Comment}))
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
		_, _ = q.InsertAuditLog(ctx, insertAuditParams(&user.ID, "approval.step1.approved", "approval_request", id.String(), map[string]any{"step": 1}))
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
	_, _ = q.InsertAuditLog(ctx, insertAuditParams(&user.ID, "approval.approved", "approval_request", id.String(), map[string]any{"step": 2, "request_type": areq.RequestType}))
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
		// lock the asset row by updating with COALESCE semantics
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
			if err := s.applyClassificationAdd(ctx, q, areq.TargetID, col, cls, actor, true); err != nil {
				return err
			}
			return nil
		}
		if p.Operation == "remove" {
			if err := s.applyClassificationRemove(ctx, tx, q, areq.TargetID, col, cls); err != nil {
				return err
			}
			return nil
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
		if err := s.applyAssetEditBatch(ctx, tx, q, cur, req, actor); err != nil {
			return err
		}
		return nil
	}
	return errors.New("unsupported request type")
}

func isAdminBaseMismatch(areq sqlcdb.ApprovalRequest, currentVersion int32) bool {
	return areq.BaseVersion.Valid && areq.BaseVersion.Int32 != currentVersion
}

// applyClassificationAdd adds a manual classification and (for severity >= 2)
// propagates it idempotently downstream; manual rows are never overwritten.
func (s *Server) applyClassificationAdd(ctx context.Context, q *sqlcdb.Queries, assetID pgtype.UUID, columnName string, cls sqlcdb.Classification, actor uuid.UUID, manual bool) error {
	source := "manual"
	var createdBy pgtype.UUID = pgUUID(actor)
	if !manual {
		source = "propagated"
		createdBy = pgtype.UUID{}
	}
	_, err := q.InsertAssetClassification(ctx, sqlcdb.InsertAssetClassificationParams{
		AssetID: assetID, ColumnName: pgtype.Text{String: columnName, Valid: columnName != ""},
		ClassificationID: cls.ID, Source: source, PropagatedFromAssetID: pgtype.UUID{}, CreatedBy: createdBy,
	})
	if err != nil {
		return err
	}
	if terr := catalog.SyncTagForClassification(ctx, q, assetID, columnName, cls.Code, source, pgtype.UUID{}, createdBy); terr != nil {
		return terr
	}
	_, _ = q.InsertAuditLog(ctx, insertAuditParams(&actor, "classification.added", "catalog_asset", uuid.UUID(assetID.Bytes).String(), map[string]any{"classification_code": cls.Code, "column_name": columnName, "source": source}))
	if cls.Severity < 2 {
		return nil
	}
	if err := s.propagateClassification(ctx, q, assetID, columnName, cls); err != nil {
		return err
	}
	_, _ = q.InsertAuditLog(ctx, insertAuditParams(&actor, "classification.propagated", "catalog_asset", uuid.UUID(assetID.Bytes).String(), map[string]any{"classification_code": cls.Code, "column_name": columnName}))
	return nil
}

func (s *Server) propagateClassification(ctx context.Context, q *sqlcdb.Queries, fromAsset pgtype.UUID, columnName string, cls sqlcdb.Classification) error {
	if columnName != "" {
		pairs, err := q.DownstreamColumnPairs(ctx, sqlcdb.DownstreamColumnPairsParams{AssetID: fromAsset, ColumnName: columnName})
		if err != nil {
			return err
		}
		for _, p := range pairs {
			if p.AssetID.Bytes == fromAsset.Bytes && p.ColumnName == columnName {
				continue
			}
			if err := s.addPropagatedIfNoManual(ctx, q, p.AssetID, p.ColumnName, cls, fromAsset); err != nil {
				return err
			}
		}
		return nil
	}
	targets, err := q.DownstreamAssetIDs(ctx, fromAsset)
	if err != nil {
		return err
	}
	for _, t := range targets {
		if t.Bytes == fromAsset.Bytes {
			continue
		}
		if err := s.addPropagatedIfNoManual(ctx, q, t, "", cls, fromAsset); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) addPropagatedIfNoManual(ctx context.Context, q *sqlcdb.Queries, assetID pgtype.UUID, columnName string, cls sqlcdb.Classification, fromAsset pgtype.UUID) error {
	hasManual, err := q.HasManualClassification(ctx, sqlcdb.HasManualClassificationParams{
		AssetID: assetID, ColumnName: columnName, ClassificationID: cls.ID,
	})
	if err != nil {
		return err
	}
	if hasManual {
		return nil
	}
	_, err = q.InsertAssetClassification(ctx, sqlcdb.InsertAssetClassificationParams{
		AssetID: assetID, ColumnName: pgtype.Text{String: columnName, Valid: columnName != ""},
		ClassificationID: cls.ID, Source: "propagated",
		PropagatedFromAssetID: fromAsset, CreatedBy: pgtype.UUID{},
	})
	if err != nil {
		return err
	}
	if hasManualTag, terr := catalog.HasManualTagForClassification(ctx, q, assetID, columnName, cls.Code); terr == nil && !hasManualTag {
		if serr := catalog.SyncTagForClassification(ctx, q, assetID, columnName, cls.Code, "propagated", fromAsset, pgtype.UUID{}); serr != nil {
			return serr
		}
	}
	return nil
}

func (s *Server) applyClassificationRemove(ctx context.Context, tx pgx.Tx, q *sqlcdb.Queries, assetID pgtype.UUID, columnName string, cls sqlcdb.Classification) error {
	rows, err := q.DeleteManualAssetClassification(ctx, sqlcdb.DeleteManualAssetClassificationParams{
		AssetID: assetID, ColumnName: columnName, ClassificationID: cls.ID,
	})
	if err != nil {
		return err
	}
	if rows > 0 {
		if terr := catalog.DeleteManualTagForClassification(ctx, q, assetID, columnName, cls.Code); terr != nil {
			return terr
		}
		// Clean up propagated rows derived from the removed manual classification.
		// ReconcileAfterManualRemoved expects a pgx.Tx; tx is passed in by callers.
		if _, rerr := catalog.ReconcileAfterManualRemoved(ctx, tx, assetID, columnName, cls.ID, cls.Code); rerr != nil {
			return rerr
		}
	}
	return nil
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
	_, _ = q.InsertAuditLog(ctx, insertAuditParams(&user.ID, "approval.cancelled", "approval_request", id.String(), map[string]any{}))
	if err := tx.Commit(ctx); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit")
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"request_id": id.String(), "status": "cancelled"})
}

// --- Scorecard ---

func (s *Server) handleGovernanceScorecard(w http.ResponseWriter, r *http.Request) {
	_, scope, ok := s.userScopeForRead(w, r)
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
	WriteJSON(w, http.StatusOK, map[string]any{
		"assets_total":             sc.AssetsTotal,
		"with_description_pct":     sc.WithDescriptionPct,
		"with_owner_pct":           sc.WithOwnerPct,
		"with_steward_pct":         sc.WithStewardPct,
		"verified_pct":             sc.VerifiedPct,
		"pii_assets_count":         ex.PiiAssetsCount,
		"approved_terms_count":     ex.ApprovedTermsCount,
		"pending_approvals_count":  ex.PendingApprovalsCount,
	})
}
