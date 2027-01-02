package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"lensadata/backend/internal/auth"
	sqlcdb "lensadata/backend/internal/db"
)

type userBindingInput struct {
	RoleName string  `json:"role_name"`
	DomainID *string `json:"domain_id"`
}

type userCreateReq struct {
	Email       string              `json:"email"`
	DisplayName string              `json:"display_name"`
	IsActive    *bool               `json:"is_active"`
	Bindings    []userBindingInput  `json:"bindings"`
}

type userPatchReq struct {
	Email       *string             `json:"email"`
	DisplayName *string             `json:"display_name"`
	IsActive    *bool               `json:"is_active"`
	Bindings    *[]userBindingInput `json:"bindings"`
}

type resolvedBinding struct {
	RoleID  pgtype.UUID
	Role    string
	DomainID pgtype.UUID
}

func validateBindings(ctx context.Context, q *sqlcdb.Queries, bindings []userBindingInput) ([]resolvedBinding, error) {
	out := make([]resolvedBinding, 0, len(bindings))
	seen := map[string]bool{}
	for _, b := range bindings {
		roleName := strings.ToLower(strings.TrimSpace(b.RoleName))
		if roleName == "" {
			return nil, errors.New("binding role_name is required")
		}
		role, err := q.GetRoleByName(ctx, roleName)
		if err != nil {
			return nil, errors.New("unknown role: " + roleName)
		}
		var domPg pgtype.UUID
		if b.DomainID != nil && strings.TrimSpace(*b.DomainID) != "" {
			did, derr := uuid.Parse(*b.DomainID)
			if derr != nil {
				return nil, errors.New("invalid domain_id for role " + roleName)
			}
			active, aerr := q.DomainExistsActive(ctx, pgUUID(did))
			if aerr != nil || !active {
				return nil, errors.New("unknown or inactive domain_id for role " + roleName)
			}
			domPg = pgUUID(did)
		}
		scopeKey := "global"
		if domPg.Valid {
			scopeKey = uuid.UUID(domPg.Bytes).String()
		}
		key := roleName + "|" + scopeKey
		if seen[key] {
			return nil, errors.New("duplicate role binding in request: " + roleName)
		}
		seen[key] = true
		out = append(out, resolvedBinding{RoleID: role.ID, Role: roleName, DomainID: domPg})
	}
	return out, nil
}

func replaceUserBindings(ctx context.Context, q *sqlcdb.Queries, userID pgtype.UUID, bindings []resolvedBinding) error {
	if _, err := q.DeleteUserRoleBindings(ctx, userID); err != nil {
		return err
	}
	for _, b := range bindings {
		if _, err := q.InsertRoleBinding(ctx, sqlcdb.InsertRoleBindingParams{
			UserID: userID, RoleID: b.RoleID, DomainID: b.DomainID,
		}); err != nil {
			return err
		}
	}
	return nil
}

func hasGlobalAdminBinding(bindings []resolvedBinding) bool {
	for _, b := range bindings {
		if b.Role == "admin" && !b.DomainID.Valid {
			return true
		}
	}
	return false
}

func (s *Server) handleAdminUsers(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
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
	text := func(key string) pgtype.Text {
		v := strings.TrimSpace(q.Get(key))
		return pgtype.Text{String: v, Valid: v != ""}
	}
	params := sqlcdb.ListUsersAdminParams{
		Q:        text("q"),
		RoleName: text("role"),
		Lim:      int32(lim),
		Off:      int32(off),
	}
	if v := strings.ToLower(strings.TrimSpace(q.Get("status"))); v == "active" || v == "inactive" {
		params.Status = pgtype.Text{String: v, Valid: true}
	}
	rows, err := s.pool.Queries.ListUsersAdmin(ctx, params)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to list users")
		return
	}
	var totalOut int
	if len(rows) > 0 {
		totalOut = int(rows[0].Total)
	} else {
		total, _ := s.pool.Queries.CountUsersAdmin(ctx, sqlcdb.CountUsersAdminParams{
			Q: params.Q, RoleName: params.RoleName, Status: params.Status,
		})
		totalOut = int(total)
	}
	allBindings, err := s.pool.Queries.ListAllRoleBindings(ctx)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to list bindings")
		return
	}
	byUser := map[uuid.UUID][]roleBindingDTO{}
	for _, b := range allBindings {
		uid := uuid.UUID(b.UserID.Bytes)
		bindingID := uuid.UUID(b.ID.Bytes).String()
		dto := roleBindingDTO{ID: &bindingID, Role: b.RoleName}
		if b.DomainID.Valid {
			id := uuid.UUID(b.DomainID.Bytes).String()
			dto.DomainID = &id
		}
		if b.DomainSlug.Valid {
			slug := b.DomainSlug.String
			dto.DomainSlug = &slug
		}
		if b.DomainName.Valid {
			name := b.DomainName.String
			dto.DomainName = &name
		}
		byUser[uid] = append(byUser[uid], dto)
	}
	out := make([]adminUserDTO, 0, len(rows))
	for _, u := range rows {
		uid := uuid.UUID(u.ID.Bytes)
		b := byUser[uid]
		if b == nil {
			b = []roleBindingDTO{}
		}
		out = append(out, adminUserDTO{
			ID:          uid.String(),
			Email:       u.Email,
			DisplayName: u.DisplayName,
			IsActive:    u.IsActive,
			Bindings:    b,
		})
	}
	WriteJSON(w, http.StatusOK, map[string]any{"users": out, "total": totalOut, "limit": lim, "offset": off})
}

func (s *Server) handleAdminUserCreate(w http.ResponseWriter, r *http.Request) {
	user, _ := auth.UserFromContext(r.Context())
	var req userCreateReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid JSON body")
		return
	}
	req.Email = strings.ToLower(strings.TrimSpace(req.Email))
	req.DisplayName = strings.TrimSpace(req.DisplayName)
	if req.Email == "" || !strings.Contains(req.Email, "@") {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "A valid email is required", ErrorDetail{Path: "/email", Message: "required"})
		return
	}
	if req.DisplayName == "" {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "display_name is required", ErrorDetail{Path: "/display_name", Message: "required"})
		return
	}
	active := true
	if req.IsActive != nil {
		active = *req.IsActive
	}
	ctx := r.Context()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to start transaction")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := sqlcdb.New(tx)

	if _, err := q.GetUserByEmail(ctx, req.Email); err == nil {
		WriteError(w, r, http.StatusConflict, "conflict", "A user with this email already exists")
		return
	} else if !errors.Is(err, pgx.ErrNoRows) {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to check email uniqueness")
		return
	}
	bindings, err := validateBindings(ctx, q, req.Bindings)
	if err != nil {
		WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", err.Error())
		return
	}
	for _, b := range bindings {
		if !ensureCanAssignRole(ctx, tx, user, b.Role, b.RoleID) {
			WriteError(w, r, http.StatusForbidden, "forbidden", "Cannot assign role with privileges exceeding your own: "+b.Role)
			return
		}
	}
	row, err := q.CreateUser(ctx, sqlcdb.CreateUserParams{Email: req.Email, DisplayName: req.DisplayName, IsActive: active})
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to create user")
		return
	}
	if err := replaceUserBindings(ctx, q, row.ID, bindings); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to save role bindings")
		return
	}
	_ = recordAuditQ(ctx, q, AuditEntry{
		Actor:        user,
		Action:       "user.created",
		ResourceType: "user",
		ResourceID:   uuidString(row.ID),
		After: map[string]any{
			"email": req.Email, "display_name": req.DisplayName, "is_active": active, "bindings_count": len(bindings),
		},
		Metadata: map[string]any{
			"email": req.Email, "display_name": req.DisplayName, "is_active": active, "bindings": len(bindings),
		},
	})
	if err := tx.Commit(ctx); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit")
		return
	}
	s.writeUserAdminResponse(w, r, uuid.UUID(row.ID.Bytes), http.StatusCreated)
}

func (s *Server) writeUserAdminResponse(w http.ResponseWriter, r *http.Request, userID uuid.UUID, status int) {
	u, err := s.pool.Queries.GetUserAdmin(r.Context(), pgUUID(userID))
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load user")
		return
	}
	bindings, _ := s.pool.Queries.ListRoleBindingsForUser(r.Context(), pgUUID(userID))
	outBindings := make([]roleBindingDTO, 0, len(bindings))
	for _, b := range bindings {
		bindingID := uuidString(b.ID)
		dto := roleBindingDTO{ID: &bindingID, Role: b.RoleName}
		if b.DomainID.Valid {
			id := uuidString(b.DomainID)
			dto.DomainID = &id
		}
		if b.DomainSlug.Valid {
			slug := b.DomainSlug.String
			dto.DomainSlug = &slug
		}
		if b.DomainName.Valid {
			name := b.DomainName.String
			dto.DomainName = &name
		}
		outBindings = append(outBindings, dto)
	}
	WriteJSON(w, status, adminUserDTO{
		ID:          uuidString(u.ID),
		Email:       u.Email,
		DisplayName: u.DisplayName,
		IsActive:    u.IsActive,
		Bindings:    outBindings,
	})
}

func (s *Server) handleAdminUserPatch(w http.ResponseWriter, r *http.Request) {
	actor, _ := auth.UserFromContext(r.Context())
	userID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid user id")
		return
	}
	var req userPatchReq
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
	cur, err := q.GetUserAdmin(ctx, pgUUID(userID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "User not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load user")
		return
	}
	email := cur.Email
	if req.Email != nil {
		email = strings.ToLower(strings.TrimSpace(*req.Email))
		if email == "" || !strings.Contains(email, "@") {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "A valid email is required")
			return
		}
		if email != cur.Email {
			if _, err := q.GetUserByEmail(ctx, email); err == nil {
				WriteError(w, r, http.StatusConflict, "conflict", "A user with this email already exists")
				return
			} else if !errors.Is(err, pgx.ErrNoRows) {
				WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to check email uniqueness")
				return
			}
		}
	}
	displayName := cur.DisplayName
	if req.DisplayName != nil {
		displayName = strings.TrimSpace(*req.DisplayName)
		if displayName == "" {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", "display_name must not be empty")
			return
		}
	}
	active := cur.IsActive
	if req.IsActive != nil {
		active = *req.IsActive
	}

	var newBindings []resolvedBinding
	bindingsProvided := req.Bindings != nil
	if bindingsProvided {
		var verr error
		newBindings, verr = validateBindings(ctx, q, *req.Bindings)
		if verr != nil {
			WriteError(w, r, http.StatusUnprocessableEntity, "validation_error", verr.Error())
			return
		}
		for _, b := range newBindings {
			if !ensureCanAssignRole(ctx, tx, actor, b.Role, b.RoleID) {
				WriteError(w, r, http.StatusForbidden, "forbidden", "Cannot assign role with privileges exceeding your own: "+b.Role)
				return
			}
		}
	}

	// Privilege containment: non-admin:manage users cannot modify a global admin account.
	if !callerHasAllGlobalPermissions(actor, []string{"admin:manage"}) {
		if targetIsAdmin, lerr := userHasGlobalAdmin(ctx, q, userID); lerr == nil && targetIsAdmin {
			WriteError(w, r, http.StatusForbidden, "forbidden", "Only admin:manage can modify a global admin account")
			return
		}
	}

	// Anti-lockout: if the user currently is an active global admin, ensure at
	// least one other active global admin remains after the update.
	if cur.IsActive {
		currentlyGlobalAdmin, lerr := userHasGlobalAdmin(ctx, q, userID)
		if lerr != nil {
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load bindings")
			return
		}
		if currentlyGlobalAdmin {
			stillAdmin := active && (!bindingsProvided || hasGlobalAdminBinding(newBindings))
			if !stillAdmin {
				others, oerr := q.CountActiveGlobalAdminsExcluding(ctx, pgUUID(userID))
				if oerr != nil {
					WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to check admin lockout guard")
					return
				}
				if others == 0 {
					WriteError(w, r, http.StatusConflict, "conflict", "Cannot deactivate or remove admin role from the last global admin (anti-lockout guard)")
					return
				}
			}
		}
	}

	if _, err := q.UpdateUser(ctx, sqlcdb.UpdateUserParams{ID: pgUUID(userID), Email: email, DisplayName: displayName, IsActive: active}); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to update user")
		return
	}
	if bindingsProvided {
		if err := replaceUserBindings(ctx, q, pgUUID(userID), newBindings); err != nil {
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to save role bindings")
			return
		}
	}
	_ = recordAuditQ(ctx, q, AuditEntry{
		Actor:        actor,
		Action:       "user.updated",
		ResourceType: "user",
		ResourceID:   userID.String(),
		Before: map[string]any{
			"email": cur.Email, "display_name": cur.DisplayName, "is_active": cur.IsActive,
		},
		After: map[string]any{
			"email": email, "display_name": displayName, "is_active": active,
		},
		Metadata: map[string]any{
			"email": email, "display_name": displayName, "is_active": active, "bindings_replaced": bindingsProvided,
		},
	})
	if err := tx.Commit(ctx); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit")
		return
	}
	s.writeUserAdminResponse(w, r, userID, http.StatusOK)
}

// userHasGlobalAdmin reports whether user currently holds a global admin binding.
func userHasGlobalAdmin(ctx context.Context, q *sqlcdb.Queries, userID uuid.UUID) (bool, error) {
	rows, err := q.ListRoleBindingsForUser(ctx, pgUUID(userID))
	if err != nil {
		return false, err
	}
	for _, b := range rows {
		if b.RoleName == "admin" && !b.DomainID.Valid {
			return true, nil
		}
	}
	return false, nil
}

func (s *Server) handleAdminUserDelete(w http.ResponseWriter, r *http.Request) {
	actor, _ := auth.UserFromContext(r.Context())
	userID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "Invalid user id")
		return
	}
	if actor.ID == userID {
		WriteError(w, r, http.StatusConflict, "conflict", "You cannot delete your own account")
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
	cur, err := q.GetUserAdmin(ctx, pgUUID(userID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			WriteError(w, r, http.StatusNotFound, "not_found", "User not found")
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load user")
		return
	}
	// Privilege containment: non-admin:manage users cannot delete a global admin account.
	if !callerHasAllGlobalPermissions(actor, []string{"admin:manage"}) {
		if isAdmin, lerr := userHasGlobalAdmin(ctx, q, userID); lerr == nil && isAdmin {
			WriteError(w, r, http.StatusForbidden, "forbidden", "Only admin:manage can delete a global admin account")
			return
		}
	}
	// Anti-lockout: block deleting the last active global admin.
	if cur.IsActive {
		if isAdmin, lerr := userHasGlobalAdmin(ctx, q, userID); lerr == nil && isAdmin {
			others, oerr := q.CountActiveGlobalAdminsExcluding(ctx, pgUUID(userID))
			if oerr != nil {
				WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to check admin lockout guard")
				return
			}
			if others == 0 {
				WriteError(w, r, http.StatusConflict, "conflict", "Cannot delete the last global admin (anti-lockout guard)")
				return
			}
		}
	}
	if _, err := q.SoftDeleteUser(ctx, pgUUID(userID)); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to delete user")
		return
	}
	if _, err := q.DeleteUserRoleBindings(ctx, pgUUID(userID)); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to revoke role bindings")
		return
	}
	_ = recordAuditQ(ctx, q, AuditEntry{
		Actor:        actor,
		Action:       "user.deleted",
		ResourceType: "user",
		ResourceID:   userID.String(),
		Before: map[string]any{
			"email": cur.Email, "display_name": cur.DisplayName, "is_active": cur.IsActive,
		},
		After: map[string]any{
			"email": cur.Email, "display_name": cur.DisplayName, "is_active": false,
		},
		Metadata: map[string]any{
			"email": cur.Email, "soft_delete": true,
		},
	})
	if err := tx.Commit(ctx); err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to commit")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}