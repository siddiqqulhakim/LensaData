package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"lensadata/backend/internal/authz"
	sqlcdb "lensadata/backend/internal/db"
	"lensadata/backend/internal/database"
)

// Loader loads users + RBAC data from the database.
type Loader struct {
	pool *database.Pool
}

func NewLoader(pool *database.Pool) *Loader { return &Loader{pool: pool} }

// DBUser wraps a user record with its authz subject data.
type DBUser struct {
	ID           uuid.UUID
	Email        string
	DisplayName  string
	IsActive     bool
	AuthProvider string
	Subject      authz.User
}

// GetUserByID loads a user and constructs its authz.User (bindings + role permissions).
func (l *Loader) GetUserByID(ctx context.Context, id uuid.UUID) (*DBUser, error) {
	row, err := l.pool.Queries.GetUserByID(ctx, toPgUUID(id))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return l.buildUser(ctx, row)
}

// GetUserByEmail loads a user by email.
func (l *Loader) GetUserByEmail(ctx context.Context, email string) (*DBUser, error) {
	row, err := l.pool.Queries.GetUserByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return l.buildUser(ctx, row)
}

func (l *Loader) buildUser(ctx context.Context, row sqlcdb.User) (*DBUser, error) {
	uid := fromPgUUID(row.ID)
	rows, err := l.pool.Queries.ListRoleBindingsForUser(ctx, row.ID)
	if err != nil {
		return nil, fmt.Errorf("list bindings: %w", err)
	}
	var bindings []authz.Binding
	for _, b := range rows {
		var domID *uuid.UUID
		if b.DomainID.Valid {
			id := uuid.UUID(b.DomainID.Bytes)
			domID = &id
		}
		bindings = append(bindings, authz.Binding{Role: b.RoleName, DomainID: domID})
	}

	rolePerms := map[string][]string{}
	if len(bindings) > 0 {
		permRows, err := l.pool.Queries.ListRolePermissionsForUser(ctx, row.ID)
		if err != nil {
			return nil, fmt.Errorf("list role permissions: %w", err)
		}
		for _, pr := range permRows {
			rolePerms[pr.RoleName] = append(rolePerms[pr.RoleName], pr.Code)
		}
	}

	return &DBUser{
		ID:           uid,
		Email:        row.Email,
		DisplayName:  row.DisplayName,
		IsActive:     row.IsActive,
		AuthProvider: row.AuthProvider,
		Subject: authz.User{
			ID:              uid,
			Email:           row.Email,
			Bindings:        bindings,
			RolePermissions: rolePerms,
		},
	}, nil
}

var ErrNotFound = errors.New("user not found")

// Middleware extracts the signed session cookie and loads the user.
// Unauthenticated requests get 401.
type Middleware struct {
	Signer *Signer
	Loader *Loader
}

type ctxKey string

const userCtxKey ctxKey = "auth.user"

// Require is the auth middleware for protected routes.
func (m *Middleware) Require(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, err := m.UserFromRequest(r)
		if err != nil {
			writeAuthError(w, http.StatusUnauthorized, "unauthenticated", "A valid session is required")
			return
		}
		ctx := context.WithValue(r.Context(), userCtxKey, user)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// UserFromRequest validates the session cookie and loads the user.
func (m *Middleware) UserFromRequest(r *http.Request) (*DBUser, error) {
	c, err := r.Cookie(CookieName)
	if err != nil || c.Value == "" {
		return nil, errors.New("no session cookie")
	}
	sess, err := m.Signer.Verify(c.Value)
	if err != nil {
		return nil, err
	}
	u, err := m.Loader.GetUserByID(r.Context(), sess.UserID)
	if err != nil {
		return nil, err
	}
	if !u.IsActive {
		return nil, errors.New("user inactive")
	}
	return u, nil
}

// WithUser returns a derived context containing the given authenticated user.
func WithUser(ctx context.Context, user *DBUser) context.Context {
	return context.WithValue(ctx, userCtxKey, user)
}

// UserFromContext returns the authenticated user stored by Require.
func UserFromContext(ctx context.Context) (*DBUser, bool) {
	u, ok := ctx.Value(userCtxKey).(*DBUser)
	return u, ok
}

// SetSessionCookie writes the signed session cookie.
func SetSessionCookie(w http.ResponseWriter, token string, ttl time.Duration, secure bool) {
	// nosemgrep: go.lang.security.audit.net.cookie-missing-secure.cookie-missing-secure
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   secure,
		MaxAge:   int(ttl.Seconds()),
		Expires:  time.Now().UTC().Add(ttl),
	})
}

// ClearSessionCookie removes the session cookie.
func ClearSessionCookie(w http.ResponseWriter, secure bool) {
	// nosemgrep: go.lang.security.audit.net.cookie-missing-secure.cookie-missing-secure
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   secure,
		MaxAge:   -1,
		Expires:  time.Unix(0, 0),
	})
}

func toPgUUID(id uuid.UUID) pgtype.UUID {
	return pgtype.UUID{Bytes: id, Valid: true}
}

func fromPgUUID(id pgtype.UUID) uuid.UUID {
	return uuid.UUID(id.Bytes)
}

// writeAuthError is replaced by httpapi's error writer via callback; default minimal.
var writeAuthError = func(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]string{
			"code":    code,
			"message": msg,
		},
	})
}

// SetErrorWriter allows httpapi to inject the standard error envelope.
func SetErrorWriter(fn func(w http.ResponseWriter, status int, code, msg string)) {
	writeAuthError = fn
}

// BearerToken extracts a Bearer token from Authorization header.
func BearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if len(h) < 7 || !strings.EqualFold(h[:7], "Bearer ") {
		return ""
	}
	return strings.TrimSpace(h[7:])
}
