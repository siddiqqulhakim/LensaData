package httpapi

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"lensadata/backend/internal/auth"
)

func TestSecurityHeadersMiddleware(t *testing.T) {
	h := SecurityHeadersMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	for k, want := range map[string]string{
		"X-Content-Type-Options":       "nosniff",
		"X-Frame-Options":              "DENY",
		"Referrer-Policy":              "strict-origin-when-cross-origin",
		"Cross-Origin-Resource-Policy": "same-origin",
		"Cross-Origin-Opener-Policy":   "same-origin",
		"Cache-Control":                "no-store",
	} {
		if got := rec.Header().Get(k); got != want {
			t.Errorf("header %s = %q, want %q", k, got, want)
		}
	}
}

func TestCSRFOriginMiddleware(t *testing.T) {
	okHandler := CSRFOriginMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// Cross-site POST with session cookie must be rejected.
	req := httptest.NewRequest(http.MethodPost, "http://lensadata.local/api/v1/admin/nuke", bytes.NewBufferString(`{"confirm":"NUKE"}`))
	req.Host = "lensadata.local"
	req.AddCookie(&http.Cookie{Name: auth.CookieName, Value: "signed-session"})
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec := httptest.NewRecorder()
	okHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-site POST = %d, want 403", rec.Code)
	}

	// Mismatched Origin header with session cookie must be rejected.
	req2 := httptest.NewRequest(http.MethodPost, "http://lensadata.local/api/v1/admin/users", nil)
	req2.Host = "lensadata.local"
	req2.AddCookie(&http.Cookie{Name: auth.CookieName, Value: "signed-session"})
	req2.Header.Set("Origin", "https://evil.example.com")
	rec2 := httptest.NewRecorder()
	okHandler.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusForbidden {
		t.Fatalf("mismatched Origin POST = %d, want 403", rec2.Code)
	}

	// Same-origin POST with session cookie passes.
	req3 := httptest.NewRequest(http.MethodPost, "http://lensadata.local/api/v1/admin/users", nil)
	req3.Host = "lensadata.local"
	req3.AddCookie(&http.Cookie{Name: auth.CookieName, Value: "signed-session"})
	req3.Header.Set("Origin", "http://lensadata.local")
	req3.Header.Set("Sec-Fetch-Site", "same-origin")
	rec3 := httptest.NewRecorder()
	okHandler.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusOK {
		t.Fatalf("same-origin POST = %d, want 200", rec3.Code)
	}

	// Spoofed X-Forwarded-Host matching an attacker Origin must be rejected by default.
	req4 := httptest.NewRequest(http.MethodPost, "http://lensadata.local/api/v1/admin/users", nil)
	req4.Host = "lensadata.local"
	req4.AddCookie(&http.Cookie{Name: auth.CookieName, Value: "signed-session"})
	req4.Header.Set("Origin", "https://evil.example.com")
	req4.Header.Set("X-Forwarded-Host", "evil.example.com")
	rec4 := httptest.NewRecorder()
	okHandler.ServeHTTP(rec4, req4)
	if rec4.Code != http.StatusForbidden {
		t.Fatalf("spoofed X-Forwarded-Host POST = %d, want 403", rec4.Code)
	}

	// Same-origin POST still passes when an untrusted X-Forwarded-Host is present.
	req5 := httptest.NewRequest(http.MethodPost, "http://lensadata.local/api/v1/admin/users", nil)
	req5.Host = "lensadata.local"
	req5.AddCookie(&http.Cookie{Name: auth.CookieName, Value: "signed-session"})
	req5.Header.Set("Origin", "http://lensadata.local")
	req5.Header.Set("X-Forwarded-Host", "untrusted.example.com")
	rec5 := httptest.NewRecorder()
	okHandler.ServeHTTP(rec5, req5)
	if rec5.Code != http.StatusOK {
		t.Fatalf("same-origin POST with untrusted X-Forwarded-Host = %d, want 200", rec5.Code)
	}

	// Trusted-proxy mode honors X-Forwarded-Host when explicitly opted in.
	trustedHandler := CSRFOriginMiddlewareWithOptions(true)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	req6 := httptest.NewRequest(http.MethodPost, "http://api:8080/api/v1/admin/users", nil)
	req6.Host = "api:8080"
	req6.AddCookie(&http.Cookie{Name: auth.CookieName, Value: "signed-session"})
	req6.Header.Set("Origin", "https://catalog.example.com")
	req6.Header.Set("X-Forwarded-Host", "catalog.example.com, internal.proxy")
	rec6 := httptest.NewRecorder()
	trustedHandler.ServeHTTP(rec6, req6)
	if rec6.Code != http.StatusOK {
		t.Fatalf("trusted-proxy X-Forwarded-Host POST = %d, want 200", rec6.Code)
	}

	// Same-origin POST on non-default port (e.g. Docker Compose http://localhost:3000) passes when Host preserves port.
	req7 := httptest.NewRequest(http.MethodPost, "http://localhost:3000/api/v1/services/test", nil)
	req7.Host = "localhost:3000"
	req7.AddCookie(&http.Cookie{Name: auth.CookieName, Value: "signed-session"})
	req7.Header.Set("Origin", "http://localhost:3000")
	req7.Header.Set("Sec-Fetch-Site", "same-origin")
	rec7 := httptest.NewRecorder()
	okHandler.ServeHTTP(rec7, req7)
	if rec7.Code != http.StatusOK {
		t.Fatalf("same-origin localhost:3000 POST = %d, want 200", rec7.Code)
	}

	// Default HTTPS port :443 matches Host without explicit port.
	req8 := httptest.NewRequest(http.MethodPost, "https://lensadata.local/api/v1/services/test", nil)
	req8.Host = "lensadata.local"
	req8.AddCookie(&http.Cookie{Name: auth.CookieName, Value: "signed-session"})
	req8.Header.Set("Origin", "https://lensadata.local:443")
	rec8 := httptest.NewRecorder()
	okHandler.ServeHTTP(rec8, req8)
	if rec8.Code != http.StatusOK {
		t.Fatalf("same-origin https default port POST = %d, want 200", rec8.Code)
	}
}

func TestDefaultMaxBodyBytesMiddleware(t *testing.T) {
	h := DefaultMaxBodyBytesMiddleware(64)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buf := make([]byte, 128)
		_, err := r.Body.Read(buf)
		if err != nil {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))

	// Oversized request on standard JSON route is capped.
	req := httptest.NewRequest(http.MethodPost, "/api/v1/services", bytes.NewReader(bytes.Repeat([]byte("a"), 120)))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized JSON route = %d, want 413", rec.Code)
	}

	// Dedicated upload route bypasses default 64-byte cap (uses its own MaxBytesReader).
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/ingestion/dbt/upload", bytes.NewReader(bytes.Repeat([]byte("a"), 120)))
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("upload route = %d, want 200", rec2.Code)
	}
}
