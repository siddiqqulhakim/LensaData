package httpapi

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"lensadata/backend/internal/auth"
	"lensadata/backend/internal/authz"
	"lensadata/backend/internal/config"
	"lensadata/backend/internal/database"
	sqlcdb "lensadata/backend/internal/db"
	"lensadata/backend/internal/jobs"
)

// Server holds dependencies for HTTP handlers.
type Server struct {
	cfg         *config.Config
	pool        *database.Pool
	signer      *auth.Signer
	loader      *auth.Loader
	logger      *slog.Logger
	pingEnqueue func(ctx context.Context, userID uuid.UUID) (PingResult, error)
	dbtUploadEnqueue func(ctx context.Context, tx pgx.Tx, args jobs.DbtUploadIngestArgs) (int64, error)
	snowflakeRunEnqueue func(ctx context.Context, tx pgx.Tx, args jobs.SnowflakeIngestArgs) (int64, error)
	ingest      *IngestionHandler
}

// PingResult is returned by the ping job enqueue function.
type PingResult struct {
	JobID      int64     `json:"job_id"`
	Status     string    `json:"status"`
	EnqueuedAt time.Time `json:"enqueued_at"`
}

// Deps are the dependencies passed to NewServer.
type Deps struct {
	Config      *config.Config
	Pool        *database.Pool
	Signer      *auth.Signer
	Loader      *auth.Loader
	Logger      *slog.Logger
	PingEnqueue func(ctx context.Context, userID uuid.UUID) (PingResult, error)
	DbtUploadEnqueue func(ctx context.Context, tx pgx.Tx, args jobs.DbtUploadIngestArgs) (int64, error)
	SnowflakeRunEnqueue func(ctx context.Context, tx pgx.Tx, args jobs.SnowflakeIngestArgs) (int64, error)
	Ingestion   *IngestionHandler
}

func NewServer(d Deps) *Server {
	return &Server{
		cfg:         d.Config,
		pool:        d.Pool,
		signer:      d.Signer,
		loader:      d.Loader,
		logger:      d.Logger,
		pingEnqueue: d.PingEnqueue,
		dbtUploadEnqueue: d.DbtUploadEnqueue,
		snowflakeRunEnqueue: d.SnowflakeRunEnqueue,
		ingest:      d.Ingestion,
	}
}

// --- Health ---

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	WriteJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

func (s *Server) handleReadyz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.pool.Ping(ctx); err != nil {
		WriteJSON(w, http.StatusServiceUnavailable, map[string]any{
			"status": "not_ready",
			"checks": map[string]string{"postgres": "down"},
		})
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"status": "ready",
		"checks": map[string]string{"postgres": "up"},
	})
}

// --- Auth (dev-mode only, fail-closed) ---

type devLoginUser struct {
	ID          string   `json:"id"`
	Email       string   `json:"email"`
	DisplayName string   `json:"display_name"`
	Roles       []string `json:"roles"`
}

func (s *Server) handleDevLoginList(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.IsDev() {
		WriteError(w, r, http.StatusNotFound, "not_found", "Dev login is disabled")
		return
	}
	rows, err := s.pool.Queries.ListUsersWithRoles(r.Context())
	if err != nil {
		s.logger.Error("dev_login_list_failed", "request_id", RequestIDFromContext(r.Context()), "error", err)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to list users")
		return
	}
	users := make([]devLoginUser, 0, len(rows))
	for _, row := range rows {
		if !row.IsActive {
			continue
		}
		roles := row.Roles
		if roles == nil {
			roles = []string{}
		}
		users = append(users, devLoginUser{
			ID:          uuid.UUID(row.ID.Bytes).String(),
			Email:       row.Email,
			DisplayName: row.DisplayName,
			Roles:       roles,
		})
	}
	WriteJSON(w, http.StatusOK, map[string]any{"users": users})
}

type devLoginRequest struct {
	Email string `json:"email"`
}

func (s *Server) handleDevLogin(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.IsDev() {
		WriteError(w, r, http.StatusNotFound, "not_found", "Dev login is disabled")
		return
	}
	var req devLoginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Email == "" {
		WriteError(w, r, http.StatusBadRequest, "invalid_request", "email is required")
		return
	}
	user, err := s.loader.GetUserByEmail(r.Context(), req.Email)
	if err != nil || !user.IsActive {
		WriteError(w, r, http.StatusUnauthorized, "unauthorized", "Unknown or inactive user")
		return
	}
	token, _, err := s.signer.Issue(user.ID)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to issue session")
		return
	}
	auth.SetSessionCookie(w, token, s.cfg.SessionTTL, s.cfg.CookieSecure)
	_, _ = s.pool.Queries.InsertAuditLog(r.Context(), insertAuditParams(nil, "auth.dev_login", "user", user.ID.String(), map[string]any{"email": user.Email}))
	s.writeMe(w, r, user)
}

func (s *Server) handleOIDCCallback(w http.ResponseWriter, r *http.Request) {
	WriteError(w, r, http.StatusNotFound, "not_found", "OIDC is not enabled in Fase 0")
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	auth.ClearSessionCookie(w, s.cfg.CookieSecure)
	w.WriteHeader(http.StatusNoContent)
}

// --- /me ---

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, "unauthenticated", "A valid session is required")
		return
	}
	s.writeMe(w, r, user)
}

type roleBindingDTO struct {
	ID         *string `json:"id,omitempty"`
	Role       string  `json:"role"`
	DomainID   *string `json:"domain_id"`
	DomainSlug *string `json:"domain_slug"`
	DomainName *string `json:"domain_name"`
}

type domainPermissionDTO struct {
	DomainID    string   `json:"domain_id"`
	DomainSlug  string   `json:"domain_slug"`
	DomainName  string   `json:"domain_name"`
	Permissions []string `json:"permissions"`
}

func (s *Server) writeMe(w http.ResponseWriter, r *http.Request, user *auth.DBUser) {
	ctx := r.Context()
	rows, err := s.pool.Queries.ListRoleBindingsForUser(ctx, pgUUID(user.ID))
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load role bindings")
		return
	}
	bindings := make([]roleBindingDTO, 0, len(rows))
	rolesSeen := map[string]struct{}{}
	roles := make([]string, 0)
	for _, b := range rows {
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
		bindings = append(bindings, dto)
		if _, ok := rolesSeen[b.RoleName]; !ok {
			rolesSeen[b.RoleName] = struct{}{}
			roles = append(roles, b.RoleName)
		}
	}

	// Global effective permissions (same semantics as authz.Can with domainID nil).
	perms := authz.EffectivePermissions(user.Subject, nil)
	if perms == nil {
		perms = []string{}
	}

	// Per-domain effective permissions for UI cross-domain navigation.
	domRows, err := s.pool.Queries.GetDomainPermissionsForUser(ctx, pgUUID(user.ID))
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load domain permissions")
		return
	}
	allDomains, err := s.pool.Queries.ListDomains(ctx)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load domains")
		return
	}
	domainPerms := make([]domainPermissionDTO, 0, len(allDomains))
	indexByID := map[uuid.UUID]int{}
	for _, d := range allDomains {
		did := uuid.UUID(d.ID.Bytes)
		indexByID[did] = len(domainPerms)
		domainPerms = append(domainPerms, domainPermissionDTO{
			DomainID:    did.String(),
			DomainSlug:  d.Slug,
			DomainName:  d.Name,
			Permissions: []string{},
		})
	}
	for _, row := range domRows {
		did := uuid.UUID(row.DomainID.Bytes)
		if idx, ok := indexByID[did]; ok {
			domainPerms[idx].Permissions = append(domainPerms[idx].Permissions, row.Code)
		}
	}

	WriteJSON(w, http.StatusOK, map[string]any{
		"is_dev": s.cfg.IsDev(),
		"user": map[string]any{
			"id":           user.ID.String(),
			"email":        user.Email,
			"display_name": user.DisplayName,
			"is_active":    user.IsActive,
		},
		"roles":              roles,
		"permissions":        perms,
		"role_bindings":      bindings,
		"domain_permissions": domainPerms,
	})
}

// --- Admin (requires admin:manage) ---

func (s *Server) requirePermission(perm string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := auth.UserFromContext(r.Context())
		if !ok {
			WriteError(w, r, http.StatusUnauthorized, "unauthenticated", "A valid session is required")
			return
		}
		if !authz.Can(user.Subject, perm, nil) {
			WriteError(w, r, http.StatusForbidden, "forbidden", "Missing required permission: "+perm)
			return
		}
		next(w, r)
	}
}

type auditLogDTO struct {
	ID           string          `json:"id"`
	ActorUserID  *string         `json:"actor_user_id"`
	Action       string          `json:"action"`
	ResourceType string          `json:"resource_type"`
	ResourceID   *string         `json:"resource_id"`
	Metadata     json.RawMessage `json:"metadata"`
	CreatedAt    time.Time       `json:"created_at"`
}

func (s *Server) handleAdminOverview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	users, err := s.pool.Queries.CountUsers(ctx)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load overview")
		return
	}
	roles, _ := s.pool.Queries.CountRoles(ctx)
	domains, _ := s.pool.Queries.CountDomains(ctx)
	perms, _ := s.pool.Queries.CountPermissions(ctx)
	logs, err := s.pool.Queries.ListRecentAuditLogs(ctx, 10)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load audit logs")
		return
	}
	out := make([]auditLogDTO, 0, len(logs))
	for _, l := range logs {
		out = append(out, toAuditDTO(l))
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"environment":       s.cfg.AppEnv,
		"users_count":       users,
		"roles_count":       roles,
		"domains_count":     domains,
		"permissions_count": perms,
		"recent_audit_logs": out,
	})
}

type adminUserDTO struct {
	ID          string           `json:"id"`
	Email       string           `json:"email"`
	DisplayName string           `json:"display_name"`
	IsActive    bool             `json:"is_active"`
	Bindings    []roleBindingDTO `json:"bindings"`
}

func (s *Server) handleAdminRoles(w http.ResponseWriter, r *http.Request) {
	rows, err := s.pool.Queries.ListRolesWithPermissions(r.Context())
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to list roles")
		return
	}
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		perms := row.Permissions
		if perms == nil {
			perms = []string{}
		}
		out = append(out, map[string]any{
			"id":          uuid.UUID(row.ID.Bytes).String(),
			"name":        row.Name,
			"description": row.Description,
			"permissions": perms,
		})
	}
	WriteJSON(w, http.StatusOK, map[string]any{"roles": out})
}

func (s *Server) handleAdminPermissions(w http.ResponseWriter, r *http.Request) {
	rows, err := s.pool.Queries.ListPermissions(r.Context())
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to list permissions")
		return
	}
	out := make([]map[string]any, 0, len(rows))
	for _, p := range rows {
		out = append(out, map[string]any{
			"id":          uuid.UUID(p.ID.Bytes).String(),
			"code":        p.Code,
			"description": p.Description,
		})
	}
	WriteJSON(w, http.StatusOK, map[string]any{"permissions": out})
}

// --- Jobs ---

func (s *Server) handlePingJob(w http.ResponseWriter, r *http.Request) {
	user, _ := auth.UserFromContext(r.Context())
	res, err := s.pingEnqueue(r.Context(), user.ID)
	if err != nil {
		s.logger.Error("ping_enqueue_failed", "request_id", RequestIDFromContext(r.Context()), "error", err)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to enqueue ping job")
		return
	}
	WriteJSON(w, http.StatusAccepted, res)
}

// --- helpers ---

func pgUUID(id uuid.UUID) pgtype.UUID {
	return pgtype.UUID{Bytes: id, Valid: true}
}

func insertAuditParams(actor *uuid.UUID, action, resourceType, resourceID string, metadata map[string]any) sqlcdb.InsertAuditLogParams {
	var actorPg pgtype.UUID
	if actor != nil {
		actorPg = pgtype.UUID{Bytes: *actor, Valid: true}
	}
	resID := pgtype.Text{String: resourceID, Valid: resourceID != ""}
	meta := []byte("{}")
	if metadata != nil {
		if b, err := json.Marshal(metadata); err == nil {
			meta = b
		}
	}
	return sqlcdb.InsertAuditLogParams{
		ActorUserID:  actorPg,
		Action:       action,
		ResourceType: resourceType,
		ResourceID:   resID,
		Metadata:     meta,
	}
}

func toAuditDTO(l sqlcdb.AuditLog) auditLogDTO {
	dto := auditLogDTO{
		ID:           uuid.UUID(l.ID.Bytes).String(),
		Action:       l.Action,
		ResourceType: l.ResourceType,
		Metadata:     json.RawMessage(l.Metadata),
		CreatedAt:    l.CreatedAt.Time,
	}
	if l.ActorUserID.Valid {
		s := uuid.UUID(l.ActorUserID.Bytes).String()
		dto.ActorUserID = &s
	}
	if l.ResourceID.Valid {
		s := l.ResourceID.String
		dto.ResourceID = &s
	}
	if len(dto.Metadata) == 0 {
		dto.Metadata = json.RawMessage("{}")
	}
	return dto
}
