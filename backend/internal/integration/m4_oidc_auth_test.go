package integration

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"lensadata/backend/internal/auth"
	"lensadata/backend/internal/config"
	"lensadata/backend/internal/database"
	"lensadata/backend/internal/httpapi"
)

type mockOIDCServer struct {
	server *httptest.Server
	priv   *rsa.PrivateKey
	kid    string

	mu            sync.Mutex
	expectedChall map[string]string // code -> code_challenge
	codeClaims    map[string]map[string]any
}

func newMockOIDCServer(t *testing.T) *mockOIDCServer {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	m := &mockOIDCServer{
		priv:          priv,
		kid:           "mock-rsa-1",
		expectedChall: map[string]string{},
		codeClaims:    map[string]map[string]any{},
	}

	m.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":                 m.server.URL,
				"authorization_endpoint": m.server.URL + "/authorize",
				"token_endpoint":         m.server.URL + "/token",
				"jwks_uri":               m.server.URL + "/jwks",
				"end_session_endpoint":   m.server.URL + "/logout",
			})
		case "/jwks":
			eBytes := big.NewInt(int64(m.priv.PublicKey.E)).Bytes()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"keys": []map[string]any{{
					"kty": "RSA",
					"use": "sig",
					"alg": "RS256",
					"kid": m.kid,
					"n":   base64.RawURLEncoding.EncodeToString(m.priv.PublicKey.N.Bytes()),
					"e":   base64.RawURLEncoding.EncodeToString(eBytes),
				}},
			})
		case "/token":
			if err := r.ParseForm(); err != nil {
				http.Error(w, "bad form", http.StatusBadRequest)
				return
			}
			code := r.FormValue("code")
			verifier := r.FormValue("code_verifier")
			m.mu.Lock()
			wantChall, ok := m.expectedChall[code]
			claims := m.codeClaims[code]
			delete(m.expectedChall, code)
			delete(m.codeClaims, code)
			m.mu.Unlock()
			if !ok {
				http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
				return
			}
			sum := sha256.Sum256([]byte(verifier))
			gotChall := base64.RawURLEncoding.EncodeToString(sum[:])
			if gotChall != wantChall {
				http.Error(w, `{"error":"invalid_grant","error_description":"pkce mismatch"}`, http.StatusBadRequest)
				return
			}
			idToken := m.signJWT(t, claims)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "mock-access-token",
				"token_type":   "Bearer",
				"expires_in":   3600,
				"id_token":     idToken,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(m.server.Close)
	return m
}

func (m *mockOIDCServer) issueCode(code, challenge string, claims map[string]any) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.expectedChall[code] = challenge
	m.codeClaims[code] = claims
}

func (m *mockOIDCServer) signJWT(t *testing.T, claims map[string]any) string {
	t.Helper()
	hdr, _ := json.Marshal(map[string]any{"alg": "RS256", "typ": "JWT", "kid": m.kid})
	pay, _ := json.Marshal(claims)
	input := base64.RawURLEncoding.EncodeToString(hdr) + "." + base64.RawURLEncoding.EncodeToString(pay)
	sum := sha256.Sum256([]byte(input))
	sig, err := rsa.SignPKCS1v15(rand.Reader, m.priv, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatalf("sign jwt: %v", err)
	}
	return input + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func setupOIDCEnv(t *testing.T, appEnv, authMode string, mock *mockOIDCServer, allowedDomains []string) *testEnv {
	t.Helper()
	cfg := &config.Config{
		AppEnv:                appEnv,
		AuthMode:              authMode,
		OIDCProviderName:      "Snowflake SSO",
		OIDCIssuer:            mock.server.URL,
		OIDCClientID:          "lensadata-test-client",
		OIDCClientSecret:      "mock-client-secret",
		OIDCRedirectURI:       "http://localhost:3000/api/v1/auth/callback",
		OIDCScopes:            "openid profile email",
		OIDCLogoutURL:         mock.server.URL + "/logout",
		OIDCEmailClaim:        "email",
		OIDCNameClaim:         "name",
		OIDCGroupsClaim:       "groups",
		OIDCAllowedDomains:    allowedDomains,
		HTTPAddr:              ":0",
		LogLevel:              "error",
		DatabaseURL:           testDatabaseURL(t),
		SessionSecret:         "integration-test-session-secret-0123456789",
		SessionTTL:            time.Hour,
		CookieSecure:          false,
		IngestionServiceToken: testServiceToken,
		IngestionWorkerURL:    "http://127.0.0.1:1",
		UploadsDir:            t.TempDir(),
	}
	ctx := context.Background()
	pool, err := database.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		t.Fatalf("connect db: %v", err)
	}
	t.Cleanup(pool.Close)

	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	signer := auth.NewSigner(cfg.SessionSecret, cfg.SessionTTL)
	loader := auth.NewLoader(pool)
	oidcClient := auth.NewOIDCClient(auth.OIDCConfig{
		Issuer:         cfg.OIDCIssuer,
		ClientID:       cfg.OIDCClientID,
		ClientSecret:   cfg.OIDCClientSecret,
		RedirectURI:    cfg.OIDCRedirectURI,
		Scopes:         cfg.OIDCScopes,
		EmailClaim:     cfg.OIDCEmailClaim,
		NameClaim:      cfg.OIDCNameClaim,
		GroupsClaim:    cfg.OIDCGroupsClaim,
		AllowedDomains: cfg.OIDCAllowedDomains,
		HTTPClient:     mock.server.Client(),
	})

	server := httpapi.NewServer(httpapi.Deps{
		Config:     cfg,
		Pool:       pool,
		Signer:     signer,
		Loader:     loader,
		OIDCClient: oidcClient,
		Logger:     logger,
	})
	authMW := &auth.Middleware{Signer: signer, Loader: loader}
	r := chi.NewRouter()
	r.Use(httpapi.RequestIDMiddleware)
	r.Use(httpapi.RecoverMiddleware(logger))
	server.Routes(r, authMW)
	return &testEnv{t: t, router: r, pool: pool, cfg: cfg}
}

func startMockOIDCLogin(t *testing.T, env *testEnv, returnTo string) (state, nonce, challenge string) {
	t.Helper()
	path := "/api/v1/auth/login"
	if returnTo != "" {
		path += "?return_to=" + url.QueryEscape(returnTo)
	}
	rec := env.do(http.MethodGet, path, nil, nil, nil)
	if rec.Code != http.StatusFound {
		t.Fatalf("GET %s = %d, want 302 (body %s)", path, rec.Code, rec.Body.String())
	}
	loc := rec.Header().Get("Location")
	u, err := url.Parse(loc)
	if err != nil {
		t.Fatalf("parse Location %q: %v", loc, err)
	}
	q := u.Query()
	if q.Get("code_challenge_method") != "S256" {
		t.Fatalf("code_challenge_method = %q, want S256", q.Get("code_challenge_method"))
	}
	state = q.Get("state")
	nonce = q.Get("nonce")
	challenge = q.Get("code_challenge")
	if state == "" || nonce == "" || challenge == "" {
		t.Fatalf("missing state/nonce/code_challenge in %q", loc)
	}
	return state, nonce, challenge
}

func TestM4_OIDC_FullFlow_Replay_Domain_Inactive_Placeholder_ProdFailClosed(t *testing.T) {
	mock := newMockOIDCServer(t)
	env := setupOIDCEnv(t, "production", "oidc", mock, []string{"amman.co.id"})
	ctx := context.Background()

	// Ensure no stale default role interferes with the zero-binding provisioning check,
	// and restore/cleanup after the test.
	var prevDefaultID *string
	_ = env.pool.QueryRow(ctx, `SELECT id::text FROM roles WHERE is_default = TRUE LIMIT 1`).Scan(&prevDefaultID)
	_, _ = env.pool.Exec(ctx, `UPDATE roles SET is_default = FALSE WHERE is_default = TRUE`)

	// Cleanup any synthetic test users & oauth states created by this test.
	t.Cleanup(func() {
		_, _ = env.pool.Exec(context.Background(), `DELETE FROM users WHERE email LIKE 'm4test-%@amman.co.id' OR email = 'm4test-ph@placeholder.local'`)
		_, _ = env.pool.Exec(context.Background(), `DELETE FROM auth_oauth_states`)
		if prevDefaultID != nil && *prevDefaultID != "" {
			_, _ = env.pool.Exec(context.Background(), `UPDATE roles SET is_default = TRUE WHERE id = $1::uuid`, *prevDefaultID)
		}
	})

	// 1. /auth/providers reflects production OIDC mode.
	rec := env.do(http.MethodGet, "/api/v1/auth/providers", nil, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /auth/providers = %d", rec.Code)
	}
	var prov struct {
		DevEnabled       bool   `json:"dev_enabled"`
		OIDCEnabled      bool   `json:"oidc_enabled"`
		OIDCProviderName string `json:"oidc_provider_name"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &prov); err != nil {
		t.Fatalf("decode providers: %v", err)
	}
	if prov.DevEnabled || !prov.OIDCEnabled || prov.OIDCProviderName != "Snowflake SSO" {
		t.Fatalf("unexpected providers: %+v", prov)
	}

	// 2. Production fail-closed: dev endpoints return 404.
	if rec := env.do(http.MethodGet, "/api/v1/auth/dev-users", nil, nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("prod /auth/dev-users = %d, want 404", rec.Code)
	}
	if rec := env.do(http.MethodPost, "/api/v1/auth/dev-login", map[string]string{"email": "admin@lensadata.local"}, nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("prod /auth/dev-login = %d, want 404", rec.Code)
	}

	// 3. Full OIDC login -> callback -> cookie -> /api/v1/me (new user with 0 permissions).
	state, nonce, challenge := startMockOIDCLogin(t, env, "/marketplace")
	newEmail := "m4test-new@amman.co.id"
	mock.issueCode("code-new-1", challenge, map[string]any{
		"iss":            mock.server.URL,
		"sub":            "sub-m4-new-1",
		"aud":            "lensadata-test-client",
		"nonce":          nonce,
		"exp":            time.Now().UTC().Add(10 * time.Minute).Unix(),
		"email":          newEmail,
		"email_verified": true,
		"name":           "M4 New User",
		"groups":         []string{"amman-business"},
	})
	cbRec := env.do(http.MethodGet, "/api/v1/auth/callback?code=code-new-1&state="+url.QueryEscape(state), nil, nil, nil)
	if cbRec.Code != http.StatusFound || cbRec.Header().Get("Location") != "/marketplace" {
		t.Fatalf("callback = %d loc=%q body=%s", cbRec.Code, cbRec.Header().Get("Location"), cbRec.Body.String())
	}
	cookies := cbRec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatalf("expected session cookie after OIDC callback")
	}

	meRec := env.do(http.MethodGet, "/api/v1/me", nil, cookies, nil)
	if meRec.Code != http.StatusOK {
		t.Fatalf("GET /me = %d %s", meRec.Code, meRec.Body.String())
	}
	var me struct {
		User struct {
			Email        string `json:"email"`
			DisplayName  string `json:"display_name"`
			AuthProvider string `json:"auth_provider"`
		} `json:"user"`
		Roles       []string `json:"roles"`
		Permissions []string `json:"permissions"`
	}
	if err := json.Unmarshal(meRec.Body.Bytes(), &me); err != nil {
		t.Fatalf("decode me: %v", err)
	}
	if me.User.Email != newEmail || me.User.AuthProvider != "oidc" {
		t.Fatalf("unexpected /me user: %+v", me.User)
	}
	if len(me.Roles) != 0 || len(me.Permissions) != 0 {
		t.Fatalf("new OIDC user must have zero roles/permissions, got roles=%v perms=%v", me.Roles, me.Permissions)
	}

	// 4. State replay is rejected and sets no session cookie.
	replayRec := env.do(http.MethodGet, "/api/v1/auth/callback?code=code-new-1&state="+url.QueryEscape(state), nil, nil, map[string]string{"Accept": "application/json"})
	if replayRec.Code != http.StatusUnauthorized {
		t.Fatalf("state replay = %d, want 401", replayRec.Code)
	}
	if len(replayRec.Result().Cookies()) != 0 {
		t.Fatalf("state replay must not set session cookie")
	}

	// 5. Disallowed email domain is rejected & audited.
	state2, nonce2, chall2 := startMockOIDCLogin(t, env, "/")
	mock.issueCode("code-bad-domain", chall2, map[string]any{
		"iss":            mock.server.URL,
		"sub":            "sub-m4-gmail",
		"aud":            "lensadata-test-client",
		"nonce":          nonce2,
		"exp":            time.Now().UTC().Add(10 * time.Minute).Unix(),
		"email":          "outsider@gmail.com",
		"email_verified": true,
		"name":           "Outsider",
	})
	domRec := env.do(http.MethodGet, "/api/v1/auth/callback?code=code-bad-domain&state="+url.QueryEscape(state2), nil, nil, nil)
	if domRec.Code != http.StatusFound || !strings.Contains(domRec.Header().Get("Location"), "error=unauthorized_domain") {
		t.Fatalf("disallowed domain = %d loc=%q", domRec.Code, domRec.Header().Get("Location"))
	}
	var auditCnt int
	if err := env.pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action='auth.oidc_login_failed' AND metadata->>'reason'='unauthorized_domain'`).Scan(&auditCnt); err != nil || auditCnt == 0 {
		t.Fatalf("expected unauthorized_domain audit log, count=%d err=%v", auditCnt, err)
	}

	// 6. Inactive user is rejected.
	if _, err := env.pool.Exec(ctx, `
		INSERT INTO users (email, display_name, oidc_subject, is_active, auth_provider)
		VALUES ('m4test-inactive@amman.co.id', 'Inactive User', 'sub-m4-inactive', false, 'oidc')
		ON CONFLICT (email) DO UPDATE SET is_active = false, oidc_subject = 'sub-m4-inactive'`); err != nil {
		t.Fatalf("seed inactive user: %v", err)
	}
	state3, nonce3, chall3 := startMockOIDCLogin(t, env, "/")
	mock.issueCode("code-inactive", chall3, map[string]any{
		"iss":   mock.server.URL,
		"sub":   "sub-m4-inactive",
		"aud":   "lensadata-test-client",
		"nonce": nonce3,
		"exp":   time.Now().UTC().Add(10 * time.Minute).Unix(),
		"email": "m4test-inactive@amman.co.id",
		"name":  "Inactive User",
	})
	inactRec := env.do(http.MethodGet, "/api/v1/auth/callback?code=code-inactive&state="+url.QueryEscape(state3), nil, nil, map[string]string{"Accept": "application/json"})
	if inactRec.Code != http.StatusForbidden {
		t.Fatalf("inactive user = %d, want 403 (body %s)", inactRec.Code, inactRec.Body.String())
	}

	// 7. Placeholder user (@placeholder.local) is NEVER auto-merged.
	envNoDomainLimit := setupOIDCEnv(t, "development", "both", mock, nil)
	if _, err := envNoDomainLimit.pool.Exec(ctx, `
		INSERT INTO users (email, display_name, is_active, auth_provider)
		VALUES ('m4test-ph@placeholder.local', 'Placeholder Owner', true, 'local')
		ON CONFLICT (email) DO NOTHING`); err != nil {
		t.Fatalf("seed placeholder user: %v", err)
	}
	state4, nonce4, chall4 := startMockOIDCLogin(t, envNoDomainLimit, "/")
	mock.issueCode("code-placeholder", chall4, map[string]any{
		"iss":   mock.server.URL,
		"sub":   "sub-m4-ph",
		"aud":   "lensadata-test-client",
		"nonce": nonce4,
		"exp":   time.Now().UTC().Add(10 * time.Minute).Unix(),
		"email": "m4test-ph@placeholder.local",
		"name":  "Attacker",
	})
	phRec := envNoDomainLimit.do(http.MethodGet, "/api/v1/auth/callback?code=code-placeholder&state="+url.QueryEscape(state4), nil, nil, map[string]string{"Accept": "application/json"})
	if phRec.Code != http.StatusConflict {
		t.Fatalf("placeholder conflict = %d, want 409 (body %s)", phRec.Code, phRec.Body.String())
	}
	var linkedSub *string
	if err := envNoDomainLimit.pool.QueryRow(ctx, `SELECT oidc_subject FROM users WHERE email = 'm4test-ph@placeholder.local'`).Scan(&linkedSub); err != nil {
		t.Fatalf("check placeholder: %v", err)
	}
	if linkedSub != nil {
		t.Fatalf("placeholder user must never be auto-linked, got oidc_subject=%q", *linkedSub)
	}

	// 8. Logout clears cookie, writes audit log, and returns 200 with logout_url.
	logoutRec := env.do(http.MethodPost, "/api/v1/auth/logout", nil, cookies, nil)
	if logoutRec.Code != http.StatusOK {
		t.Fatalf("POST /auth/logout = %d, want 200", logoutRec.Code)
	}
	var logoutResp struct {
		OK        bool   `json:"ok"`
		LogoutURL string `json:"logout_url"`
	}
	if err := json.Unmarshal(logoutRec.Body.Bytes(), &logoutResp); err != nil {
		t.Fatalf("decode logout: %v", err)
	}
	if !logoutResp.OK || logoutResp.LogoutURL != mock.server.URL+"/logout" {
		t.Fatalf("unexpected logout response: %+v", logoutResp)
	}
}

func TestDefaultRole_SingleDefaultEnforced_And_OIDCAutoAssign(t *testing.T) {
	mock := newMockOIDCServer(t)
	env := setupOIDCEnv(t, "development", "both", mock, []string{"amman.co.id"})
	ctx := context.Background()

	// Preserve any pre-existing default role in dev DB and clean up all test records afterwards.
	var prevDefaultID *string
	_ = env.pool.QueryRow(ctx, `SELECT id::text FROM roles WHERE is_default = TRUE LIMIT 1`).Scan(&prevDefaultID)
	t.Cleanup(func() {
		_, _ = env.pool.Exec(context.Background(), `DELETE FROM users WHERE email LIKE 'defrole-%@amman.co.id'`)
		_, _ = env.pool.Exec(context.Background(), `DELETE FROM roles WHERE name IN ('new_user_def_test', 'new_user_alt_test')`)
		_, _ = env.pool.Exec(context.Background(), `UPDATE roles SET is_default = FALSE WHERE is_default = TRUE`)
		if prevDefaultID != nil && *prevDefaultID != "" {
			_, _ = env.pool.Exec(context.Background(), `UPDATE roles SET is_default = TRUE WHERE id = $1::uuid`, *prevDefaultID)
		}
		_, _ = env.pool.Exec(context.Background(), `DELETE FROM auth_oauth_states`)
	})

	admin := env.login("admin@lensadata.local")

	// 1. Admin creates a custom role "new_user_def_test" with ONLY marketplace:read and is_default=true.
	c1 := env.do(http.MethodPost, "/api/v1/admin/roles", map[string]any{
		"name":        "new_user_def_test",
		"description": "Default role for newly logged-in SSO users",
		"permissions": []string{"marketplace:read"},
		"is_default":  true,
	}, admin, nil)
	if c1.Code != http.StatusCreated {
		t.Fatalf("create default role = %d %s", c1.Code, c1.Body.String())
	}
	var role1 struct {
		ID        string `json:"id"`
		Name      string `json:"name"`
		IsDefault bool   `json:"is_default"`
	}
	_ = json.Unmarshal(c1.Body.Bytes(), &role1)
	if !role1.IsDefault {
		t.Fatalf("expected role1.is_default=true, got false")
	}

	// 2. Built-in admin role CANNOT be set as default (409 Conflict).
	var adminRoleID string
	if err := env.pool.QueryRow(ctx, `SELECT id::text FROM roles WHERE name = 'admin'`).Scan(&adminRoleID); err != nil {
		t.Fatalf("lookup admin role: %v", err)
	}
	if rec := env.do(http.MethodPatch, "/api/v1/admin/roles/"+adminRoleID, map[string]any{"is_default": true}, admin, nil); rec.Code != http.StatusConflict {
		t.Fatalf("set admin as default = %d, want 409", rec.Code)
	}

	// 3. Setting another role as default automatically clears the previous default (max 1 default enforced).
	c2 := env.do(http.MethodPost, "/api/v1/admin/roles", map[string]any{
		"name":        "new_user_alt_test",
		"description": "Alternate default",
		"permissions": []string{"catalog:read"},
		"is_default":  true,
	}, admin, nil)
	if c2.Code != http.StatusCreated {
		t.Fatalf("create alt default role = %d %s", c2.Code, c2.Body.String())
	}
	var defCnt int
	if err := env.pool.QueryRow(ctx, `SELECT count(*) FROM roles WHERE is_default = TRUE`).Scan(&defCnt); err != nil || defCnt != 1 {
		t.Fatalf("expected exactly 1 default role, got %d (err=%v)", defCnt, err)
	}

	// Switch default back to role1 (marketplace:read only).
	if rec := env.do(http.MethodPatch, "/api/v1/admin/roles/"+role1.ID, map[string]any{"is_default": true}, admin, nil); rec.Code != http.StatusOK {
		t.Fatalf("switch default back to role1 = %d %s", rec.Code, rec.Body.String())
	}

	// 4. Brand-new OIDC user logs in -> automatically receives new_user_def_test!
	state, nonce, challenge := startMockOIDCLogin(t, env, "/marketplace")
	mock.issueCode("code-def-1", challenge, map[string]any{
		"iss":            mock.server.URL,
		"sub":            "sub-def-user-1",
		"aud":            "lensadata-test-client",
		"nonce":          nonce,
		"exp":            time.Now().UTC().Add(10 * time.Minute).Unix(),
		"email":          "defrole-user1@amman.co.id",
		"email_verified": true,
		"name":           "Default Role User",
	})
	cb1 := env.do(http.MethodGet, "/api/v1/auth/callback?code=code-def-1&state="+url.QueryEscape(state), nil, nil, nil)
	if cb1.Code != http.StatusFound {
		t.Fatalf("oidc callback with default role = %d %s", cb1.Code, cb1.Body.String())
	}
	userCookies := cb1.Result().Cookies()

	meRec := env.do(http.MethodGet, "/api/v1/me", nil, userCookies, nil)
	if meRec.Code != http.StatusOK {
		t.Fatalf("GET /me = %d", meRec.Code)
	}
	var me struct {
		Roles       []string `json:"roles"`
		Permissions []string `json:"permissions"`
	}
	_ = json.Unmarshal(meRec.Body.Bytes(), &me)
	if len(me.Roles) != 1 || me.Roles[0] != "new_user_def_test" || len(me.Permissions) != 1 || me.Permissions[0] != "marketplace:read" {
		t.Fatalf("expected auto-assigned new_user_def_test (marketplace:read), got roles=%v perms=%v", me.Roles, me.Permissions)
	}
	// Allowed: Marketplace products list (200); Denied: Catalog assets (403) and Marketplace lineage (403).
	if rec := env.do(http.MethodGet, "/api/v1/marketplace/products", nil, userCookies, nil); rec.Code != http.StatusOK {
		t.Fatalf("new user GET /marketplace/products = %d, want 200", rec.Code)
	}
	if rec := env.do(http.MethodGet, "/api/v1/catalog/assets", nil, userCookies, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("new user GET /catalog/assets = %d, want 403", rec.Code)
	}
	if rec := env.do(http.MethodGet, "/api/v1/marketplace/products/any-slug/lineage", nil, userCookies, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("new user GET /marketplace/lineage without perm = %d, want 403", rec.Code)
	}

	// Verify audit log recorded default_role.
	var provAuditCnt int
	if err := env.pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action='auth.oidc_provisioned' AND metadata->>'default_role'='new_user_def_test'`).Scan(&provAuditCnt); err != nil || provAuditCnt == 0 {
		t.Fatalf("expected auth.oidc_provisioned audit log with default_role, count=%d err=%v", provAuditCnt, err)
	}

	// 5. Unset default role -> subsequent brand-new OIDC user gets 0 permissions (403 on Marketplace too).
	if rec := env.do(http.MethodPatch, "/api/v1/admin/roles/"+role1.ID, map[string]any{"is_default": false}, admin, nil); rec.Code != http.StatusOK {
		t.Fatalf("unset default role = %d %s", rec.Code, rec.Body.String())
	}
	state2, nonce2, chall2 := startMockOIDCLogin(t, env, "/")
	mock.issueCode("code-def-2", chall2, map[string]any{
		"iss":            mock.server.URL,
		"sub":            "sub-def-user-2",
		"aud":            "lensadata-test-client",
		"nonce":          nonce2,
		"exp":            time.Now().UTC().Add(10 * time.Minute).Unix(),
		"email":          "defrole-user2@amman.co.id",
		"email_verified": true,
		"name":           "No Default User",
	})
	cb2 := env.do(http.MethodGet, "/api/v1/auth/callback?code=code-def-2&state="+url.QueryEscape(state2), nil, nil, nil)
	if cb2.Code != http.StatusFound {
		t.Fatalf("oidc callback without default role = %d", cb2.Code)
	}
	if rec := env.do(http.MethodGet, "/api/v1/marketplace/products", nil, cb2.Result().Cookies(), nil); rec.Code != http.StatusForbidden {
		t.Fatalf("user with no default role GET /marketplace/products = %d, want 403", rec.Code)
	}
}
