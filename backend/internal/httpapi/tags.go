package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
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

// tagItemDTO is the structured tag assignment shape attached to assets/columns.
type tagItemDTO struct {
	ID                  string  `json:"id"`
	TagID               string  `json:"tag_id"`
	FQN                 string  `json:"fqn"`
	Name                string  `json:"name"`
	Slug                string  `json:"slug"`
	GroupID             string  `json:"group_id"`
	GroupSlug           string  `json:"group_slug"`
	GroupName           string  `json:"group_name"`
	ColorKey            string  `json:"color_key"`
	MutuallyExclusive   bool    `json:"mutually_exclusive"`
	Source              string  `json:"source"`
	ColumnName          *string `json:"column_name,omitempty"`
	Description         string  `json:"description,omitempty"`
	PropagatedFromAssetID *string `json:"propagated_from_asset_id,omitempty"`
	PropagatedFromName  *string `json:"propagated_from_name,omitempty"`
}

func tagItemFromAssignment(row sqlcdb.ListTagAssignmentsForAssetRow) tagItemDTO {
	item := tagItemDTO{
		ID:                uuidString(row.ID),
		TagID:             uuidString(row.TagID),
		FQN:               row.Fqn,
		Name:              row.Name,
		Slug:              row.TagSlug,
		GroupID:           uuidString(row.GroupID),
		GroupSlug:         row.GroupSlug,
		GroupName:         row.GroupName,
		ColorKey:          row.ColorKey,
		MutuallyExclusive: row.MutuallyExclusive,
		Source:            row.Source,
		Description:       row.TagDescription,
	}
	if row.ColumnName.Valid && strings.TrimSpace(row.ColumnName.String) != "" {
		c := row.ColumnName.String
		item.ColumnName = &c
	}
	if row.PropagatedFromAssetID.Valid {
		id := uuidString(row.PropagatedFromAssetID)
		item.PropagatedFromAssetID = &id
	}
	if row.PropagatedFromName.Valid {
		n := row.PropagatedFromName.String
		item.PropagatedFromName = &n
	}
	return item
}

func tagDTOFromListRow(t sqlcdb.ListTagsRow) map[string]any {
	return map[string]any{
		"id":                 uuidString(t.ID),
		"group_id":           uuidString(t.GroupID),
		"group_slug":         t.GroupSlug,
		"group_name":         t.GroupName,
		"mutually_exclusive": t.MutuallyExclusive,
		"sort_order":         t.SortOrder,
		"slug":               t.Slug,
		"fqn":                t.Fqn,
		"name":               t.Name,
		"description":        t.Description,
		"color_key":          t.ColorKey,
		"source":             t.Source,
		"usage_count":        t.UsageCount,
		"created_at":         t.CreatedAt.Time.UTC().Format(time.RFC3339),
		"updated_at":         t.UpdatedAt.Time.UTC().Format(time.RFC3339),
	}
}

func tagGroupDTO(g sqlcdb.ListTagGroupsRow, tags []map[string]any) map[string]any {
	return map[string]any{
		"id":                 uuidString(g.ID),
		"slug":               g.Slug,
		"name":               g.Name,
		"description":        g.Description,
		"mutually_exclusive": g.MutuallyExclusive,
		"is_system":          g.IsSystem,
		"sort_order":         g.SortOrder,
		"tag_count":          g.TagCount,
		"usage_count":        g.UsageCount,
		"tags":               tags,
		"created_at":         g.CreatedAt.Time.UTC().Format(time.RFC3339),
		"updated_at":         g.UpdatedAt.Time.UTC().Format(time.RFC3339),
	}
}

func (s *Server) requireTagWrite(w http.ResponseWriter, r *http.Request) (*auth.DBUser, bool) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, "unauthenticated", "A valid session is required")
		return nil, false
	}
	if !authzCanAny(user, nil, "tags:manage", "metadata:write", "admin:manage") && !isGlobalAdmin(user) {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Missing required permission: tags:manage")
		return nil, false
	}
	return user, true
}

var allowedTagColors = map[string]bool{
	"green": true, "blue": true, "amber": true, "orange": true, "red": true,
	"purple": true, "sky": true, "slate": true, "teal": true, "violet": true, "rose": true,
}

// ---------- Tag Groups ----------

func (s *Server) handleListTagGroups(w http.ResponseWriter, r *http.Request) {
	_, _, ok := s.requireDomainScope(w, r, "tags:read", "metadata:read")
	if !ok {
		return
	}
	ctx := r.Context()
	groups, err := s.pool.Queries.ListTagGroups(ctx)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to list tag groups")
		return
	}
	tags, err := s.pool.Queries.ListTags(ctx, sqlcdb.ListTagsParams{})
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to list tags")
		return
	}
	byGroup := map[string][]map[string]any{}
	for _, t := range tags {
		byGroup[uuidString(t.GroupID)] = append(byGroup[uuidString(t.GroupID)], tagDTOFromListRow(t))
	}
	out := make([]map[string]any, 0, len(groups))
	for _, g := range groups {
		list := byGroup[uuidString(g.ID)]
		if list == nil {
			list = []map[string]any{}
		}
		out = append(out, tagGroupDTO(g, list))
	}
	WriteJSON(w, http.StatusOK, map[string]any{"groups": out})
}

type tagGroupCreateReq struct {
	Slug              string `json:"slug"`
	Name              string `json:"name"`
	Description       string `json:"description"`
	MutuallyExclusive bool   `json:"mutually_exclusive"`
	SortOrder         int    `json:"sort_order"`
}

func (s *Server) handleCreateTagGroup(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireTagWrite(w, r)
	if !ok {
		return
	}
	var req tagGroupCreateReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid JSON body")
		return
	}
	req.Slug = strings.ToLower(strings.TrimSpace(req.Slug))
	req.Name = strings.TrimSpace(req.Name)
	if req.Slug == "" && req.Name != "" {
		req.Slug = catalog.TagSlug(req.Name)
	}
	if req.Slug == "" || !domainSlugRe.MatchString(req.Slug) {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "slug must match ^[a-z0-9][a-z0-9_-]*$", ErrorDetail{Path: "/slug", Message: "invalid slug"})
		return
	}
	if req.Name == "" {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "name is required", ErrorDetail{Path: "/name", Message: "required"})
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
	if _, err := q.GetTagGroupBySlug(ctx, req.Slug); err == nil {
		WriteError(w, r, http.StatusConflict, "conflict", "Tag group slug already exists")
		return
	}
	created, err := q.CreateTagGroup(ctx, sqlcdb.CreateTagGroupParams{
		Slug: req.Slug, Name: req.Name, Description: strings.TrimSpace(req.Description),
		MutuallyExclusive: req.MutuallyExclusive, SortOrder: int32(sortOrder),
	})
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to create tag group")
		return
	}
	_ = recordAuditQ(ctx, q, AuditEntry{
		Actor:        user,
		Action:       "tag_group.created",
		ResourceType: "tag_group",
		ResourceID:   uuidString(created.ID),
		After:        map[string]any{"slug": req.Slug, "name": req.Name},
		Metadata:     map[string]any{"slug": req.Slug},
	})
	if err := tx.Commit(ctx); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit")
		return
	}
	row, _ := s.pool.Queries.GetTagGroupByID(ctx, created.ID)
	WriteJSON(w, http.StatusCreated, tagGroupDTO(sqlcdb.ListTagGroupsRow(row), []map[string]any{}))
}

type tagGroupPatchReq struct {
	Name              *string `json:"name"`
	Description       *string `json:"description"`
	MutuallyExclusive *bool   `json:"mutually_exclusive"`
	SortOrder         *int    `json:"sort_order"`
}

func (s *Server) handlePatchTagGroup(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireTagWrite(w, r)
	if !ok {
		return
	}
	groupID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid tag group id")
		return
	}
	var req tagGroupPatchReq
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
	cur, err := q.GetTagGroupByID(ctx, pgUUID(groupID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Tag group not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load tag group")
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
	exclusive := cur.MutuallyExclusive
	if req.MutuallyExclusive != nil {
		exclusive = *req.MutuallyExclusive
	}
	sortOrder := cur.SortOrder
	if req.SortOrder != nil {
		sortOrder = int32(*req.SortOrder)
	}
	if _, err := q.UpdateTagGroup(ctx, sqlcdb.UpdateTagGroupParams{
		Name: name, Description: desc, MutuallyExclusive: exclusive, SortOrder: sortOrder, ID: cur.ID,
	}); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to update tag group")
		return
	}
	_ = recordAuditQ(ctx, q, AuditEntry{
		Actor:        user,
		Action:       "tag_group.updated",
		ResourceType: "tag_group",
		ResourceID:   groupID.String(),
		Before:       map[string]any{"slug": cur.Slug, "name": cur.Name, "description": cur.Description, "mutually_exclusive": cur.MutuallyExclusive},
		After:        map[string]any{"slug": cur.Slug, "name": name, "description": desc, "mutually_exclusive": exclusive},
		Metadata:     map[string]any{"slug": cur.Slug},
	})
	if err := tx.Commit(ctx); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit")
		return
	}
	row, _ := s.pool.Queries.GetTagGroupByID(ctx, pgUUID(groupID))
	WriteJSON(w, http.StatusOK, tagGroupDTO(sqlcdb.ListTagGroupsRow(row), []map[string]any{}))
}

func (s *Server) handleDeleteTagGroup(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireTagWrite(w, r)
	if !ok {
		return
	}
	groupID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid tag group id")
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
	cur, err := q.GetTagGroupByID(ctx, pgUUID(groupID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Tag group not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load tag group")
		return
	}
	if cur.IsSystem {
		WriteError(w, r, http.StatusConflict, "conflict", "System tag groups cannot be deleted")
		return
	}
	if _, err := q.DeleteTagGroup(ctx, pgUUID(groupID)); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to delete tag group")
		return
	}
	_ = recordAuditQ(ctx, q, AuditEntry{
		Actor:        user,
		Action:       "tag_group.deleted",
		ResourceType: "tag_group",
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

// ---------- Tags ----------

func (s *Server) handleListTags(w http.ResponseWriter, r *http.Request) {
	_, _, ok := s.requireDomainScope(w, r, "tags:read", "metadata:read")
	if !ok {
		return
	}
	q := r.URL.Query()
	params := sqlcdb.ListTagsParams{}
	if v := strings.TrimSpace(q.Get("group_id")); v != "" {
		if id, err := uuid.Parse(v); err == nil {
			params.GroupID = pgUUID(id)
		}
	}
	if v := strings.ToLower(strings.TrimSpace(q.Get("group_slug"))); v != "" {
		params.GroupSlug = pgtype.Text{String: v, Valid: true}
	}
	if v := strings.TrimSpace(q.Get("q")); v != "" {
		params.Q = pgtype.Text{String: v, Valid: true}
	}
	rows, err := s.pool.Queries.ListTags(r.Context(), params)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to list tags")
		return
	}
	out := make([]map[string]any, 0, len(rows))
	for _, t := range rows {
		out = append(out, tagDTOFromListRow(t))
	}
	WriteJSON(w, http.StatusOK, map[string]any{"tags": out})
}

type tagCreateReq struct {
	GroupID     string `json:"group_id"`
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	Description string `json:"description"`
	ColorKey    string `json:"color_key"`
}

func (s *Server) handleCreateTag(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireTagWrite(w, r)
	if !ok {
		return
	}
	var req tagCreateReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid JSON body")
		return
	}
	groupID, err := uuid.Parse(strings.TrimSpace(req.GroupID))
	if err != nil {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "group_id is required", ErrorDetail{Path: "/group_id", Message: "required"})
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Slug = strings.ToLower(strings.TrimSpace(req.Slug))
	if req.Slug == "" && req.Name != "" {
		req.Slug = catalog.TagSlug(req.Name)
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
		colorKey = "slate"
	}
	if !allowedTagColors[colorKey] {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Unsupported color_key")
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
	group, err := q.GetTagGroupByID(ctx, pgUUID(groupID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Unknown tag group")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load tag group")
		return
	}
	fqn := group.Slug + "." + req.Slug
	if _, err := q.GetTagByFqn(ctx, fqn); err == nil {
		WriteError(w, r, http.StatusConflict, "conflict", "Tag fqn already exists: "+fqn)
		return
	}
	created, err := q.CreateTag(ctx, sqlcdb.CreateTagParams{
		GroupID: group.ID, Slug: req.Slug, Fqn: fqn, Name: req.Name,
		Description: strings.TrimSpace(req.Description), ColorKey: colorKey, Source: "manual",
	})
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to create tag")
		return
	}
	_ = recordAuditQ(ctx, q, AuditEntry{
		Actor:        user,
		Action:       "tag.created",
		ResourceType: "tag",
		ResourceID:   uuidString(created.ID),
		After:        map[string]any{"fqn": fqn, "group_slug": group.Slug, "name": req.Name},
		Metadata:     map[string]any{"fqn": fqn, "group_slug": group.Slug},
	})
	if err := tx.Commit(ctx); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit")
		return
	}
	s.enqueueEmbedAsync(ctx, jobs.EmbedEntityTags, []string{uuidString(created.ID)}, false)
	tag, _ := s.pool.Queries.GetTagByID(ctx, created.ID)
	WriteJSON(w, http.StatusCreated, map[string]any{
		"id": uuidString(tag.ID), "group_id": uuidString(tag.GroupID), "group_slug": tag.GroupSlug, "group_name": tag.GroupName,
		"mutually_exclusive": tag.MutuallyExclusive, "slug": tag.Slug, "fqn": tag.Fqn, "name": tag.Name,
		"description": tag.Description, "color_key": tag.ColorKey, "source": tag.Source, "usage_count": 0,
	})
}

type tagPatchReq struct {
	Name        *string `json:"name"`
	Description *string `json:"description"`
	ColorKey    *string `json:"color_key"`
}

func (s *Server) handlePatchTag(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireTagWrite(w, r)
	if !ok {
		return
	}
	tagID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid tag id")
		return
	}
	var req tagPatchReq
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
	cur, err := q.GetTagByID(ctx, pgUUID(tagID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Tag not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load tag")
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
	if _, err := q.UpdateTag(ctx, sqlcdb.UpdateTagParams{Name: name, Description: desc, ColorKey: colorKey, ID: cur.ID}); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to update tag")
		return
	}
	_ = recordAuditQ(ctx, q, AuditEntry{
		Actor:        user,
		Action:       "tag.updated",
		ResourceType: "tag",
		ResourceID:   tagID.String(),
		Before:       map[string]any{"fqn": cur.Fqn, "name": cur.Name, "description": cur.Description, "color_key": cur.ColorKey},
		After:        map[string]any{"fqn": cur.Fqn, "name": name, "description": desc, "color_key": colorKey},
		Metadata:     map[string]any{"fqn": cur.Fqn},
	})
	if err := tx.Commit(ctx); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit")
		return
	}
	s.enqueueEmbedAsync(ctx, jobs.EmbedEntityTags, []string{tagID.String()}, false)
	tag, _ := s.pool.Queries.GetTagByID(ctx, pgUUID(tagID))
	usage, _ := s.pool.Queries.ListUsageByTag(ctx, tag.ID)
	WriteJSON(w, http.StatusOK, map[string]any{
		"id": uuidString(tag.ID), "group_id": uuidString(tag.GroupID), "group_slug": tag.GroupSlug, "group_name": tag.GroupName,
		"mutually_exclusive": tag.MutuallyExclusive, "slug": tag.Slug, "fqn": tag.Fqn, "name": tag.Name,
		"description": tag.Description, "color_key": tag.ColorKey, "source": tag.Source, "usage_count": usage,
	})
}

func (s *Server) handleDeleteTag(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireTagWrite(w, r)
	if !ok {
		return
	}
	tagID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid tag id")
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
	cur, err := q.GetTagByID(ctx, pgUUID(tagID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Tag not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load tag")
		return
	}
	rows, err := q.DeleteTag(ctx, pgUUID(tagID))
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to delete tag")
		return
	}
	if rows == 0 {
		WriteError(w, r, http.StatusNotFound, "not_found", "Tag not found")
		return
	}
	_ = recordAuditQ(ctx, q, AuditEntry{
		Actor:        user,
		Action:       "tag.deleted",
		ResourceType: "tag",
		ResourceID:   tagID.String(),
		Before:       map[string]any{"fqn": cur.Fqn, "name": cur.Name},
		Metadata:     map[string]any{"fqn": cur.Fqn},
	})
	if err := tx.Commit(ctx); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---------- Asset tag assignments ----------

type assetTagAssignReq struct {
	TagID          string  `json:"tag_id"`
	ColumnName     *string `json:"column_name"`
	ReplaceInGroup bool    `json:"replace_in_group"`
}

type activeTagConflict struct {
	TagID    string `json:"tag_id"`
	FQN      string `json:"fqn"`
	Name     string `json:"name"`
	GroupSlug string `json:"group_slug"`
	GroupName string `json:"group_name"`
	ColorKey string `json:"color_key"`
	Source   string `json:"source"`
}

func (s *Server) handleAssetTagAssign(w http.ResponseWriter, r *http.Request) {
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
	var req assetTagAssignReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid JSON body")
		return
	}
	tagID, err := uuid.Parse(strings.TrimSpace(req.TagID))
	if err != nil {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "tag_id is required", ErrorDetail{Path: "/tag_id", Message: "required"})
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

	asset, err := q.GetCatalogAsset(ctx, pgUUID(assetID))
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
	domUUID := uuid.UUID(asset.DomainID.Bytes)
	if !s.canInDomain(user, "metadata:write", domUUID) {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Missing metadata:write in asset domain")
		return
	}
	if !canEditAssetRole(user, domUUID) {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Your role cannot edit assets (allowed: admin, data_owner, data_steward, data_engineer, custodian)")
		return
	}
	tag, err := q.GetTagByID(ctx, pgUUID(tagID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Tag not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load tag")
		return
	}
	col := ""
	if req.ColumnName != nil {
		col = strings.TrimSpace(*req.ColumnName)
	}
	if col != "" {
		exists, cerr := q.ColumnExists(ctx, sqlcdb.ColumnExistsParams{AssetID: pgUUID(assetID), ColumnName: col})
		if cerr != nil || !exists {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Column does not exist on asset", ErrorDetail{Path: "/column_name", Message: "unknown column"})
			return
		}
	}

	// Mutually-exclusive enforcement.
	existing, err := q.ListTagAssignmentsInGroupForTarget(ctx, sqlcdb.ListTagAssignmentsInGroupForTargetParams{
		AssetID: pgUUID(assetID), ColumnName: col, GroupID: tag.GroupID,
	})
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to check existing tags")
		return
	}
	if tag.MutuallyExclusive {
		others := make([]sqlcdb.ListTagAssignmentsInGroupForTargetRow, 0)
		for _, e := range existing {
			if uuid.UUID(e.TagID.Bytes) != uuid.UUID(tag.ID.Bytes) {
				others = append(others, e)
			}
		}
		if len(others) > 0 && !req.ReplaceInGroup {
			active := make([]activeTagConflict, 0, len(others))
			for _, e := range others {
				active = append(active, activeTagConflict{
					TagID: uuidString(e.TagID), FQN: e.Fqn, Name: e.Name,
					GroupSlug: e.GroupSlug, GroupName: e.GroupName, ColorKey: e.ColorKey, Source: e.Source,
				})
			}
			WriteJSON(w, http.StatusConflict, map[string]any{
				"error": map[string]any{
					"code":        "mutually_exclusive_tag_conflict",
					"message":     "Tag group '" + tag.GroupName + "' is mutually exclusive; the target already has an active tag",
					"request_id":  RequestIDFromContext(ctx),
					"active_tags": active,
				},
			})
			return
		}
		if len(others) > 0 && req.ReplaceInGroup {
			for _, e := range others {
				if code, isLegacy := catalog.TagFqnToClassificationCode(e.Fqn); isLegacy {
					if cls, cerr := q.GetClassificationByCode(ctx, code); cerr == nil {
						if rerr := s.applyClassificationRemove(ctx, tx, q, pgUUID(assetID), col, cls); rerr != nil {
							WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to replace existing tag")
							return
						}
						_ = catalog.DeletePropagatedTagForClassification(ctx, q, pgUUID(assetID), col, code)
						continue
					}
				}
				_, _ = q.DeleteTagAssignmentByTarget(ctx, sqlcdb.DeleteTagAssignmentByTargetParams{
					AssetID: pgUUID(assetID), ColumnName: col, TagID: e.TagID,
				})
			}
		}
	}

	// Mirror legacy classification for sensitivity / pii tags; otherwise insert directly.
	if code, isLegacy := catalog.TagFqnToClassificationCode(tag.Fqn); isLegacy {
		if cls, cerr := q.GetClassificationByCode(ctx, code); cerr == nil {
			if aerr := s.applyClassificationAdd(ctx, tx, q, pgUUID(assetID), col, cls, user.ID); aerr != nil {
				WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to assign tag")
				return
			}
		} else {
			if _, ierr := q.InsertTagAssignment(ctx, sqlcdb.InsertTagAssignmentParams{
				AssetID: pgUUID(assetID), ColumnName: pgtype.Text{String: col, Valid: col != ""},
				TagID: tag.ID, Source: "manual", CreatedBy: pgUUID(user.ID),
			}); ierr != nil {
				WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to assign tag")
				return
			}
		}
	} else {
		if _, ierr := q.InsertTagAssignment(ctx, sqlcdb.InsertTagAssignmentParams{
			AssetID: pgUUID(assetID), ColumnName: pgtype.Text{String: col, Valid: col != ""},
			TagID: tag.ID, Source: "manual", CreatedBy: pgUUID(user.ID),
		}); ierr != nil {
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to assign tag")
			return
		}
	}
	_ = recordAuditQ(ctx, q, AuditEntry{
		Actor:        user,
		Action:       "tag.assigned",
		ResourceType: "catalog_asset",
		ResourceID:   assetID.String(),
		After:        map[string]any{"tag_fqn": tag.Fqn, "column_name": col},
		Metadata: map[string]any{
			"asset_id": assetID.String(), "tag_fqn": tag.Fqn, "tag_group": tag.GroupSlug, "column_name": col, "replace_in_group": req.ReplaceInGroup,
		},
	})
	if err := tx.Commit(ctx); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit")
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"asset_id": assetID.String(), "column_name": col, "tag": map[string]any{
			"id": uuidString(tag.ID), "fqn": tag.Fqn, "name": tag.Name, "slug": tag.Slug,
			"group_id": uuidString(tag.GroupID), "group_slug": tag.GroupSlug, "group_name": tag.GroupName,
			"color_key": tag.ColorKey, "mutually_exclusive": tag.MutuallyExclusive, "source": "manual",
		},
	})
}

func (s *Server) handleAssetTagUnassign(w http.ResponseWriter, r *http.Request) {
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
	tagID, err := uuid.Parse(chi.URLParam(r, "tag_id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid tag id")
		return
	}
	col := strings.TrimSpace(r.URL.Query().Get("column_name"))
	ctx := r.Context()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to start transaction")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := sqlcdb.New(tx)
	asset, err := q.GetCatalogAsset(ctx, pgUUID(assetID))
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
	domUUID := uuid.UUID(asset.DomainID.Bytes)
	if !s.canInDomain(user, "metadata:write", domUUID) {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Missing metadata:write in asset domain")
		return
	}
	if !canEditAssetRole(user, domUUID) {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Your role cannot edit assets (allowed: admin, data_owner, data_steward, data_engineer, custodian)")
		return
	}
	tag, err := q.GetTagByID(ctx, pgUUID(tagID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Tag not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load tag")
		return
	}
	if code, isLegacy := catalog.TagFqnToClassificationCode(tag.Fqn); isLegacy {
		if cls, cerr := q.GetClassificationByCode(ctx, code); cerr == nil {
			if rerr := s.applyClassificationRemove(ctx, tx, q, pgUUID(assetID), col, cls); rerr != nil {
				WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to remove tag")
				return
			}
			// Also remove any propagated assignment/classification for this target.
			_, _ = q.DeletePropagatedClassification(ctx, sqlcdb.DeletePropagatedClassificationParams{
				AssetID: pgUUID(assetID), ColumnName: col, ClassificationID: cls.ID,
			})
			_ = catalog.DeletePropagatedTagForClassification(ctx, q, pgUUID(assetID), col, code)
		}
	}
	_, _ = q.DeleteTagAssignmentByTarget(ctx, sqlcdb.DeleteTagAssignmentByTargetParams{
		AssetID: pgUUID(assetID), ColumnName: col, TagID: tag.ID,
	})
	_ = recordAuditQ(ctx, q, AuditEntry{
		Actor:        user,
		Action:       "tag.unassigned",
		ResourceType: "catalog_asset",
		ResourceID:   assetID.String(),
		Before:       map[string]any{"tag_fqn": tag.Fqn, "column_name": col},
		Metadata: map[string]any{
			"asset_id": assetID.String(), "tag_fqn": tag.Fqn, "column_name": col,
		},
	})
	if err := tx.Commit(ctx); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}