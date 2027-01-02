package httpapi

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"lensadata/backend/internal/auth"
	"lensadata/backend/internal/authz"
	"lensadata/backend/internal/config"
)

func TestHandleAdminNuke_ProductionGuard(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	uid := uuid.New()
	adminUser := &auth.DBUser{
		ID:       uid,
		Email:    "admin@lensadata.local",
		IsActive: true,
		Subject: authz.User{
			ID:       uid,
			Email:    "admin@lensadata.local",
			Bindings: []authz.Binding{{Role: "admin"}},
			RolePermissions: map[string][]string{
				"admin": {"admin:manage", "system:nuke"},
			},
		},
	}

	t.Run("disabled in production by default returns 403 on handler", func(t *testing.T) {
		srv := NewServer(Deps{
			Config: &config.Config{AppEnv: "production", AllowAdminNuke: false},
			Logger: logger,
		})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/nuke", bytes.NewBufferString(`{"confirm":"NUKE"}`))
		req = req.WithContext(auth.WithUser(req.Context(), adminUser))
		rec := httptest.NewRecorder()
		srv.handleAdminNuke(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("handleAdminNuke in production = %d, want 403", rec.Code)
		}
	})

	t.Run("route not mounted in production by default returns 404", func(t *testing.T) {
		srv := NewServer(Deps{
			Config: &config.Config{AppEnv: "production", AllowAdminNuke: false},
			Logger: logger,
		})
		r := chi.NewRouter()
		srv.Routes(r, &auth.Middleware{})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/nuke", bytes.NewBufferString(`{"confirm":"NUKE"}`))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("POST /api/v1/admin/nuke in production = %d, want 404", rec.Code)
		}
	})

	t.Run("enabled in production when ALLOW_ADMIN_NUKE=true reaches validation", func(t *testing.T) {
		srv := NewServer(Deps{
			Config: &config.Config{AppEnv: "production", AllowAdminNuke: true},
			Logger: logger,
		})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/nuke", bytes.NewBufferString(`{"confirm":"WRONG"}`))
		req = req.WithContext(auth.WithUser(req.Context(), adminUser))
		rec := httptest.NewRecorder()
		srv.handleAdminNuke(rec, req)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("handleAdminNuke with ALLOW_ADMIN_NUKE=true wrong confirm = %d, want 422", rec.Code)
		}
	})
}
