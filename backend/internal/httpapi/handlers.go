package httpapi

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"lensadata/backend/internal/auth"
	"lensadata/backend/internal/authz"
	"lensadata/backend/internal/config"
	"lensadata/backend/internal/database"
	"lensadata/backend/internal/jobs"
	"lensadata/backend/internal/secrets"
)

// Server holds dependencies for HTTP handlers.
type Server struct {
	cfg                 *config.Config
	pool                *database.Pool
	signer              *auth.Signer
	loader              *auth.Loader
	oidcClient          *auth.OIDCClient
	logger              *slog.Logger
	httpClient          *http.Client
	secretsKey          []byte
	pingEnqueue         func(ctx context.Context, userID uuid.UUID) (PingResult, error)
	dbtUploadEnqueue    func(ctx context.Context, tx pgx.Tx, args jobs.DbtUploadIngestArgs) (int64, error)
	snowflakeRunEnqueue func(ctx context.Context, tx pgx.Tx, args jobs.SnowflakeIngestArgs) (int64, error)
	powerbiRunEnqueue   func(ctx context.Context, tx pgx.Tx, args jobs.PowerbiIngestArgs) (int64, error)
	piiGapAlertEnqueue  func(ctx context.Context, tx pgx.Tx, args jobs.PiiGapAlertArgs) (int64, error)
	embedSyncEnqueue    func(ctx context.Context, args jobs.EmbedSyncArgs) (int64, error)
	embedCache          *queryEmbedCache
	ingest              *IngestionHandler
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
	OIDCClient  *auth.OIDCClient
	Logger      *slog.Logger
	PingEnqueue func(ctx context.Context, userID uuid.UUID) (PingResult, error)
	DbtUploadEnqueue    func(ctx context.Context, tx pgx.Tx, args jobs.DbtUploadIngestArgs) (int64, error)
	SnowflakeRunEnqueue func(ctx context.Context, tx pgx.Tx, args jobs.SnowflakeIngestArgs) (int64, error)
	PowerbiRunEnqueue   func(ctx context.Context, tx pgx.Tx, args jobs.PowerbiIngestArgs) (int64, error)
	PiiGapAlertEnqueue  func(ctx context.Context, tx pgx.Tx, args jobs.PiiGapAlertArgs) (int64, error)
	EmbedSyncEnqueue    func(ctx context.Context, args jobs.EmbedSyncArgs) (int64, error)
	Ingestion           *IngestionHandler
}

func NewServer(d Deps) *Server {
	var secKey []byte
	if d.Config != nil && d.Config.EffectiveSecretsKey() != "" {
		secKey = secrets.DeriveKey(d.Config.EffectiveSecretsKey())
	}
	oidcClient := d.OIDCClient
	if oidcClient == nil && d.Config != nil && d.Config.OIDCAuthEnabled() {
		oidcClient = auth.NewOIDCClient(auth.OIDCConfig{
			Issuer:         d.Config.OIDCIssuer,
			ClientID:       d.Config.OIDCClientID,
			ClientSecret:   d.Config.OIDCClientSecret,
			RedirectURI:    d.Config.OIDCRedirectURI,
			Scopes:         d.Config.OIDCScopes,
			EmailClaim:     d.Config.OIDCEmailClaim,
			NameClaim:      d.Config.OIDCNameClaim,
			GroupsClaim:    d.Config.OIDCGroupsClaim,
			AllowedDomains: d.Config.OIDCAllowedDomains,
		})
	}
	return &Server{
		cfg:                 d.Config,
		pool:                d.Pool,
		signer:              d.Signer,
		loader:              d.Loader,
		oidcClient:          oidcClient,
		logger:              d.Logger,
		httpClient:          &http.Client{},
		secretsKey:          secKey,
		pingEnqueue:         d.PingEnqueue,
		dbtUploadEnqueue:    d.DbtUploadEnqueue,
		snowflakeRunEnqueue: d.SnowflakeRunEnqueue,
		powerbiRunEnqueue:   d.PowerbiRunEnqueue,
		piiGapAlertEnqueue:  d.PiiGapAlertEnqueue,
		embedSyncEnqueue:    d.EmbedSyncEnqueue,
		embedCache:          newQueryEmbedCache(defaultQueryEmbedCacheMax, defaultQueryEmbedCacheTTL),
		ingest:              d.Ingestion,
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

type devLoginRequest struct {
	Email string `json:"email"`
}

func (s *Server) handleDevLogin(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.DevAuthEnabled() {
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
	_ = RecordAudit(r.Context(), s.pool.Pool, AuditEntry{
		Actor:        user,
		Action:       "auth.dev_login",
		ResourceType: "user",
		ResourceID:   user.ID.String(),
		Metadata:     map[string]any{"email": user.Email},
	})
	s.writeMe(w, r, user)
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
			"id":            user.ID.String(),
			"email":         user.Email,
			"display_name":  user.DisplayName,
			"is_active":     user.IsActive,
			"auth_provider": user.AuthProvider,
		},
		"roles":              roles,
		"permissions":        perms,
		"role_bindings":      bindings,
		"domain_permissions": domainPerms,
	})
}

// --- Admin (requires admin:manage) ---

type auditLogDTO struct {
	ID               string          `json:"id"`
	ActorUserID      *string         `json:"actor_user_id"`
	ActorEmail       *string         `json:"actor_email,omitempty"`
	ActorDisplayName *string         `json:"actor_display_name,omitempty"`
	Action           string          `json:"action"`
	ResourceType     string          `json:"resource_type"`
	ResourceID       *string         `json:"resource_id"`
	Status           string          `json:"status"`
	Metadata         json.RawMessage `json:"metadata"`
	BeforeState      json.RawMessage `json:"before_state,omitempty"`
	AfterState       json.RawMessage `json:"after_state,omitempty"`
	Diff             json.RawMessage `json:"diff,omitempty"`
	RequestID        *string         `json:"request_id,omitempty"`
	IPAddress        *string         `json:"ip_address,omitempty"`
	UserAgent        *string         `json:"user_agent,omitempty"`
	CreatedAt        time.Time       `json:"created_at"`
}

func (s *Server) handleAdminOverview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	users, err := s.pool.Queries.CountUsers(ctx)
	if err != nil {
		s.logger.Error("admin_overview_count_users_failed", "request_id", RequestIDFromContext(ctx), "error", err)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load overview")
		return
	}
	roles, err := s.pool.Queries.CountRoles(ctx)
	if err != nil {
		s.logger.Error("admin_overview_count_roles_failed", "request_id", RequestIDFromContext(ctx), "error", err)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load overview")
		return
	}
	domains, err := s.pool.Queries.CountDomains(ctx)
	if err != nil {
		s.logger.Error("admin_overview_count_domains_failed", "request_id", RequestIDFromContext(ctx), "error", err)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load overview")
		return
	}
	perms, err := s.pool.Queries.CountPermissions(ctx)
	if err != nil {
		s.logger.Error("admin_overview_count_permissions_failed", "request_id", RequestIDFromContext(ctx), "error", err)
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to load overview")
		return
	}
	logs, err := s.pool.Queries.ListRecentAuditLogs(ctx, 10)
	if err != nil {
		s.logger.Error("admin_overview_audit_logs_failed", "request_id", RequestIDFromContext(ctx), "error", err)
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
