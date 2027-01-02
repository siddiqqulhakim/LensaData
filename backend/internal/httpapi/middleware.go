package httpapi

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"

	"lensadata/backend/internal/auth"
)

type reqIDKey string

const (
	requestIDKey reqIDKey = "request_id"
	clientIPKey  reqIDKey = "client_ip"
	userAgentKey reqIDKey = "user_agent"
)

// RequestIDMiddleware ensures X-Request-ID is set and stores request metadata
// (request_id, client_ip, user_agent) in context for structured logging and audit logs.
func RequestIDMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-Request-ID")
		if id == "" {
			id = uuid.NewString()
		}
		w.Header().Set("X-Request-ID", id)
		ctx := context.WithValue(r.Context(), requestIDKey, id)
		ctx = context.WithValue(ctx, clientIPKey, extractClientIP(r))
		ua := strings.TrimSpace(r.UserAgent())
		if len(ua) > 512 {
			ua = ua[:512]
		}
		ctx = context.WithValue(ctx, userAgentKey, ua)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func extractClientIP(r *http.Request) string {
	if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
		if idx := strings.Index(xff, ","); idx >= 0 {
			xff = strings.TrimSpace(xff[:idx])
		}
		if xff != "" {
			return xff
		}
	}
	if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
		return xri
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}

// SecurityHeadersMiddleware adds baseline HTTP security headers on all API responses.
func SecurityHeadersMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		if strings.HasPrefix(r.URL.Path, "/api/") && h.Get("Cache-Control") == "" {
			h.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

// CSRFOriginMiddleware defends cookie-authenticated state-changing requests
// against cross-site request forgery by validating Sec-Fetch-Site and Origin.
// By default it compares Origin against r.Host and ignores untrusted
// X-Forwarded-Host headers.
func CSRFOriginMiddleware(next http.Handler) http.Handler {
	return CSRFOriginMiddlewareWithOptions(false)(next)
}

// CSRFOriginMiddlewareWithOptions returns the CSRF Origin/Sec-Fetch-Site
// middleware. Only set trustForwardedHost=true when running behind a trusted
// reverse proxy that strips and overwrites client-supplied X-Forwarded-Host.
func CSRFOriginMiddlewareWithOptions(trustForwardedHost bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method {
			case http.MethodGet, http.MethodHead, http.MethodOptions:
				next.ServeHTTP(w, r)
				return
			}
			// Service-token bearer requests are not browser cookie-authenticated.
			if auth.BearerToken(r) != "" {
				next.ServeHTTP(w, r)
				return
			}
			// Only enforce when a session cookie is present.
			if c, err := r.Cookie(auth.CookieName); err != nil || c.Value == "" {
				next.ServeHTTP(w, r)
				return
			}
			if sfs := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); sfs == "cross-site" {
				WriteError(w, r, http.StatusForbidden, "csrf_rejected", "Cross-site state-changing request rejected")
				return
			}
			if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
				if strings.EqualFold(origin, "null") {
					WriteError(w, r, http.StatusForbidden, "csrf_rejected", "Invalid Origin header")
					return
				}
				u, err := url.Parse(origin)
				originHost := normalizeOriginHost(u)
				expectedHost := normalizeHostDefaultPort(r.Host, u)
				if trustForwardedHost {
					if xfh := strings.TrimSpace(r.Header.Get("X-Forwarded-Host")); xfh != "" {
						if idx := strings.Index(xfh, ","); idx >= 0 {
							xfh = strings.TrimSpace(xfh[:idx])
						}
						if xfh != "" {
							expectedHost = normalizeHostDefaultPort(xfh, u)
						}
					}
				}
				if err != nil || originHost == "" || !strings.EqualFold(originHost, expectedHost) {
					WriteError(w, r, http.StatusForbidden, "csrf_rejected", "Origin mismatch on state-changing request")
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

func normalizeOriginHost(u *url.URL) string {
	if u == nil || u.Host == "" {
		return ""
	}
	return normalizeHostDefaultPort(u.Host, u)
}

func normalizeHostDefaultPort(host string, originURL *url.URL) string {
	h := strings.TrimSpace(host)
	if originURL == nil {
		return h
	}
	switch strings.ToLower(originURL.Scheme) {
	case "http":
		return strings.TrimSuffix(h, ":80")
	case "https":
		return strings.TrimSuffix(h, ":443")
	default:
		return h
	}
}

// DefaultMaxBodyBytesMiddleware caps request body size for standard JSON routes,
// while allowing dedicated multipart upload routes to apply their own explicit caps.
func DefaultMaxBodyBytesMiddleware(maxBytes int64) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Body != nil && !isLargeUploadRoute(r.URL.Path) {
				r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
			}
			next.ServeHTTP(w, r)
		})
	}
}

func isLargeUploadRoute(p string) bool {
	if p == "/api/v1/ingestion/dbt/upload" {
		return true
	}
	if strings.HasSuffix(p, "/documentation") || strings.HasPrefix(p, "/api/v1/documentation/") {
		return true
	}
	return false
}

// RequestIDFromContext returns the request id.
func RequestIDFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(requestIDKey).(string); ok {
		return v
	}
	return ""
}

// ClientIPFromContext returns the client IP captured by RequestIDMiddleware.
func ClientIPFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(clientIPKey).(string); ok {
		return v
	}
	return ""
}

// UserAgentFromContext returns the User-Agent captured by RequestIDMiddleware.
func UserAgentFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(userAgentKey).(string); ok {
		return v
	}
	return ""
}

// AccessLogMiddleware logs each request as structured JSON with request_id.
func AccessLogMiddleware(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
			next.ServeHTTP(ww, r)
			logger.Info("http_request",
				"request_id", RequestIDFromContext(r.Context()),
				"method", r.Method,
				"path", r.URL.Path,
				"status", ww.Status(),
				"bytes", ww.BytesWritten(),
				"duration_ms", time.Since(start).Milliseconds(),
				"remote_addr", r.RemoteAddr,
			)
		})
	}
}

// RecoverMiddleware converts panics to 500 JSON envelope.
func RecoverMiddleware(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if rec := recover(); rec != nil {
					logger.Error("panic_recovered",
						"request_id", RequestIDFromContext(r.Context()),
						"panic", rec,
					)
					WriteError(w, r, http.StatusInternalServerError, "internal_error", "Unexpected server error")
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}
