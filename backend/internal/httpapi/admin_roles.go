package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"lensadata/backend/internal/auth"
	sqlcdb "lensadata/backend/internal/db"
)

var roleNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{1,62}$`)

var builtInRoles = map[string]bool{
	"admin":         true,
	"viewer":        true,
	"custodian":     true,
	"data_steward":  true,
	"data_owner":    true,
	"data_engineer": true,
}

type adminRoleDTO struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Description  string   `json:"description"`
	IsSystem     bool     `json:"is_system"`
	IsDefault    bool     `json:"is_default"`
	BindingCount int64    `json:"binding_count"`
	Permissions  []string `json:"permissions"`
}

func (s *Server) handleAdminRoles(w http.ResponseWriter, r *http.Request) {
	rows, err := s.pool.Queries.ListRolesWithPermissionsAndCounts(r.Context())
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to list roles")
		return
	}
	out := make([]adminRoleDTO, 0, len(rows))
	for _, row := range rows {
		perms := row.Permissions
		if perms == nil {
			perms = []string{}
		}
		slices.Sort(perms)
		out = append(out, adminRoleDTO{
			ID:           uuid.UUID(row.ID.Bytes).String(),
			Name:         row.Name,
			Description:  row.Description,
			IsSystem:     builtInRoles[row.Name],
			IsDefault:    row.IsDefault,
			BindingCount: row.BindingCount,
			Permissions:  perms,
		})
	}
	WriteJSON(w, http.StatusOK, map[string]any{"roles": out})
}

type adminRoleCreateReq struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Permissions []string `json:"permissions"`
	IsDefault   *bool    `json:"is_default"`
}

func normalizePermCodes(in []string) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(in))
	for _, p := range in {
		c := strings.TrimSpace(p)
		if c == "" {
			continue
		}
		if _, ok := seen[c]; !ok {
			seen[c] = struct{}{}
			out = append(out, c)
		}
	}
	slices.Sort(out)
	return out
}

func (s *Server) handleAdminRoleCreate(w http.ResponseWriter, r *http.Request) {
	actor, _ := auth.UserFromContext(r.Context())
	var req adminRoleCreateReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid JSON body")
		return
	}
	name := strings.ToLower(strings.TrimSpace(req.Name))
	if !roleNameRe.MatchString(name) {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error",
			"Role name must be 2-63 lowercase letters, digits, underscores, or hyphens",
			ErrorDetail{Path: "/name", Message: "invalid role slug"})
		return
	}
	wantDefault := req.IsDefault != nil && *req.IsDefault
	perms := normalizePermCodes(req.Permissions)
	if !callerHasAllGlobalPermissions(actor, perms) {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Cannot create a role with permissions exceeding your own")
		return
	}
	if wantDefault && (name == "admin" || hasPrivilegedPermission(perms)) {
		WriteError(w, r, http.StatusConflict, "conflict", "A privileged role cannot be set as the default role for new users")
		return
	}

	ctx := r.Context()
	if len(perms) > 0 {
		found, err := s.pool.Queries.ListPermissionCodesByList(ctx, perms)
		if err != nil {
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to validate permissions")
			return
		}
		if len(found) != len(perms) {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error",
				"One or more permission codes do not exist",
				ErrorDetail{Path: "/permissions", Message: "unknown permission code"})
			return
		}
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to start transaction")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	qtx := s.pool.Queries.WithTx(tx)

	created, err := qtx.CreateRole(ctx, sqlcdb.CreateRoleParams{
		Name:        name,
		Description: strings.TrimSpace(req.Description),
	})
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "duplicate") || strings.Contains(strings.ToLower(err.Error()), "unique") {
			WriteError(w, r, http.StatusConflict, "conflict", "A role with this name already exists")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to create role")
		return
	}
	if len(perms) > 0 {
		if _, err := qtx.InsertRolePermissionsByCodes(ctx, sqlcdb.InsertRolePermissionsByCodesParams{
			RoleID: created.ID,
			Codes:  perms,
		}); err != nil {
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to attach role permissions")
			return
		}
	}
	if wantDefault {
		if err := qtx.ClearDefaultRoles(ctx); err != nil {
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to clear existing default role")
			return
		}
		if _, err := qtx.SetRoleDefault(ctx, sqlcdb.SetRoleDefaultParams{
			ID:        created.ID,
			IsDefault: true,
		}); err != nil {
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to set default role")
			return
		}
	}
	roleID := uuid.UUID(created.ID.Bytes).String()
	var actorID *uuid.UUID
	if actor != nil {
		actorID = &actor.ID
	}
	_ = recordAuditQ(ctx, qtx, AuditEntry{
		Actor:        actor,
		ActorID:      actorID,
		Action:       "role.created",
		ResourceType: "role",
		ResourceID:   roleID,
		After: map[string]any{
			"name":        name,
			"description": created.Description,
			"permissions": perms,
			"is_default":  wantDefault,
		},
		Metadata: map[string]any{
			"name":              name,
			"permissions_count": len(perms),
			"is_default":        wantDefault,
		},
	})
	if err := tx.Commit(ctx); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit role")
		return
	}

	WriteJSON(w, http.StatusCreated, adminRoleDTO{
		ID:           roleID,
		Name:         created.Name,
		Description:  created.Description,
		IsSystem:     builtInRoles[created.Name],
		IsDefault:    wantDefault,
		BindingCount: 0,
		Permissions:  perms,
	})
}

type adminRolePatchReq struct {
	Name        *string   `json:"name"`
	Description *string   `json:"description"`
	Permissions *[]string `json:"permissions"`
	IsDefault   *bool     `json:"is_default"`
}

func (s *Server) handleAdminRolePatch(w http.ResponseWriter, r *http.Request) {
	actor, _ := auth.UserFromContext(r.Context())
	roleID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid role id")
		return
	}
	var req adminRolePatchReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid JSON body")
		return
	}

	ctx := r.Context()
	existing, err := s.pool.Queries.GetRoleByID(ctx, pgUUID(roleID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Role not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load role")
		return
	}

	nextName := existing.Name
	if req.Name != nil {
		cand := strings.ToLower(strings.TrimSpace(*req.Name))
		if cand != existing.Name {
			if builtInRoles[existing.Name] {
				WriteError(w, r, http.StatusConflict, "conflict", "Built-in system role cannot be renamed")
				return
			}
			if !roleNameRe.MatchString(cand) {
				WriteError(w, r, http.StatusUnprocessableEntity, "validation_error",
					"Role name must be 2-63 lowercase letters, digits, underscores, or hyphens",
					ErrorDetail{Path: "/name", Message: "invalid role slug"})
				return
			}
			nextName = cand
		}
	}
	nextDesc := existing.Description
	if req.Description != nil {
		nextDesc = strings.TrimSpace(*req.Description)
	}
	curPerms, err := rolePermissionCodes(ctx, s.pool, existing.ID)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load role permissions")
		return
	}
	if !callerHasAllGlobalPermissions(actor, curPerms) || (existing.Name == "admin" && !callerHasAllGlobalPermissions(actor, []string{"admin:manage"})) {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Cannot modify a role with permissions exceeding your own")
		return
	}

	var nextPerms []string
	effectivePerms := curPerms
	if req.Permissions != nil {
		nextPerms = normalizePermCodes(*req.Permissions)
		if !callerHasAllGlobalPermissions(actor, nextPerms) {
			WriteError(w, r, http.StatusForbidden, "forbidden", "Cannot grant permissions exceeding your own")
			return
		}
		if existing.Name == "admin" {
			if !slices.Contains(nextPerms, "admin:manage") || !slices.Contains(nextPerms, "roles:manage") {
				WriteError(w, r, http.StatusConflict, "conflict",
					"Anti-lockout: the admin role must retain admin:manage and roles:manage")
				return
			}
		}
		if len(nextPerms) > 0 {
			found, err := s.pool.Queries.ListPermissionCodesByList(ctx, nextPerms)
			if err != nil {
				WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to validate permissions")
				return
			}
			if len(found) != len(nextPerms) {
				WriteError(w, r, http.StatusUnprocessableEntity, "validation_error",
					"One or more permission codes do not exist",
					ErrorDetail{Path: "/permissions", Message: "unknown permission code"})
				return
			}
		}
		effectivePerms = nextPerms
	}
	effectiveDefault := existing.IsDefault
	if req.IsDefault != nil {
		effectiveDefault = *req.IsDefault
	}
	if effectiveDefault && (existing.Name == "admin" || hasPrivilegedPermission(effectivePerms)) {
		WriteError(w, r, http.StatusConflict, "conflict", "A privileged role cannot be set as the default role for new users")
		return
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to start transaction")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	qtx := s.pool.Queries.WithTx(tx)

	updated, err := qtx.UpdateRole(ctx, sqlcdb.UpdateRoleParams{
		ID:          existing.ID,
		Name:        nextName,
		Description: nextDesc,
	})
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "duplicate") || strings.Contains(strings.ToLower(err.Error()), "unique") {
			WriteError(w, r, http.StatusConflict, "conflict", "A role with this name already exists")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to update role")
		return
	}

	if req.Permissions != nil {
		if err := qtx.ClearRolePermissions(ctx, existing.ID); err != nil {
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to clear role permissions")
			return
		}
		if len(nextPerms) > 0 {
			if _, err := qtx.InsertRolePermissionsByCodes(ctx, sqlcdb.InsertRolePermissionsByCodesParams{
				RoleID: existing.ID,
				Codes:  nextPerms,
			}); err != nil {
				WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to update role permissions")
				return
			}
		}
	}

	nextDefault := existing.IsDefault
	if req.IsDefault != nil {
		if *req.IsDefault {
			if err := qtx.ClearDefaultRoles(ctx); err != nil {
				WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to clear existing default role")
				return
			}
			if _, err := qtx.SetRoleDefault(ctx, sqlcdb.SetRoleDefaultParams{
				ID:        existing.ID,
				IsDefault: true,
			}); err != nil {
				WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to set default role")
				return
			}
			nextDefault = true
		} else {
			if _, err := qtx.SetRoleDefault(ctx, sqlcdb.SetRoleDefaultParams{
				ID:        existing.ID,
				IsDefault: false,
			}); err != nil {
				WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to unset default role")
				return
			}
			nextDefault = false
		}
	}

	var actorID *uuid.UUID
	if actor != nil {
		actorID = &actor.ID
	}
	auditMeta := map[string]any{
		"name":                updated.Name,
		"permissions_updated": req.Permissions != nil,
		"permissions_count":   len(nextPerms),
		"is_default":          nextDefault,
	}
	_ = recordAuditQ(ctx, qtx, AuditEntry{
		Actor:        actor,
		ActorID:      actorID,
		Action:       "role.updated",
		ResourceType: "role",
		ResourceID:   roleID.String(),
		Before: map[string]any{
			"name":        existing.Name,
			"description": existing.Description,
			"is_default":  existing.IsDefault,
		},
		After: map[string]any{
			"name":        updated.Name,
			"description": updated.Description,
			"is_default":  nextDefault,
		},
		Metadata: auditMeta,
	})
	if err := tx.Commit(ctx); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit role update")
		return
	}

	// Reload full DTO with current permissions and binding count.
	allRows, _ := s.pool.Queries.ListRolesWithPermissionsAndCounts(ctx)
	for _, row := range allRows {
		if uuid.UUID(row.ID.Bytes) == roleID {
			perms := row.Permissions
			if perms == nil {
				perms = []string{}
			}
			slices.Sort(perms)
			WriteJSON(w, http.StatusOK, adminRoleDTO{
				ID:           roleID.String(),
				Name:         row.Name,
				Description:  row.Description,
				IsSystem:     builtInRoles[row.Name],
				IsDefault:    row.IsDefault,
				BindingCount: row.BindingCount,
				Permissions:  perms,
			})
			return
		}
	}
	WriteJSON(w, http.StatusOK, adminRoleDTO{
		ID:          roleID.String(),
		Name:        updated.Name,
		Description: updated.Description,
		IsSystem:    builtInRoles[updated.Name],
		IsDefault:   nextDefault,
		Permissions: nextPerms,
	})
}

func (s *Server) handleAdminRoleDelete(w http.ResponseWriter, r *http.Request) {
	actor, _ := auth.UserFromContext(r.Context())
	roleID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid role id")
		return
	}
	ctx := r.Context()
	existing, err := s.pool.Queries.GetRoleByID(ctx, pgUUID(roleID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "Role not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load role")
		return
	}
	if builtInRoles[existing.Name] {
		WriteError(w, r, http.StatusConflict, "conflict", "Built-in system role cannot be deleted")
		return
	}
	cnt, err := s.pool.Queries.CountBindingsForRole(ctx, existing.ID)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to check role bindings")
		return
	}
	if cnt > 0 {
		WriteError(w, r, http.StatusConflict, "conflict", "Role is still assigned to active user bindings; remove user bindings first")
		return
	}

	if err := s.pool.Queries.DeleteRole(ctx, existing.ID); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to delete role")
		return
	}
	var actorID *uuid.UUID
	if actor != nil {
		actorID = &actor.ID
	}
	_ = recordAuditQ(ctx, s.pool.Queries, AuditEntry{
		Actor:        actor,
		ActorID:      actorID,
		Action:       "role.deleted",
		ResourceType: "role",
		ResourceID:   roleID.String(),
		Before: map[string]any{
			"name":        existing.Name,
			"description": existing.Description,
		},
		Metadata: map[string]any{
			"name": existing.Name,
		},
	})
	w.WriteHeader(http.StatusNoContent)
}
