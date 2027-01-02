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
	"lensadata/backend/internal/jobs"
)

type glossaryGroupDTO struct {
	ID          string `json:"id"`
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	Description string `json:"description"`
	ColorKey    string `json:"color_key"`
	IsSystem    bool   `json:"is_system"`
	SortOrder   int    `json:"sort_order"`
	TermCount   int    `json:"term_count"`
	UsageCount  int    `json:"usage_count"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
}

type glossaryTermDTO struct {
	ID            string   `json:"id"`
	Slug          string   `json:"slug"`
	Name          string   `json:"name"`
	Definition    string   `json:"definition"`
	Synonyms      []string `json:"synonyms"`
	DomainID      string   `json:"domain_id"`
	DomainSlug    string   `json:"domain_slug"`
	DomainName    string   `json:"domain_name"`
	GroupID       *string  `json:"group_id"`
	GroupSlug     *string  `json:"group_slug"`
	GroupName     *string  `json:"group_name"`
	GroupColorKey *string  `json:"group_color_key"`
	Status        string   `json:"status"`
	OwnerUserID   *string  `json:"owner_user_id"`
	OwnerName     *string  `json:"owner_name"`
	StewardUserID *string  `json:"steward_user_id"`
	StewardName   *string  `json:"steward_name"`
	UsageCount    int      `json:"usage_count"`
	Version       int      `json:"version"`
	CreatedAt     string   `json:"created_at"`
	UpdatedAt     string   `json:"updated_at"`
}

func toGlossaryDTO(t sqlcdb.GetGlossaryTermRow, usageCount int) glossaryTermDTO {
	return glossaryTermDTO{
		ID:            uuid.UUID(t.ID.Bytes).String(),
		Slug:          t.Slug,
		Name:          t.Name,
		Definition:    t.Definition,
		Synonyms:      nonNilStrings(t.Synonyms),
		DomainID:      uuid.UUID(t.DomainID.Bytes).String(),
		DomainSlug:    t.DomainSlug,
		DomainName:    t.DomainName,
		GroupID:       uuidPtrFromPg(t.GroupID),
		GroupSlug:     nullableText(t.GroupSlug),
		GroupName:     nullableText(t.GroupName),
		GroupColorKey: nullableText(t.GroupColorKey),
		Status:        t.Status,
		OwnerUserID:   uuidPtrFromPg(t.OwnerUserID),
		OwnerName:     nullableText(t.OwnerName),
		StewardUserID: uuidPtrFromPg(t.StewardUserID),
		StewardName:   nullableText(t.StewardName),
		UsageCount:    usageCount,
		Version:       int(t.Version),
		CreatedAt:     t.CreatedAt.Time.UTC().Format(time.RFC3339),
		UpdatedAt:     t.UpdatedAt.Time.UTC().Format(time.RFC3339),
	}
}

func (s *Server) requireGlossaryGroupWrite(w http.ResponseWriter, r *http.Request) (*auth.DBUser, bool) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, "unauthenticated", "A valid session is required")
		return nil, false
	}
	if !authzCanAny(user, nil, "glossary:manage", "metadata:write", "admin:manage") && !isGlobalAdmin(user) {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Missing required permission: glossary:manage or metadata:write")
		return nil, false
	}
	return user, true
}

func (s *Server) resolveGlossaryGroupID(ctx context.Context, raw *string) (pgtype.UUID, error) {
	if raw != nil && strings.TrimSpace(*raw) != "" {
		val := strings.TrimSpace(*raw)
		if id, err := uuid.Parse(val); err == nil {
			if g, gerr := s.pool.Queries.GetGlossaryGroup(ctx, pgUUID(id)); gerr == nil {
				return g.ID, nil
			}
			return pgtype.UUID{}, pgx.ErrNoRows
		}
		if g, gerr := s.pool.Queries.GetGlossaryGroupBySlug(ctx, strings.ToLower(val)); gerr == nil {
			return g.ID, nil
		}
		return pgtype.UUID{}, pgx.ErrNoRows
	}
	if g, err := s.pool.Queries.GetGlossaryGroupBySlug(ctx, "general"); err == nil {
		return g.ID, nil
	}
	return pgtype.UUID{}, nil
}

// ---------- Glossary Groups ----------

func (s *Server) handleGlossaryGroupList(w http.ResponseWriter, r *http.Request) {
	_, _, ok := s.requireDomainScope(w, r, "glossary:read", "metadata:read")
	if !ok {
		return
	}
	rows, err := s.pool.Queries.ListGlossaryGroups(r.Context())
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to list glossary groups")
		return
	}
	out := make([]glossaryGroupDTO, 0, len(rows))
	for _, g := range rows {
		out = append(out, glossaryGroupDTO{
			ID:          uuid.UUID(g.ID.Bytes).String(),
			Slug:        g.Slug,
			Name:        g.Name,
			Description: g.Description,
			ColorKey:    g.ColorKey,
			IsSystem:    g.IsSystem,
			SortOrder:   int(g.SortOrder),
			TermCount:   int(g.TermCount),
			UsageCount:  int(g.UsageCount),
			CreatedAt:   g.CreatedAt.Time.UTC().Format(time.RFC3339),
			UpdatedAt:   g.UpdatedAt.Time.UTC().Format(time.RFC3339),
		})
	}
	WriteJSON(w, http.StatusOK, map[string]any{"groups": out})
}

type glossaryGroupCreateReq struct {
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	Description string `json:"description"`
	ColorKey    string `json:"color_key"`
	SortOrder   int    `json:"sort_order"`
}

func (s *Server) handleGlossaryGroupCreate(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireGlossaryGroupWrite(w, r)
	if !ok {
		return
	}
	var req glossaryGroupCreateReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid JSON body")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Slug = strings.ToLower(strings.TrimSpace(req.Slug))
	if req.Slug == "" && req.Name != "" {
		req.Slug = slugify(req.Name)
	}
	if req.Name == "" {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "name is required", ErrorDetail{Path: "/name", Message: "required"})
		return
	}
	if req.Slug == "" || !domainSlugRe.MatchString(req.Slug) {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "slug must match ^[a-z0-9][a-z0-9_-]*$", ErrorDetail{Path: "/slug", Message: "invalid slug"})
		return
	}
	colorKey := strings.ToLower(strings.TrimSpace(req.ColorKey))
	if colorKey == "" {
		colorKey = "blue"
	}
	if !allowedTagColors[colorKey] {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Unsupported color_key")
		return
	}
	sortOrder := req.SortOrder
	if sortOrder == 0 {
		sortOrder = 100
	}
	ctx := r.Context()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to start transaction")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := sqlcdb.New(tx)
	if _, err := q.GetGlossaryGroupBySlug(ctx, req.Slug); err == nil {
		WriteError(w, r, http.StatusConflict, "conflict", "Glossary group slug already exists")
		return
	}
	created, err := q.CreateGlossaryGroup(ctx, sqlcdb.CreateGlossaryGroupParams{
		Slug:        req.Slug,
		Name:        req.Name,
		Description: strings.TrimSpace(req.Description),
		ColorKey:    colorKey,
		SortOrder:   int32(sortOrder),
		CreatedBy:   pgUUID(user.ID),
	})
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to create glossary group")
		return
	}
	_ = recordAuditQ(ctx, q, AuditEntry{
		Actor:        user,
		Action:       "glossary_group.created",
		ResourceType: "glossary_group",
		ResourceID:   uuidString(created.ID),
		After:        map[string]any{"slug": req.Slug, "name": req.Name},
		Metadata:     map[string]any{"slug": req.Slug},
	})
	if err := tx.Commit(ctx); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit")
		return
	}
	WriteJSON(w, http.StatusCreated, glossaryGroupDTO{
		ID:          uuid.UUID(created.ID.Bytes).String(),
		Slug:        created.Slug,
		Name:        created.Name,
		Description: created.Description,
		ColorKey:    created.ColorKey,
		IsSystem:    created.IsSystem,
		SortOrder:   int(created.SortOrder),
		TermCount:   0,
		UsageCount:  0,
		CreatedAt:   created.CreatedAt.Time.UTC().Format(time.RFC3339),
		UpdatedAt:   created.UpdatedAt.Time.UTC().Format(time.RFC3339),
	})
}

type glossaryGroupPatchReq struct {
	Name        *string `json:"name"`
	Description *string `json:"description"`
	ColorKey    *string `json:"color_key"`
	SortOrder   *int    `json:"sort_order"`
}

func (s *Server) handleGlossaryGroupPatch(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireGlossaryGroupWrite(w, r)
	if !ok {
		return
	}
	groupID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid glossary group id")
		return
	}
	var req glossaryGroupPatchReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid JSON body")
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
	cur, err := q.GetGlossaryGroup(ctx, pgUUID(groupID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Glossary group not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load glossary group")
		return
	}
	name := cur.Name
	if req.Name != nil {
		name = strings.TrimSpace(*req.Name)
		if name == "" {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "name must not be empty")
			return
		}
	}
	desc := cur.Description
	if req.Description != nil {
		desc = strings.TrimSpace(*req.Description)
	}
	colorKey := cur.ColorKey
	if req.ColorKey != nil {
		colorKey = strings.ToLower(strings.TrimSpace(*req.ColorKey))
		if !allowedTagColors[colorKey] {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Unsupported color_key")
			return
		}
	}
	sortOrder := cur.SortOrder
	if req.SortOrder != nil {
		sortOrder = int32(*req.SortOrder)
	}
	updated, err := q.UpdateGlossaryGroup(ctx, sqlcdb.UpdateGlossaryGroupParams{
		Name: name, Description: desc, ColorKey: colorKey, SortOrder: sortOrder, ID: cur.ID,
	})
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to update glossary group")
		return
	}
	_ = recordAuditQ(ctx, q, AuditEntry{
		Actor:        user,
		Action:       "glossary_group.updated",
		ResourceType: "glossary_group",
		ResourceID:   groupID.String(),
		Before:       map[string]any{"slug": cur.Slug, "name": cur.Name, "description": cur.Description},
		After:        map[string]any{"slug": cur.Slug, "name": name, "description": desc},
		Metadata:     map[string]any{"slug": cur.Slug},
	})
	if err := tx.Commit(ctx); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit")
		return
	}
	WriteJSON(w, http.StatusOK, glossaryGroupDTO{
		ID:          uuid.UUID(updated.ID.Bytes).String(),
		Slug:        updated.Slug,
		Name:        updated.Name,
		Description: updated.Description,
		ColorKey:    updated.ColorKey,
		IsSystem:    updated.IsSystem,
		SortOrder:   int(updated.SortOrder),
		CreatedAt:   updated.CreatedAt.Time.UTC().Format(time.RFC3339),
		UpdatedAt:   updated.UpdatedAt.Time.UTC().Format(time.RFC3339),
	})
}

func (s *Server) handleGlossaryGroupDelete(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireGlossaryGroupWrite(w, r)
	if !ok {
		return
	}
	groupID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid glossary group id")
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
	cur, err := q.GetGlossaryGroup(ctx, pgUUID(groupID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Glossary group not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load glossary group")
		return
	}
	if cur.IsSystem {
		WriteError(w, r, http.StatusConflict, "conflict", "System glossary groups cannot be deleted")
		return
	}
	if _, err := q.DeleteGlossaryGroup(ctx, pgUUID(groupID)); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to delete glossary group")
		return
	}
	_ = recordAuditQ(ctx, q, AuditEntry{
		Actor:        user,
		Action:       "glossary_group.deleted",
		ResourceType: "glossary_group",
		ResourceID:   groupID.String(),
		Before:       map[string]any{"slug": cur.Slug, "name": cur.Name},
		Metadata:     map[string]any{"slug": cur.Slug},
	})
	if err := tx.Commit(ctx); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit")
		return
	}
	w.WriteHeader(http.StatusNoContent)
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
		IncludeAll:  scope.includeAll,
		DomainIds:   scope.domainIDs,
		Q:           textOrNull(q.Get("q")),
		DomainSlug:  textOrNull(q.Get("domain")),
		Status:      textOrNull(q.Get("status")),
		GroupFilter: textOrNull(q.Get("group")),
		Lim:         int32(lim),
		Off:         int32(off),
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
			IncludeAll: p.IncludeAll, DomainIds: p.DomainIds, Q: p.Q, DomainSlug: p.DomainSlug, Status: p.Status, GroupFilter: p.GroupFilter,
		})
		if cerr != nil {
			return nil, 0, cerr
		}
		out := make([]glossaryTermDTO, 0, len(rows))
		for _, r := range rows {
			out = append(out, glossaryTermDTO{
				ID: uuid.UUID(r.ID.Bytes).String(), Slug: r.Slug, Name: r.Name, Definition: r.Definition,
				Synonyms: nonNilStrings(r.Synonyms), DomainID: uuid.UUID(r.DomainID.Bytes).String(),
				DomainSlug: r.DomainSlug, DomainName: r.DomainName,
				GroupID: uuidPtrFromPg(r.GroupID), GroupSlug: nullableText(r.GroupSlug),
				GroupName: nullableText(r.GroupName), GroupColorKey: nullableText(r.GroupColorKey),
				Status: r.Status,
				OwnerUserID: uuidPtrFromPg(r.OwnerUserID), OwnerName: nullableText(r.OwnerName),
				StewardUserID: uuidPtrFromPg(r.StewardUserID), StewardName: nullableText(r.StewardName),
				UsageCount: int(r.UsageCount),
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
		IncludeAll: p.IncludeAll, DomainIds: p.DomainIds, Q: p.Q, DomainSlug: p.DomainSlug, Status: p.Status, GroupFilter: p.GroupFilter,
	})
	if err != nil {
		return nil, 0, err
	}
	out := make([]glossaryTermDTO, 0, len(ilikeRows))
	for _, r := range ilikeRows {
		out = append(out, glossaryTermDTO{
			ID: uuid.UUID(r.ID.Bytes).String(), Slug: r.Slug, Name: r.Name, Definition: r.Definition,
			Synonyms: nonNilStrings(r.Synonyms), DomainID: uuid.UUID(r.DomainID.Bytes).String(),
			DomainSlug: r.DomainSlug, DomainName: r.DomainName,
			GroupID: uuidPtrFromPg(r.GroupID), GroupSlug: nullableText(r.GroupSlug),
			GroupName: nullableText(r.GroupName), GroupColorKey: nullableText(r.GroupColorKey),
			Status: r.Status,
			OwnerUserID: uuidPtrFromPg(r.OwnerUserID), OwnerName: nullableText(r.OwnerName),
			StewardUserID: uuidPtrFromPg(r.StewardUserID), StewardName: nullableText(r.StewardName),
			UsageCount: int(r.UsageCount),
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
		"term":              toGlossaryDTO(term, len(linksOut)),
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
	GroupID       *string  `json:"group_id"`
	Status        string   `json:"status"`
	Direct        bool     `json:"direct"`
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
	if !s.canInDomain(user, "metadata:write", domID) && !authzCanAny(user, &domID, "glossary:manage", "admin:manage") {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Missing metadata:write in target domain")
		return
	}
	if _, err := s.pool.Queries.GetGlossaryTermBySlug(r.Context(), req.Slug); err == nil {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Slug already exists", ErrorDetail{Path: "/slug", Message: "slug must be unique"})
		return
	}

	groupPg, err := s.resolveGlossaryGroupID(r.Context(), req.GroupID)
	if err != nil {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Unknown glossary group", ErrorDetail{Path: "/group_id", Message: "unknown glossary group"})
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

	if req.Direct {
		initialStatus := strings.ToLower(strings.TrimSpace(req.Status))
		if initialStatus == "" {
			initialStatus = "approved"
		}
		if initialStatus != "approved" && initialStatus != "draft" && initialStatus != "deprecated" {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "status must be approved, draft, or deprecated")
			return
		}
		term, err := q.CreateGlossaryTerm(ctx, sqlcdb.CreateGlossaryTermParams{
			Slug:          req.Slug,
			Name:          req.Name,
			Definition:    req.Definition,
			Synonyms:      nonNilStrings(req.Synonyms),
			DomainID:      dom,
			GroupID:       groupPg,
			Status:        initialStatus,
			OwnerUserID:   ownerPg,
			StewardUserID: stewardPg,
			CreatedBy:     pgUUID(user.ID),
		})
		if err != nil {
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to create term")
			return
		}
		_ = recordAuditQ(ctx, q, AuditEntry{
			Actor:        user,
			Action:       "glossary.created.direct",
			ResourceType: "glossary_term",
			ResourceID:   uuid.UUID(term.ID.Bytes).String(),
			After:        map[string]any{"slug": term.Slug, "name": term.Name, "status": initialStatus},
			Metadata:     map[string]any{"slug": term.Slug, "status": initialStatus},
		})
		if err := tx.Commit(ctx); err != nil {
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit")
			return
		}
		s.enqueueEmbedAsync(ctx, jobs.EmbedEntityGlossary, []string{uuid.UUID(term.ID.Bytes).String()}, false)
		full, _ := s.pool.Queries.GetGlossaryTerm(ctx, term.ID)
		WriteJSON(w, http.StatusCreated, map[string]any{
			"term_id": uuid.UUID(term.ID.Bytes).String(),
			"status":  initialStatus,
			"term":    toGlossaryDTO(full, 0),
		})
		return
	}

	term, err := q.CreateGlossaryTerm(ctx, sqlcdb.CreateGlossaryTermParams{
		Slug:          req.Slug,
		Name:          req.Name,
		Definition:    req.Definition,
		Synonyms:      nonNilStrings(req.Synonyms),
		DomainID:      dom,
		GroupID:       groupPg,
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
		"group_id":      uuidPtrFromPg(groupPg),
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
	_ = recordAuditQ(ctx, q, AuditEntry{
		Actor:        user,
		Action:       "glossary.create.requested",
		ResourceType: "glossary_term",
		ResourceID:   uuid.UUID(term.ID.Bytes).String(),
		After:        map[string]any{"slug": term.Slug, "name": term.Name},
		Metadata:     map[string]any{"slug": term.Slug, "request_id": uuid.UUID(reqRow.ID.Bytes).String()},
	})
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

type glossaryTermDirectPatchReq struct {
	Name          *string  `json:"name"`
	Definition    *string  `json:"definition"`
	Synonyms      []string `json:"synonyms"`
	Domain        *string  `json:"domain"`
	GroupID       *string  `json:"group_id"`
	Status        *string  `json:"status"`
	OwnerUserID   *string  `json:"owner_user_id"`
	StewardUserID *string  `json:"steward_user_id"`
}

func (s *Server) handleGlossaryTermPatch(w http.ResponseWriter, r *http.Request) {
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
	var req glossaryTermDirectPatchReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid JSON body")
		return
	}
	ctx := r.Context()
	cur, err := s.pool.Queries.GetGlossaryTerm(ctx, pgUUID(termID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Term not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load term")
		return
	}
	domUUID := uuid.UUID(cur.DomainID.Bytes)
	if !s.canInDomain(user, "metadata:write", domUUID) && !authzCanAny(user, &domUUID, "glossary:manage", "admin:manage") {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Missing metadata:write in term domain")
		return
	}

	name := cur.Name
	if req.Name != nil {
		name = strings.TrimSpace(*req.Name)
		if name == "" {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "name must not be empty")
			return
		}
	}
	def := cur.Definition
	if req.Definition != nil {
		def = strings.TrimSpace(*req.Definition)
		if def == "" {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "definition must not be empty")
			return
		}
	}
	synonyms := nonNilStrings(cur.Synonyms)
	if req.Synonyms != nil {
		synonyms = nonNilStrings(req.Synonyms)
	}
	domPg := cur.DomainID
	if req.Domain != nil && strings.TrimSpace(*req.Domain) != "" {
		nextDom, derr := s.domainBySlug(ctx, strings.ToLower(strings.TrimSpace(*req.Domain)))
		if derr != nil {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Unknown domain")
			return
		}
		nextDomUUID := uuid.UUID(nextDom.Bytes)
		if !s.canInDomain(user, "metadata:write", nextDomUUID) && !authzCanAny(user, &nextDomUUID, "glossary:manage", "admin:manage") {
			WriteError(w, r, http.StatusForbidden, "forbidden", "Missing metadata:write in target domain")
			return
		}
		domPg = nextDom
	}
	groupPg := cur.GroupID
	if req.GroupID != nil {
		if strings.TrimSpace(*req.GroupID) == "" {
			groupPg = pgtype.UUID{}
		} else {
			resolved, gerr := s.resolveGlossaryGroupID(ctx, req.GroupID)
			if gerr != nil {
				WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Unknown glossary group")
				return
			}
			groupPg = resolved
		}
	}
	status := cur.Status
	if req.Status != nil && strings.TrimSpace(*req.Status) != "" {
		st := strings.ToLower(strings.TrimSpace(*req.Status))
		if st != "approved" && st != "draft" && st != "deprecated" && st != "pending_approval" {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Invalid status")
			return
		}
		status = st
	}
	ownerPg := cur.OwnerUserID
	if req.OwnerUserID != nil {
		if ownerPg, err = pgFromUUIDPtr(req.OwnerUserID); err != nil {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Invalid owner_user_id")
			return
		}
	}
	stewardPg := cur.StewardUserID
	if req.StewardUserID != nil {
		if stewardPg, err = pgFromUUIDPtr(req.StewardUserID); err != nil {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Invalid steward_user_id")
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
	if _, err := q.UpdateGlossaryTermDirect(ctx, sqlcdb.UpdateGlossaryTermDirectParams{
		Name:          name,
		Definition:    def,
		Synonyms:      synonyms,
		DomainID:      domPg,
		GroupID:       groupPg,
		Status:        status,
		OwnerUserID:   ownerPg,
		StewardUserID: stewardPg,
		ID:            pgUUID(termID),
	}); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to update term")
		return
	}
	_ = recordAuditQ(ctx, q, AuditEntry{
		Actor:        user,
		Action:       "glossary.updated.direct",
		ResourceType: "glossary_term",
		ResourceID:   termID.String(),
		Before:       map[string]any{"slug": cur.Slug, "name": cur.Name, "definition": cur.Definition, "status": cur.Status},
		After:        map[string]any{"slug": cur.Slug, "name": name, "definition": def, "status": status},
		Metadata:     map[string]any{"slug": cur.Slug, "status": status},
	})
	if err := tx.Commit(ctx); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit")
		return
	}
	s.enqueueEmbedAsync(ctx, jobs.EmbedEntityGlossary, []string{termID.String()}, false)
	updated, _ := s.pool.Queries.GetGlossaryTerm(ctx, pgUUID(termID))
	links, _ := s.pool.Queries.ListLinksForTerm(ctx, pgUUID(termID))
	WriteJSON(w, http.StatusOK, toGlossaryDTO(updated, len(links)))
}

func (s *Server) handleGlossaryTermDelete(w http.ResponseWriter, r *http.Request) {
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
	ctx := r.Context()
	cur, err := s.pool.Queries.GetGlossaryTerm(ctx, pgUUID(termID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Term not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load term")
		return
	}
	domUUID := uuid.UUID(cur.DomainID.Bytes)
	if !s.canInDomain(user, "metadata:write", domUUID) && !authzCanAny(user, &domUUID, "glossary:manage", "admin:manage") {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Missing metadata:write in term domain")
		return
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to start transaction")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := sqlcdb.New(tx)
	rows, err := q.DeleteGlossaryTerm(ctx, pgUUID(termID))
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to delete term")
		return
	}
	if rows == 0 {
		WriteError(w, r, http.StatusNotFound, "not_found", "Term not found")
		return
	}
	_ = recordAuditQ(ctx, q, AuditEntry{
		Actor:        user,
		Action:       "glossary.deleted",
		ResourceType: "glossary_term",
		ResourceID:   termID.String(),
		Before:       map[string]any{"slug": cur.Slug, "name": cur.Name, "status": cur.Status},
		Metadata:     map[string]any{"slug": cur.Slug},
	})
	if err := tx.Commit(ctx); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit")
		return
	}
	w.WriteHeader(http.StatusNoContent)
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
	_ = recordAuditQ(ctx, q, AuditEntry{
		Actor:        user,
		Action:       "glossary.update.requested",
		ResourceType: "glossary_term",
		ResourceID:   termID.String(),
		Metadata:     map[string]any{"request_id": uuid.UUID(reqRow.ID.Bytes).String()},
	})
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
	_ = recordAuditQ(ctx, q, AuditEntry{
		Actor:        user,
		Action:       "glossary.deprecate.requested",
		ResourceType: "glossary_term",
		ResourceID:   termID.String(),
		Metadata:     map[string]any{"request_id": uuid.UUID(reqRow.ID.Bytes).String()},
	})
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
	_ = recordAuditQ(ctx, q, AuditEntry{
		Actor:        user,
		Action:       "glossary.link.added",
		ResourceType: "glossary_term",
		ResourceID:   termID.String(),
		After:        map[string]any{"asset_id": assetID.String(), "column_name": col},
		Metadata:     map[string]any{"link_id": linkID.String(), "asset_id": assetID.String(), "column_name": col},
	})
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
	_ = recordAuditQ(ctx, s.pool.Queries, AuditEntry{
		Actor:        user,
		Action:       "glossary.link.removed",
		ResourceType: "glossary_term",
		ResourceID:   termID.String(),
		Metadata:     map[string]any{"link_id": linkID.String()},
	})
	w.WriteHeader(http.StatusNoContent)
}
