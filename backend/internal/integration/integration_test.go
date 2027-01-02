package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"lensadata/backend/internal/auth"
	"lensadata/backend/internal/config"
	"lensadata/backend/internal/database"
	"lensadata/backend/internal/httpapi"
	"lensadata/backend/internal/jobs"
)

const testServiceToken = "test-ingestion-service-token"

var seededViewerPerms = []string{
	"metadata:read",
	"catalog:read", "catalog:lineage:read", "catalog:security:read", "catalog:profile:read",
	"catalog:sample_data:read", "catalog:sample_queries:read", "asset_docs:read",
	"marketplace:read", "marketplace:sample_data:read", "marketplace:lineage:read", "marketplace_docs:read",
	"quality:read",
	"domains:read", "glossary:read", "tags:read", "approvals:read", "scorecard:read",
}

// TestMain snapshots the built-in viewer role's permissions before running integration tests
// and restores them afterward, so manual role customization in a developer's local database
// neither breaks integration tests nor gets overwritten by running tests.
func TestMain(m *testing.M) {
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		dbURL = os.Getenv("DATABASE_URL")
	}
	var restore func()
	if dbURL != "" {
		ctx := context.Background()
		if pool, err := database.Connect(ctx, dbURL); err == nil {
			var viewerID string
			var prevPerms []string
			if err := pool.QueryRow(ctx, `
				SELECT r.id::text,
				       COALESCE(array_agg(p.code) FILTER (WHERE p.code IS NOT NULL), '{}')::text[]
				FROM roles r
				LEFT JOIN role_permissions rp ON rp.role_id = r.id
				LEFT JOIN permissions p ON p.id = rp.permission_id
				WHERE r.name = 'viewer'
				GROUP BY r.id`).Scan(&viewerID, &prevPerms); err == nil && viewerID != "" {
				_, _ = pool.Exec(ctx, `
					INSERT INTO role_permissions (role_id, permission_id)
					SELECT $1::uuid, p.id FROM permissions p WHERE p.code = ANY($2::text[])
					ON CONFLICT DO NOTHING`, viewerID, seededViewerPerms)
				restore = func() {
					rctx := context.Background()
					_, _ = pool.Exec(rctx, `DELETE FROM role_permissions WHERE role_id = $1::uuid`, viewerID)
					if len(prevPerms) > 0 {
						_, _ = pool.Exec(rctx, `
							INSERT INTO role_permissions (role_id, permission_id)
							SELECT $1::uuid, p.id FROM permissions p WHERE p.code = ANY($2::text[])
							ON CONFLICT DO NOTHING`, viewerID, prevPerms)
					}
					pool.Close()
				}
			} else {
				pool.Close()
			}
		}
	}
	code := m.Run()
	if restore != nil {
		restore()
	}
	os.Exit(code)
}

type testEnv struct {
	t      *testing.T
	router chi.Router
	pool   *database.Pool
	cfg    *config.Config
}

func testDatabaseURL(t *testing.T) string {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		url = os.Getenv("DATABASE_URL")
	}
	if url == "" {
		t.Skip("TEST_DATABASE_URL/DATABASE_URL not set; skipping integration test")
	}
	return url
}

func setupEnv(t *testing.T, appEnv string) *testEnv {
	t.Helper()
	cfg := &config.Config{
		AppEnv:                appEnv,
		HTTPAddr:              ":0",
		LogLevel:              "error",
		DatabaseURL:           testDatabaseURL(t),
		SessionSecret:         "integration-test-session-secret-0123456789",
		SessionTTL:            time.Hour,
		CookieSecure:          false,
		IngestionServiceToken: testServiceToken,
		IngestionWorkerURL:    "http://127.0.0.1:1",
		UploadsDir:            t.TempDir(),
		VectorSearchEnabled:   true,
		EmbeddingModel:        "sentence-transformers/paraphrase-multilingual-MiniLM-L12-v2",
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
	enqueuer, err := jobs.NewEnqueuer(pool.Pool)
	if err != nil {
		t.Fatalf("new enqueuer: %v", err)
	}
	ingest, err := httpapi.NewIngestionHandler(httpapi.NewAuditWriter(pool), cfg.IngestionServiceToken, logger)
	if err != nil {
		t.Fatalf("new ingestion handler: %v", err)
	}
	server := httpapi.NewServer(httpapi.Deps{
		Config:           cfg,
		Pool:             pool,
		Signer:           signer,
		Loader:           loader,
		Logger:           logger,
		EmbedSyncEnqueue: enqueuer.EnqueueEmbedSync,
		Ingestion: ingest,
		DbtUploadEnqueue:    enqueuer.EnqueueDbtUploadTx,
		SnowflakeRunEnqueue: enqueuer.EnqueueSnowflakeIngestTx,
		PowerbiRunEnqueue:   enqueuer.EnqueuePowerbiIngestTx,
		PingEnqueue: func(ctx context.Context, userID uuid.UUID) (httpapi.PingResult, error) {
			res, err := enqueuer.EnqueuePing(ctx, userID)
			if err != nil {
				return httpapi.PingResult{}, err
			}
			return httpapi.PingResult{JobID: res.JobID, Status: res.Status, EnqueuedAt: res.EnqueuedAt}, nil
		},
	})

	authMW := &auth.Middleware{Signer: signer, Loader: loader}
	r := chi.NewRouter()
	r.Use(httpapi.RequestIDMiddleware)
	r.Use(httpapi.RecoverMiddleware(logger))
	server.Routes(r, authMW)

	return &testEnv{t: t, router: r, pool: pool, cfg: cfg}
}

func (e *testEnv) do(method, path string, body any, cookies []*http.Cookie, headers map[string]string) *httptest.ResponseRecorder {
	e.t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if s, ok := body.(string); ok {
			buf.WriteString(s)
		} else {
			if err := json.NewEncoder(&buf).Encode(body); err != nil {
				e.t.Fatalf("encode body: %v", err)
			}
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	return rec
}

func (e *testEnv) login(email string) []*http.Cookie {
	e.t.Helper()
	rec := e.do(http.MethodPost, "/api/v1/auth/dev-login", map[string]string{"email": email}, nil, nil)
	if rec.Code != http.StatusOK {
		e.t.Fatalf("login %s: status %d body %s", email, rec.Code, rec.Body.String())
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 {
		e.t.Fatalf("login %s: no cookies set", email)
	}
	return cookies
}

// --- Tests ---

func TestAuthMiddleware_401WithoutSession(t *testing.T) {
	env := setupEnv(t, "development")
	for _, path := range []string{"/api/v1/me", "/api/v1/admin/overview", "/api/v1/admin/roles"} {
		rec := env.do(http.MethodGet, path, nil, nil, nil)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("GET %s without session: got %d, want 401", path, rec.Code)
		}
	}
	// Body must be the standard error envelope.
	var envl httpapi.ErrorEnvelope
	if err := json.Unmarshal(recBody(t, env.do(http.MethodGet, "/api/v1/me", nil, nil, nil)), &envl); err != nil {
		t.Fatalf("decode error envelope: %v", err)
	}
	if envl.Error.Code != "unauthenticated" {
		t.Errorf("error code = %q, want unauthenticated", envl.Error.Code)
	}
}

func TestAuthMiddleware_403WithoutPermission(t *testing.T) {
	env := setupEnv(t, "development")

	viewer := env.login("viewer@lensadata.local")
	rec := env.do(http.MethodGet, "/api/v1/admin/overview", nil, viewer, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("viewer admin overview: got %d, want 403 (body %s)", rec.Code, rec.Body.String())
	}

	// viewer also lacks ingestion:run
	rec = env.do(http.MethodPost, "/api/v1/jobs/ping", nil, viewer, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("viewer ping: got %d, want 403", rec.Code)
	}

	// norole user has zero permissions (default-deny)
	norole := env.login("norole@lensadata.local")
	rec = env.do(http.MethodGet, "/api/v1/admin/overview", nil, norole, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("norole admin overview: got %d, want 403", rec.Code)
	}
	// but /me is still accessible with empty permissions
	rec = env.do(http.MethodGet, "/api/v1/me", nil, norole, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("norole /me: got %d, want 200", rec.Code)
	}
	var me struct {
		Permissions []string `json:"permissions"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &me); err != nil {
		t.Fatalf("decode me: %v", err)
	}
	if len(me.Permissions) != 0 {
		t.Fatalf("norole permissions = %v, want empty", me.Permissions)
	}
}

func TestAdmin_Authorized(t *testing.T) {
	env := setupEnv(t, "development")
	admin := env.login("admin@lensadata.local")

	for _, path := range []string{
		"/api/v1/admin/overview",
		"/api/v1/admin/users",
		"/api/v1/admin/roles",
		"/api/v1/admin/permissions",
	} {
		rec := env.do(http.MethodGet, path, nil, admin, nil)
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s as admin: got %d, want 200 (body %s)", path, rec.Code, rec.Body.String())
		}
	}

	rec := env.do(http.MethodGet, "/api/v1/admin/roles", nil, admin, nil)
	var rolesResp struct {
		Roles []struct {
			Name        string   `json:"name"`
			Permissions []string `json:"permissions"`
		} `json:"roles"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &rolesResp); err != nil {
		t.Fatalf("decode roles: %v", err)
	}
	found := map[string]bool{}
	for _, r := range rolesResp.Roles {
		found[r.Name] = true
	}
	for _, want := range []string{"viewer", "custodian", "data_steward", "data_owner", "data_engineer", "admin"} {
		if !found[want] {
			t.Errorf("seeded role %q missing from /admin/roles", want)
		}
	}
}

func TestDevLogin_FailClosedOutsideDevelopment(t *testing.T) {
	for _, appEnv := range []string{"production", "staging", "dev"} {
		env := setupEnv(t, appEnv)
		rec := env.do(http.MethodGet, "/api/v1/auth/login", nil, nil, nil)
		if rec.Code != http.StatusNotFound {
			t.Errorf("APP_ENV=%s: GET /auth/login = %d, want 404", appEnv, rec.Code)
		}
		rec = env.do(http.MethodPost, "/api/v1/auth/dev-login", map[string]string{"email": "admin@lensadata.local"}, nil, nil)
		if rec.Code != http.StatusNotFound {
			t.Errorf("APP_ENV=%s: POST /auth/dev-login = %d, want 404", appEnv, rec.Code)
		}
	}
}

func TestMe_RoleBindingsAndDomainPermissions(t *testing.T) {
	env := setupEnv(t, "development")

	// steward is bound to data_steward scoped to mining domain.
	steward := env.login("steward@lensadata.local")
	rec := env.do(http.MethodGet, "/api/v1/me", nil, steward, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("steward /me: %d %s", rec.Code, rec.Body.String())
	}
	var me struct {
		Roles         []string `json:"roles"`
		Permissions   []string `json:"permissions"`
		RoleBindings  []struct {
			Role       string  `json:"role"`
			DomainID   *string `json:"domain_id"`
			DomainSlug *string `json:"domain_slug"`
		} `json:"role_bindings"`
		DomainPermissions []struct {
			DomainSlug  string   `json:"domain_slug"`
			Permissions []string `json:"permissions"`
		} `json:"domain_permissions"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &me); err != nil {
		t.Fatalf("decode me: %v", err)
	}
	if len(me.RoleBindings) != 1 || me.RoleBindings[0].Role != "data_steward" {
		t.Fatalf("steward role_bindings = %+v", me.RoleBindings)
	}
	if me.RoleBindings[0].DomainSlug == nil || *me.RoleBindings[0].DomainSlug != "mining" {
		t.Fatalf("steward binding domain_slug = %v, want mining", me.RoleBindings[0].DomainSlug)
	}
	// No global binding -> global permissions empty.
	if len(me.Permissions) != 0 {
		t.Fatalf("steward global permissions = %v, want empty", me.Permissions)
	}
	// Per-domain: mining has permissions, others don't.
	bySlug := map[string][]string{}
	for _, dp := range me.DomainPermissions {
		bySlug[dp.DomainSlug] = dp.Permissions
	}
	if len(bySlug["mining"]) != 34 {
		t.Errorf("steward mining domain permissions = %d (%v), want 34", len(bySlug["mining"]), bySlug["mining"])
	}
	if len(bySlug["processing"]) != 0 {
		t.Errorf("steward processing domain permissions = %v, want empty", bySlug["processing"])
	}

	// admin has global binding -> permissions in every domain.
	admin := env.login("admin@lensadata.local")
	rec = env.do(http.MethodGet, "/api/v1/me", nil, admin, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin /me: %d", rec.Code)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &me); err != nil {
		t.Fatalf("decode admin me: %v", err)
	}
	for _, dp := range me.DomainPermissions {
		if len(dp.Permissions) != 50 {
			t.Errorf("admin domain %s permissions = %d (%v), want 50", dp.DomainSlug, len(dp.Permissions), dp.Permissions)
		}
	}
}

func TestRiverPing_JobCompleted(t *testing.T) {
	env := setupEnv(t, "development")
	ctx := context.Background()

	// Make sure no leftover workers are running; start our own.
	errCh := make(chan error, 1)
	worker, err := jobs.StartWorker(ctx, env.cfg, env.pool.Pool, slog.New(slog.NewTextHandler(os.Stderr, nil)), errCh)
	if err != nil {
		t.Fatalf("start worker: %v", err)
	}
	defer func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = worker.Stop(stopCtx)
	}()

	admin := env.login("admin@lensadata.local")
	rec := env.do(http.MethodPost, "/api/v1/jobs/ping", nil, admin, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("ping enqueue: %d %s", rec.Code, rec.Body.String())
	}
	var res httpapi.PingResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode ping response: %v", err)
	}
	if res.JobID == 0 {
		t.Fatalf("expected non-zero job id, got %+v", res)
	}

	// Poll river_job until the job status is completed.
	deadline := time.Now().Add(15 * time.Second)
	var state string
	for time.Now().Before(deadline) {
		err := env.pool.QueryRow(ctx, `SELECT state FROM river_job WHERE id = $1`, res.JobID).Scan(&state)
		if err != nil {
			t.Fatalf("query river_job: %v", err)
		}
		if state == "completed" {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	if state != "completed" {
		t.Fatalf("river_job %d state = %q, want completed", res.JobID, state)
	}

	// Audit log row must exist for the enqueue.
	var count int
	if err := env.pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action = 'job.ping.enqueued' AND resource_id = $1`, itoa(res.JobID)).Scan(&count); err != nil {
		t.Fatalf("query audit_logs: %v", err)
	}
	if count == 0 {
		t.Fatalf("expected audit log for ping job %d", res.JobID)
	}
}

func TestIngestion_ServiceTokenAndValidation(t *testing.T) {
	env := setupEnv(t, "development")

	validEvent := map[string]any{
		"event_type": "COMPLETE",
		"event_time": "2026-01-01T00:00:00Z",
		"producer":   "https://lensadata.local/ingestion-worker",
		"run_id":     "test-run-001",
		"job":        map[string]any{"namespace": "mining", "name": "scan.bronze"},
		"inputs":     []any{},
		"outputs":    []any{map[string]any{"namespace": "mining", "name": "eqt"}},
		"metadata":   map[string]any{"row_count": 10},
	}

	// 1. No token -> 401
	rec := env.do(http.MethodPost, "/api/v1/ingestion/events", validEvent, nil, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no token: got %d, want 401", rec.Code)
	}
	// 2. Wrong token -> 401
	rec = env.do(http.MethodPost, "/api/v1/ingestion/events", validEvent, nil, map[string]string{"Authorization": "Bearer wrong-token"})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token: got %d, want 401", rec.Code)
	}
	// 3. Valid token, invalid payload -> 422
	invalid := map[string]any{
		"event_type": "NOT_A_STATE",
		"event_time": "not-a-date",
		"producer":   "",
		"job":        map[string]any{"namespace": "mining"},
	}
	rec = env.do(http.MethodPost, "/api/v1/ingestion/events", invalid, nil, map[string]string{"Authorization": "Bearer " + testServiceToken})
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid payload: got %d, want 422 (body %s)", rec.Code, rec.Body.String())
	}
	var errEnv httpapi.ErrorEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &errEnv); err != nil {
		t.Fatalf("decode 422: %v", err)
	}
	if errEnv.Error.Code != "validation_error" || len(errEnv.Error.Details) == 0 {
		t.Fatalf("expected validation_error with details, got %+v", errEnv)
	}

	// 4. Valid token, valid payload -> 202 + audit_log
	validEvent["run_id"] = "test-run-integration-" + time.Now().Format("150405.000000")
	rec = env.do(http.MethodPost, "/api/v1/ingestion/events", validEvent, nil, map[string]string{"Authorization": "Bearer " + testServiceToken})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("valid payload: got %d, want 202 (body %s)", rec.Code, rec.Body.String())
	}
	var accepted struct {
		Accepted   bool   `json:"accepted"`
		AuditLogID string `json:"audit_log_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &accepted); err != nil {
		t.Fatalf("decode accepted: %v", err)
	}
	if !accepted.Accepted || accepted.AuditLogID == "" {
		t.Fatalf("unexpected accepted response: %+v", accepted)
	}
	var count int
	if err := env.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM audit_logs WHERE id = $1 AND resource_type = 'ingestion_event'`, accepted.AuditLogID).Scan(&count); err != nil {
		t.Fatalf("query audit_logs: %v", err)
	}
	if count != 1 {
		t.Fatalf("audit_log row not found for id %s", accepted.AuditLogID)
	}
}

func TestHealthEndpoints(t *testing.T) {
	env := setupEnv(t, "development")
	if rec := env.do(http.MethodGet, "/healthz", nil, nil, nil); rec.Code != http.StatusOK {
		t.Errorf("/healthz = %d, want 200", rec.Code)
	}
	if rec := env.do(http.MethodGet, "/readyz", nil, nil, nil); rec.Code != http.StatusOK {
		t.Errorf("/readyz = %d, want 200", rec.Code)
	}
}

// --- helpers ---

func recBody(t *testing.T, rec *httptest.ResponseRecorder) []byte {
	t.Helper()
	return rec.Body.Bytes()
}

func itoa(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// avoid unused import
var _ = cookiejar.New
