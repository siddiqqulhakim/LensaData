package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"lensadata/backend/internal/auth"
	sqlcdb "lensadata/backend/internal/db"
)

const (
	oauthStateTTL       = 10 * time.Minute
	placeholderSuffix   = "@placeholder.local"
)

func (s *Server) handleAuthProviders(w http.ResponseWriter, r *http.Request) {
	WriteJSON(w, http.StatusOK, map[string]any{
		"dev_enabled":        s.cfg.DevAuthEnabled(),
		"oidc_enabled":       s.cfg.OIDCAuthEnabled(),
		"oidc_provider_name": s.cfg.ProviderDisplayName(),
	})
}

func (s *Server) handleDevUsersList(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.DevAuthEnabled() {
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

// handleAuthLogin starts an OIDC Authorization Code + PKCE flow when OIDC is enabled.
// When only dev mode is enabled (AUTH_MODE=dev), it preserves the legacy JSON dev-users
// response for full backward compatibility with Fase 0–4D callers and tests.
func (s *Server) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	if s.cfg.OIDCAuthEnabled() && s.oidcClient != nil {
		ctx := r.Context()
		// Opportunistic cleanup of expired states.
		_ = s.pool.Queries.DeleteExpiredOAuthStates(ctx)

		state, err := auth.GenerateRandomToken(32)
		if err != nil {
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to initialize login state")
			return
		}
		nonce, err := auth.GenerateRandomToken(32)
		if err != nil {
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to initialize login nonce")
			return
		}
		verifier, challenge, err := auth.GeneratePKCE()
		if err != nil {
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to initialize PKCE")
			return
		}

		returnTo := auth.ValidateReturnTo(r.URL.Query().Get("return_to"))
		expiresAt := time.Now().UTC().Add(oauthStateTTL)
		if err := s.pool.Queries.CreateOAuthState(ctx, sqlcdb.CreateOAuthStateParams{
			State:        state,
			Nonce:        nonce,
			CodeVerifier: verifier,
			ReturnTo:     returnTo,
			ExpiresAt:    pgtype.Timestamptz{Time: expiresAt, Valid: true},
		}); err != nil {
			s.logger.Error("oidc_state_store_failed", "request_id", RequestIDFromContext(ctx), "error", err)
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to persist login state")
			return
		}

		authURL, err := s.oidcClient.AuthorizationURL(ctx, state, nonce, challenge)
		if err != nil {
			s.logger.Error("oidc_discovery_failed", "request_id", RequestIDFromContext(ctx), "error", err)
			s.writeOIDCCallbackError(w, r, "idp_error", http.StatusBadGateway, "Identity provider discovery failed")
			return
		}
		http.Redirect(w, r, authURL, http.StatusFound)
		return
	}

	if s.cfg.DevAuthEnabled() {
		s.handleDevUsersList(w, r)
		return
	}

	WriteError(w, r, http.StatusNotFound, "not_found", "Login endpoint is disabled")
}

func (s *Server) handleOIDCCallback(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.OIDCAuthEnabled() || s.oidcClient == nil {
		WriteError(w, r, http.StatusNotFound, "not_found", "OIDC is not enabled")
		return
	}

	ctx := r.Context()
	q := r.URL.Query()
	if idpErr := strings.TrimSpace(q.Get("error")); idpErr != "" {
		_ = recordAuditQ(ctx, s.pool.Queries, AuditEntry{
			Action:       "auth.oidc_login_failed",
			ResourceType: "auth",
			ResourceID:   "oidc",
			Status:       "failed",
			Metadata:     map[string]any{"reason": "idp_error", "idp_error": idpErr},
		})
		s.writeOIDCCallbackError(w, r, "idp_error", http.StatusBadRequest, "Identity provider rejected the sign-in request")
		return
	}

	state := strings.TrimSpace(q.Get("state"))
	code := strings.TrimSpace(q.Get("code"))
	if state == "" || code == "" {
		_ = recordAuditQ(ctx, s.pool.Queries, AuditEntry{
			Action:       "auth.oidc_login_failed",
			ResourceType: "auth",
			ResourceID:   "oidc",
			Status:       "failed",
			Metadata:     map[string]any{"reason": "missing_state_or_code"},
		})
		s.writeOIDCCallbackError(w, r, "invalid_state", http.StatusUnauthorized, "Missing OAuth state or authorization code")
		return
	}

	// Atomic single-use state consumption (anti-CSRF & anti-replay).
	stateRow, err := s.pool.Queries.ConsumeOAuthState(ctx, state)
	if err != nil {
		_ = recordAuditQ(ctx, s.pool.Queries, AuditEntry{
			Action:       "auth.oidc_login_failed",
			ResourceType: "auth",
			ResourceID:   "oidc",
			Status:       "denied",
			Metadata:     map[string]any{"reason": "invalid_state"},
		})
		s.writeOIDCCallbackError(w, r, "invalid_state", http.StatusUnauthorized, "Invalid or expired authentication state")
		return
	}

	tok, err := s.oidcClient.ExchangeCode(ctx, code, stateRow.CodeVerifier)
	if err != nil {
		s.logger.Warn("oidc_token_exchange_failed", "request_id", RequestIDFromContext(ctx), "error", err)
		_ = recordAuditQ(ctx, s.pool.Queries, AuditEntry{
			Action:       "auth.oidc_login_failed",
			ResourceType: "auth",
			ResourceID:   "oidc",
			Status:       "failed",
			Metadata:     map[string]any{"reason": "token_exchange_failed"},
		})
		s.writeOIDCCallbackError(w, r, "token_invalid", http.StatusUnauthorized, "Failed to exchange authorization code")
		return
	}

	claims, err := s.oidcClient.VerifyIDToken(ctx, tok.IDToken, stateRow.Nonce)
	if err != nil {
		s.logger.Warn("oidc_token_verify_failed", "request_id", RequestIDFromContext(ctx), "error", err)
		_ = recordAuditQ(ctx, s.pool.Queries, AuditEntry{
			Action:       "auth.oidc_login_failed",
			ResourceType: "auth",
			ResourceID:   "oidc",
			Status:       "failed",
			Metadata:     map[string]any{"reason": "token_invalid"},
		})
		s.writeOIDCCallbackError(w, r, "token_invalid", http.StatusUnauthorized, "Identity token verification failed")
		return
	}

	if !auth.IsEmailDomainAllowed(claims.Email, s.cfg.OIDCAllowedDomains) {
		_ = recordAuditQ(ctx, s.pool.Queries, AuditEntry{
			ActorEmail:   claims.Email,
			Action:       "auth.oidc_login_failed",
			ResourceType: "auth",
			ResourceID:   "oidc",
			Status:       "denied",
			Metadata:     map[string]any{"reason": "unauthorized_domain", "email": claims.Email},
		})
		s.writeOIDCCallbackError(w, r, "unauthorized_domain", http.StatusForbidden, "Your email domain is not authorized")
		return
	}

	res := s.resolveOIDCUser(ctx, claims)
	if res.errCode != "" {
		_ = recordAuditQ(ctx, s.pool.Queries, AuditEntry{
			ActorEmail:   claims.Email,
			Action:       "auth.oidc_login_failed",
			ResourceType: "auth",
			ResourceID:   "oidc",
			Status:       "denied",
			Metadata:     map[string]any{"reason": res.errCode, "email": claims.Email},
		})
		s.writeOIDCCallbackError(w, r, res.errCode, res.errStatus, res.errMsg)
		return
	}

	uid := uuid.UUID(res.user.ID.Bytes)
	token, _, err := s.signer.Issue(uid)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "Failed to issue session")
		return
	}
	auth.SetSessionCookie(w, token, s.cfg.SessionTTL, s.cfg.CookieSecure)

	if res.provisioned {
		provMeta := map[string]any{
			"email":    res.user.Email,
			"provider": s.cfg.ProviderDisplayName(),
		}
		if res.defaultRole != "" {
			provMeta["default_role"] = res.defaultRole
		}
		_ = recordAuditQ(ctx, s.pool.Queries, AuditEntry{
			ActorID:          &uid,
			ActorEmail:       res.user.Email,
			ActorDisplayName: res.user.DisplayName,
			Action:           "auth.oidc_provisioned",
			ResourceType:     "user",
			ResourceID:       uid.String(),
			Metadata:         provMeta,
		})
	}
	_ = recordAuditQ(ctx, s.pool.Queries, AuditEntry{
		ActorID:          &uid,
		ActorEmail:       res.user.Email,
		ActorDisplayName: res.user.DisplayName,
		Action:           "auth.oidc_login",
		ResourceType:     "user",
		ResourceID:       uid.String(),
		Metadata: map[string]any{
			"email":    res.user.Email,
			"provider": s.cfg.ProviderDisplayName(),
		},
	})

	target := auth.ValidateReturnTo(stateRow.ReturnTo)
	// nosemgrep: go.lang.security.injection.open-redirect.open-redirect
	http.Redirect(w, r, target, http.StatusFound)
}

type oidcResolveResult struct {
	user        sqlcdb.User
	provisioned bool
	defaultRole string
	errCode     string
	errStatus   int
	errMsg      string
}

func (s *Server) resolveOIDCUser(ctx context.Context, claims *auth.IDTokenClaims) oidcResolveResult {
	emailLower := strings.ToLower(strings.TrimSpace(claims.Email))
	if strings.HasSuffix(emailLower, placeholderSuffix) {
		return oidcResolveResult{errCode: "account_conflict", errStatus: http.StatusConflict, errMsg: "Placeholder accounts cannot sign in via SSO"}
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return oidcResolveResult{errCode: "internal_error", errStatus: http.StatusInternalServerError, errMsg: "Failed to start login transaction"}
	}
	defer func() { _ = tx.Rollback(ctx) }()

	qtx := s.pool.Queries.WithTx(tx)
	groups := claims.Groups
	if groups == nil {
		groups = []string{}
	}

	// 1. Lookup by oidc_subject.
	existing, err := qtx.GetUserByOIDCSubject(ctx, pgtype.Text{String: claims.Subject, Valid: true})
	if err == nil {
		if !existing.IsActive {
			return oidcResolveResult{errCode: "inactive_user", errStatus: http.StatusForbidden, errMsg: "User account is inactive"}
		}
		updated, uerr := qtx.UpdateUserLoginMeta(ctx, sqlcdb.UpdateUserLoginMetaParams{
			ID:          existing.ID,
			DisplayName: claims.Name,
			IdpGroups:   groups,
		})
		if uerr != nil {
			return oidcResolveResult{errCode: "internal_error", errStatus: http.StatusInternalServerError, errMsg: "Failed to update user profile"}
		}
		if cerr := tx.Commit(ctx); cerr != nil {
			return oidcResolveResult{errCode: "internal_error", errStatus: http.StatusInternalServerError, errMsg: "Failed to commit login"}
		}
		return oidcResolveResult{user: updated}
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return oidcResolveResult{errCode: "internal_error", errStatus: http.StatusInternalServerError, errMsg: "Failed to look up user"}
	}

	// 2. Lookup by email (case-insensitive) to guard against placeholder auto-merge,
	// inactive accounts, or subject conflicts, and to link pre-provisioned active users.
	byEmail, err := qtx.GetAnyUserByEmailCI(ctx, emailLower)
	if err == nil {
		if strings.HasSuffix(strings.ToLower(byEmail.Email), placeholderSuffix) {
			return oidcResolveResult{errCode: "account_conflict", errStatus: http.StatusConflict, errMsg: "Placeholder account conflict"}
		}
		if !byEmail.IsActive {
			return oidcResolveResult{errCode: "inactive_user", errStatus: http.StatusForbidden, errMsg: "User account is inactive"}
		}
		if byEmail.OidcSubject.Valid && byEmail.OidcSubject.String != "" && byEmail.OidcSubject.String != claims.Subject {
			return oidcResolveResult{errCode: "account_conflict", errStatus: http.StatusConflict, errMsg: "Email is already linked to a different SSO subject"}
		}
		linked, lerr := qtx.LinkUserOIDCSubject(ctx, sqlcdb.LinkUserOIDCSubjectParams{
			ID:          byEmail.ID,
			OidcSubject: pgtype.Text{String: claims.Subject, Valid: true},
			DisplayName: claims.Name,
			IdpGroups:   groups,
		})
		if lerr != nil {
			return oidcResolveResult{errCode: "internal_error", errStatus: http.StatusInternalServerError, errMsg: "Failed to link SSO subject"}
		}
		if cerr := tx.Commit(ctx); cerr != nil {
			return oidcResolveResult{errCode: "internal_error", errStatus: http.StatusInternalServerError, errMsg: "Failed to commit SSO link"}
		}
		return oidcResolveResult{user: linked}
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return oidcResolveResult{errCode: "internal_error", errStatus: http.StatusInternalServerError, errMsg: "Failed to look up user by email"}
	}

	// 3. Provision brand-new OIDC user; attach the configured default role if one is set,
	// otherwise default-deny with zero role bindings.
	created, err := qtx.CreateOIDCUser(ctx, sqlcdb.CreateOIDCUserParams{
		Email:       emailLower,
		DisplayName: claims.Name,
		OidcSubject: pgtype.Text{String: claims.Subject, Valid: true},
		IdpGroups:   groups,
	})
	if err != nil {
		return oidcResolveResult{errCode: "account_conflict", errStatus: http.StatusConflict, errMsg: "Failed to provision user account"}
	}

	var defaultRoleName string
	if defRole, derr := qtx.GetDefaultRole(ctx); derr == nil {
		if berr := qtx.AssignGlobalUserRoleBinding(ctx, sqlcdb.AssignGlobalUserRoleBindingParams{
			UserID: created.ID,
			RoleID: defRole.ID,
		}); berr != nil {
			return oidcResolveResult{errCode: "internal_error", errStatus: http.StatusInternalServerError, errMsg: "Failed to assign default role"}
		}
		defaultRoleName = defRole.Name
	} else if !errors.Is(derr, pgx.ErrNoRows) {
		return oidcResolveResult{errCode: "internal_error", errStatus: http.StatusInternalServerError, errMsg: "Failed to load default role"}
	}

	if cerr := tx.Commit(ctx); cerr != nil {
		return oidcResolveResult{errCode: "internal_error", errStatus: http.StatusInternalServerError, errMsg: "Failed to commit user provisioning"}
	}
	return oidcResolveResult{user: created, provisioned: true, defaultRole: defaultRoleName}
}

func (s *Server) writeOIDCCallbackError(w http.ResponseWriter, r *http.Request, code string, status int, msg string) {
	if strings.Contains(strings.ToLower(r.Header.Get("Accept")), "application/json") {
		WriteError(w, r, status, code, msg)
		return
	}
	http.Redirect(w, r, "/login?error="+url.QueryEscape(code), http.StatusFound)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	var actorID *uuid.UUID
	if c, err := r.Cookie(auth.CookieName); err == nil && c.Value != "" && s.signer != nil {
		if sess, verr := s.signer.Verify(c.Value); verr == nil {
			id := sess.UserID
			actorID = &id
			s.signer.Revoke(c.Value)
		}
	}
	auth.ClearSessionCookie(w, s.cfg.CookieSecure)
	if s.pool != nil {
		resourceID := "anonymous"
		if actorID != nil {
			resourceID = actorID.String()
		}
		_ = recordAuditQ(r.Context(), s.pool.Queries, AuditEntry{
			ActorID:      actorID,
			Action:       "auth.logout",
			ResourceType: "user",
			ResourceID:   resourceID,
		})
	}
	resp := map[string]any{"ok": true}
	if s.cfg != nil && strings.TrimSpace(s.cfg.OIDCLogoutURL) != "" {
		resp["logout_url"] = strings.TrimSpace(s.cfg.OIDCLogoutURL)
	}
	WriteJSON(w, http.StatusOK, resp)
}
