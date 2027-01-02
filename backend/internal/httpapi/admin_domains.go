package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"lensadata/backend/internal/auth"
	sqlcdb "lensadata/backend/internal/db"
)

var domainSlugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

func domainAdminDTO(row sqlcdb.ListDomainsAdminRow) map[string]any {
	return map[string]any{
		"id":                     uuidString(row.ID),
		"slug":                   row.Slug,
		"name":                   row.Name,
		"description":            row.Description,
		"is_active":              row.IsActive,
		"default_owner_user_id":  uuidPtrFromPg(row.DefaultOwnerUserID),
		"default_owner_name":     nullableText(row.DefaultOwnerName),
		"default_steward_user_id": uuidPtrFromPg(row.DefaultStewardUserID),
		"default_steward_name":   nullableText(row.DefaultStewardName),
		"assets_count":           row.AssetsCount,
		"bindings_count":         row.BindingsCount,
		"created_at":             row.CreatedAt.Time.UTC().Format(time.RFC3339),
		"updated_at":             row.UpdatedAt.Time.UTC().Format(time.RFC3339),
	}
}

func (s *Server) handleAdminDomainsList(w http.ResponseWriter, r *http.Request) {
	rows, err := s.pool.Queries.ListDomainsAdmin(r.Context())
	if err != nil {
		s.logger.Error("admin_domains_list_failed", "error", err)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to list domains")
		return
	}
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, domainAdminDTO(row))
	}
	WriteJSON(w, http.StatusOK, map[string]any{"domains": out})
}

type domainCreateReq struct {
	Slug                 string  `json:"slug"`
	Name                 string  `json:"name"`
	Description          string  `json:"description"`
	DefaultOwnerUserID   *string `json:"default_owner_user_id"`
	DefaultStewardUserID *string `json:"default_steward_user_id"`
}

func validateOptionalUser(ctx context.Context, q *sqlcdb.Queries, id *string) (pgtype.UUID, error) {
	if id == nil || strings.TrimSpace(*id) == "" {
		return pgtype.UUID{}, nil
	}
	uid, err := uuid.Parse(*id)
	if err != nil {
		return pgtype.UUID{}, errors.New("invalid user id")
	}
	exists, err := q.UserExists(ctx, pgUUID(uid))
	if err != nil || !exists {
		return pgtype.UUID{}, errors.New("user not found")
	}
	return pgUUID(uid), nil
}

func (s *Server) handleAdminDomainCreate(w http.ResponseWriter, r *http.Request) {
	user, _ := auth.UserFromContext(r.Context())
	var req domainCreateReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid JSON body")
		return
	}
	req.Slug = strings.ToLower(strings.TrimSpace(req.Slug))
	req.Name = strings.TrimSpace(req.Name)
	if req.Slug == "" || !domainSlugRe.MatchString(req.Slug) {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "slug must match ^[a-z0-9][a-z0-9_-]*$",
			ErrorDetail{Path: "/slug", Message: "invalid slug"})
		return
	}
	if req.Name == "" {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "name is required", ErrorDetail{Path: "/name", Message: "required"})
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
	if _, err := q.GetDomainBySlug(ctx, req.Slug); err == nil {
		WriteError(w, r, http.StatusConflict, "conflict", "Domain slug already exists")
		return
	}
	ownerPg, err := validateOptionalUser(ctx, q, req.DefaultOwnerUserID)
	if err != nil {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Invalid default_owner_user_id: "+err.Error())
		return
	}
	stewardPg, err := validateOptionalUser(ctx, q, req.DefaultStewardUserID)
	if err != nil {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Invalid default_steward_user_id: "+err.Error())
		return
	}
	id, err := q.CreateDomain(ctx, sqlcdb.CreateDomainParams{
		Slug: req.Slug, Name: req.Name, Description: strings.TrimSpace(req.Description),
		DefaultOwnerUserID: ownerPg, DefaultStewardUserID: stewardPg,
	})
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to create domain")
		return
	}
	_ = recordAuditQ(ctx, q, AuditEntry{
		Actor:        user,
		Action:       "domain.created",
		ResourceType: "domain",
		ResourceID:   uuidString(id),
		After:        map[string]any{"slug": req.Slug, "name": req.Name},
		Metadata:     map[string]any{"slug": req.Slug, "name": req.Name},
	})
	if err := tx.Commit(ctx); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit")
		return
	}
	row, _ := s.pool.Queries.GetDomainAdmin(ctx, id)
	WriteJSON(w, http.StatusCreated, map[string]any{
		"id": uuidString(id), "slug": row.Slug, "name": row.Name,
		"default_owner_user_id": uuidPtrFromPg(row.DefaultOwnerUserID),
		"default_steward_user_id": uuidPtrFromPg(row.DefaultStewardUserID),
		"is_active": row.IsActive,
	})
}

type domainPatchReq struct {
	Name                 *string `json:"name"`
	Description          *string `json:"description"`
	DefaultOwnerUserID   *string `json:"default_owner_user_id"`
	DefaultStewardUserID *string `json:"default_steward_user_id"`
	IsActive             *bool   `json:"is_active"`
	ClearOwner           *bool   `json:"clear_owner"`
	ClearSteward         *bool   `json:"clear_steward"`
}

func (s *Server) handleAdminDomainPatch(w http.ResponseWriter, r *http.Request) {
	user, _ := auth.UserFromContext(r.Context())
	domainID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid domain id")
		return
	}
	var req domainPatchReq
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
	cur, err := q.GetDomainAdmin(ctx, pgUUID(domainID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Domain not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load domain")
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
	owner := cur.DefaultOwnerUserID
	if req.ClearOwner != nil && *req.ClearOwner {
		owner = pgtype.UUID{}
	} else if req.DefaultOwnerUserID != nil {
		owner, err = validateOptionalUser(ctx, q, req.DefaultOwnerUserID)
		if err != nil {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Invalid default_owner_user_id: "+err.Error())
			return
		}
	}
	steward := cur.DefaultStewardUserID
	if req.ClearSteward != nil && *req.ClearSteward {
		steward = pgtype.UUID{}
	} else if req.DefaultStewardUserID != nil {
		steward, err = validateOptionalUser(ctx, q, req.DefaultStewardUserID)
		if err != nil {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Invalid default_steward_user_id: "+err.Error())
			return
		}
	}
	active := cur.IsActive
	if req.IsActive != nil {
		if !*req.IsActive && cur.Slug == "default" {
			WriteError(w, r, http.StatusConflict, "conflict", "The default domain cannot be deactivated")
			return
		}
		active = *req.IsActive
	}
	if _, err := q.UpdateDomain(ctx, sqlcdb.UpdateDomainParams{
		Name: name, Description: desc, DefaultOwnerUserID: owner, DefaultStewardUserID: steward,
		IsActive: active, ID: pgUUID(domainID),
	}); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to update domain")
		return
	}
	_ = recordAuditQ(ctx, q, AuditEntry{
		Actor:        user,
		Action:       "domain.updated",
		ResourceType: "domain",
		ResourceID:   domainID.String(),
		Before:       map[string]any{"slug": cur.Slug, "name": cur.Name, "description": cur.Description, "is_active": cur.IsActive},
		After:        map[string]any{"slug": cur.Slug, "name": name, "description": desc, "is_active": active},
		Metadata:     map[string]any{"slug": cur.Slug, "is_active": active},
	})
	if err := tx.Commit(ctx); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit")
		return
	}
	row, _ := s.pool.Queries.GetDomainAdmin(ctx, pgUUID(domainID))
	WriteJSON(w, http.StatusOK, domainAdminDTO(sqlcdb.ListDomainsAdminRow(row)))
}

func (s *Server) handleAdminDomainDelete(w http.ResponseWriter, r *http.Request) {
	user, _ := auth.UserFromContext(r.Context())
	domainID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid domain id")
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
	cur, err := q.GetDomainAdmin(ctx, pgUUID(domainID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Domain not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load domain")
		return
	}
	if cur.Slug == "default" {
		WriteError(w, r, http.StatusConflict, "conflict", "The default domain cannot be deleted")
		return
	}
	refs, err := q.CountDomainReferences(ctx, pgUUID(domainID))
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to check domain references")
		return
	}
	if refs.AssetsCount+refs.TermsCount+refs.ApprovalsCount+refs.BindingsCount > 0 {
		WriteError(w, r, http.StatusConflict, "conflict", "Domain is still in use by assets, glossary terms, approval requests, or role bindings")
		return
	}
	rows, err := q.DeleteDomain(ctx, pgUUID(domainID))
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to delete domain")
		return
	}
	if rows == 0 {
		WriteError(w, r, http.StatusNotFound, "not_found", "Domain not found")
		return
	}
	_ = recordAuditQ(ctx, q, AuditEntry{
		Actor:        user,
		Action:       "domain.deleted",
		ResourceType: "domain",
		ResourceID:   domainID.String(),
		Before:       map[string]any{"slug": cur.Slug, "name": cur.Name, "is_active": cur.IsActive},
		Metadata:     map[string]any{"slug": cur.Slug},
	})
	if err := tx.Commit(ctx); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- Role bindings ---

type bindingCreateReq struct {
	RoleName string  `json:"role_name"`
	DomainID *string `json:"domain_id"`
}

func (s *Server) handleAdminBindingCreate(w http.ResponseWriter, r *http.Request) {
	user, _ := auth.UserFromContext(r.Context())
	userID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid user id")
		return
	}
	var req bindingCreateReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid JSON body")
		return
	}
	req.RoleName = strings.ToLower(strings.TrimSpace(req.RoleName))
	ctx := r.Context()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to start transaction")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := sqlcdb.New(tx)
	exists, err := q.UserExists(ctx, pgUUID(userID))
	if err != nil || !exists {
		WriteError(w, r, http.StatusNotFound, "not_found", "User not found")
		return
	}
	role, err := q.GetRoleByName(ctx, req.RoleName)
	if err != nil {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Unknown role: "+req.RoleName)
		return
	}
	if !ensureCanAssignRole(ctx, tx, user, role.Name, role.ID) {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Cannot assign role with privileges exceeding your own: "+role.Name)
		return
	}
	var domPg pgtype.UUID
	if req.DomainID != nil && strings.TrimSpace(*req.DomainID) != "" {
		did, derr := uuid.Parse(*req.DomainID)
		if derr != nil {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Invalid domain_id")
			return
		}
		active, aerr := q.DomainExistsActive(ctx, pgUUID(did))
		if aerr != nil || !active {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "Unknown or inactive domain_id")
			return
		}
		domPg = pgUUID(did)
	}
	dup, err := q.BindingExists(ctx, sqlcdb.BindingExistsParams{UserID: pgUUID(userID), RoleID: role.ID, DomainID: domPg})
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to check binding")
		return
	}
	if dup {
		WriteError(w, r, http.StatusConflict, "conflict", "User already has this role binding for the selected scope")
		return
	}
	row, err := q.InsertRoleBinding(ctx, sqlcdb.InsertRoleBindingParams{UserID: pgUUID(userID), RoleID: role.ID, DomainID: domPg})
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to create binding")
		return
	}
	_ = recordAuditQ(ctx, q, AuditEntry{
		Actor:        user,
		Action:       "role_binding.created",
		ResourceType: "user_role_binding",
		ResourceID:   uuidString(row.ID),
		After: map[string]any{
			"user_id": userID.String(), "role_name": role.Name, "domain_id": uuidPtrFromPg(domPg),
		},
		Metadata: map[string]any{
			"user_id": userID.String(), "role_name": role.Name, "domain_id": uuidPtrFromPg(domPg),
		},
	})
	if err := tx.Commit(ctx); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit")
		return
	}
	WriteJSON(w, http.StatusCreated, map[string]any{
		"id": uuidString(row.ID), "user_id": userID.String(), "role": role.Name,
		"domain_id": uuidPtrFromPg(domPg),
	})
}

func (s *Server) handleAdminBindingDelete(w http.ResponseWriter, r *http.Request) {
	user, _ := auth.UserFromContext(r.Context())
	bindingID, err := uuid.Parse(chi.URLParam(r, "binding_id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid binding id")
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
	b, err := q.GetRoleBinding(ctx, pgUUID(bindingID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Binding not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load binding")
		return
	}
	isAdmin, err := q.IsGlobalAdminBinding(ctx, pgUUID(bindingID))
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to check binding")
		return
	}
	if isAdmin {
		count, cerr := q.CountGlobalAdminBindings(ctx)
		if cerr != nil {
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to count admin bindings")
			return
		}
		if count <= 1 {
			WriteError(w, r, http.StatusConflict, "conflict", "Cannot remove the last global admin binding (anti-lockout guard)")
			return
		}
	}
	rows, err := q.DeleteRoleBinding(ctx, pgUUID(bindingID))
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to delete binding")
		return
	}
	if rows == 0 {
		WriteError(w, r, http.StatusNotFound, "not_found", "Binding not found")
		return
	}
	_ = recordAuditQ(ctx, q, AuditEntry{
		Actor:        user,
		Action:       "role_binding.deleted",
		ResourceType: "user_role_binding",
		ResourceID:   bindingID.String(),
		Before: map[string]any{
			"user_id": uuidString(b.UserID), "role_name": b.RoleName, "domain_slug": nullableText(b.DomainSlug),
		},
		Metadata: map[string]any{
			"user_id": uuidString(b.UserID), "role_name": b.RoleName, "domain_slug": nullableText(b.DomainSlug),
		},
	})
	if err := tx.Commit(ctx); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}