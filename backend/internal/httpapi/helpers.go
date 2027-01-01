package httpapi

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"lensadata/backend/internal/auth"
	"lensadata/backend/internal/authz"
	sqlcdb "lensadata/backend/internal/db"
)

var serviceNameRe = regexp.MustCompile(`^[a-z0-9_$-]+$`)

// privilegedAdminPermissions are administrative capabilities that must never be
// attached to the default role for newly provisioned SSO users, and cannot be
// delegated by callers who do not hold admin:manage.
var privilegedAdminPermissions = map[string]bool{
	"admin:manage":    true,
	"system:nuke":     true,
	"users:manage":    true,
	"roles:manage":    true,
	"domains:manage":  true,
	"services:manage": true,
}

func hasPrivilegedPermission(perms []string) bool {
	for _, p := range perms {
		if privilegedAdminPermissions[p] {
			return true
		}
	}
	return false
}

// callerHasAllGlobalPermissions reports whether actor holds admin:manage or
// possesses every permission in perms at global scope.
func callerHasAllGlobalPermissions(actor *auth.DBUser, perms []string) bool {
	if actor == nil {
		return false
	}
	if authz.Can(actor.Subject, "admin:manage", nil) {
		return true
	}
	for _, p := range perms {
		if !authz.Can(actor.Subject, p, nil) {
			return false
		}
	}
	return true
}

// rolePermissionCodes loads all permission codes attached to roleID using the
// provided queryable (pool or transaction).
func rolePermissionCodes(ctx context.Context, dbtx sqlcdb.DBTX, roleID pgtype.UUID) ([]string, error) {
	rows, err := dbtx.Query(ctx, `
		SELECT p.code
		FROM role_permissions rp
		JOIN permissions p ON p.id = rp.permission_id
		WHERE rp.role_id = $1`, roleID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var code string
		if err := rows.Scan(&code); err != nil {
			return nil, err
		}
		out = append(out, code)
	}
	return out, rows.Err()
}

// ensureCanAssignRole enforces privilege containment: a caller without
// admin:manage cannot grant the admin role or any role containing permissions
// the caller does not globally possess.
func ensureCanAssignRole(ctx context.Context, dbtx sqlcdb.DBTX, actor *auth.DBUser, roleName string, roleID pgtype.UUID) bool {
	if actor == nil {
		return false
	}
	if authz.Can(actor.Subject, "admin:manage", nil) {
		return true
	}
	if roleName == "admin" {
		return false
	}
	perms, err := rolePermissionCodes(ctx, dbtx, roleID)
	if err != nil {
		return false
	}
	return callerHasAllGlobalPermissions(actor, perms)
}

// verifyServiceToken validates an Authorization: Bearer <token> header in constant time.
func verifyServiceToken(r *http.Request, expected string) bool {
	if expected == "" {
		return false
	}
	provided := auth.BearerToken(r)
	if provided == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) == 1
}

func authzCanAny(user *auth.DBUser, domainID *uuid.UUID, perms ...string) bool {
	for _, p := range perms {
		if authz.Can(user.Subject, p, domainID) {
			return true
		}
	}
	return false
}

func (s *Server) requireAnyPermission(next http.HandlerFunc, perms ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := auth.UserFromContext(r.Context())
		if !ok {
			WriteError(w, r, http.StatusUnauthorized, "unauthenticated", "A valid session is required")
			return
		}
		if !authzCanAny(user, nil, perms...) {
			WriteError(w, r, http.StatusForbidden, "forbidden", "Missing required permission: "+perms[0])
			return
		}
		next(w, r)
	}
}

func (s *Server) requireAnyGlobal(w http.ResponseWriter, r *http.Request, perms ...string) (*auth.DBUser, bool) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, "unauthenticated", "A valid session is required")
		return nil, false
	}
	if !authzCanAny(user, nil, perms...) {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Missing required permission: "+perms[0])
		return nil, false
	}
	return user, true
}

func (s *Server) scopeForPerms(user *auth.DBUser, perms ...string) (catalogScope, bool) {
	if authzCanAny(user, nil, perms...) {
		return catalogScope{includeAll: true}, true
	}
	permSet := make(map[string]struct{}, len(perms))
	for _, p := range perms {
		permSet[p] = struct{}{}
	}
	scope := catalogScope{domainSet: map[uuid.UUID]struct{}{}}
	for _, b := range user.Subject.Bindings {
		if b.DomainID == nil {
			continue
		}
		for _, p := range user.Subject.RolePermissions[b.Role] {
			if _, ok := permSet[p]; ok {
				did := *b.DomainID
				if _, seen := scope.domainSet[did]; !seen {
					scope.domainSet[did] = struct{}{}
					scope.domainIDs = append(scope.domainIDs, pgUUID(did))
				}
				break
			}
		}
	}
	if len(scope.domainIDs) == 0 {
		return catalogScope{}, false
	}
	return scope, true
}

func (s *Server) requireDomainScope(w http.ResponseWriter, r *http.Request, perms ...string) (*auth.DBUser, catalogScope, bool) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, "unauthenticated", "A valid session is required")
		return nil, catalogScope{}, false
	}
	scope, allowed := s.scopeForPerms(user, perms...)
	if !allowed {
		WriteError(w, r, http.StatusForbidden, "forbidden", "Missing required permission: "+perms[0])
		return nil, catalogScope{}, false
	}
	return user, scope, true
}

func (s *Server) requireIngestionRun(w http.ResponseWriter, r *http.Request) (*auth.DBUser, bool) {
	return s.requireAnyGlobal(w, r, "ingestion:run", "admin:manage")
}

func (s *Server) requireMetadataRead(w http.ResponseWriter, r *http.Request) (*auth.DBUser, bool) {
	return s.requireAnyGlobal(w, r, "catalog:read", "metadata:read", "ingestion:run", "admin:manage")
}

// hasRoleInDomain reports whether user has a binding for roleName that applies
// to domainID (global binding or binding scoped to that domain).
func hasRoleInDomain(user *auth.DBUser, roleName string, domainID uuid.UUID) bool {
	for _, b := range user.Subject.Bindings {
		if b.Role != roleName {
			continue
		}
		if b.DomainID == nil || *b.DomainID == domainID {
			return true
		}
	}
	return false
}

func isGlobalAdmin(user *auth.DBUser) bool {
	for _, b := range user.Subject.Bindings {
		if b.Role == "admin" && b.DomainID == nil {
			return true
		}
	}
	return false
}

func canEditAssetRole(user *auth.DBUser, domainID uuid.UUID) bool {
	return isGlobalAdmin(user) ||
		hasRoleInDomain(user, "data_owner", domainID) ||
		hasRoleInDomain(user, "data_steward", domainID) ||
		hasRoleInDomain(user, "data_engineer", domainID) ||
		hasRoleInDomain(user, "custodian", domainID)
}

func (s *Server) canInDomain(user *auth.DBUser, perm string, domainID uuid.UUID) bool {
	return authz.Can(user.Subject, perm, &domainID)
}

func (s *Server) domainBySlug(ctx context.Context, slug string) (pgtype.UUID, error) {
	dom, err := s.pool.Queries.GetActiveDomainBySlug(ctx, strings.ToLower(strings.TrimSpace(slug)))
	if err != nil {
		return pgtype.UUID{}, err
	}
	return dom.ID, nil
}

func (s *Server) readableDomains(user *auth.DBUser) []uuid.UUID {
	seen := map[uuid.UUID]struct{}{}
	var out []uuid.UUID
	for _, b := range user.Subject.Bindings {
		if b.DomainID == nil {
			continue
		}
		for _, p := range user.Subject.RolePermissions[b.Role] {
			if p == "metadata:read" {
				if _, ok := seen[*b.DomainID]; !ok {
					seen[*b.DomainID] = struct{}{}
					out = append(out, *b.DomainID)
				}
				break
			}
		}
	}
	return out
}

func pgUUID(id uuid.UUID) pgtype.UUID {
	return pgtype.UUID{Bytes: id, Valid: true}
}

func uuidString(id pgtype.UUID) string {
	if !id.Valid {
		return ""
	}
	return uuid.UUID(id.Bytes).String()
}

func uuidPtrFromPg(id pgtype.UUID) *string {
	if !id.Valid {
		return nil
	}
	v := uuid.UUID(id.Bytes).String()
	return &v
}

func pgFromUUIDPtr(p *string) (pgtype.UUID, error) {
	if p == nil || strings.TrimSpace(*p) == "" {
		return pgtype.UUID{}, nil
	}
	id, err := uuid.Parse(*p)
	if err != nil {
		return pgtype.UUID{}, err
	}
	return pgUUID(id), nil
}

func textOrNull(sv string) pgtype.Text {
	v := strings.TrimSpace(sv)
	return pgtype.Text{String: v, Valid: v != ""}
}

func nullableText(t pgtype.Text) *string {
	if !t.Valid {
		return nil
	}
	s := t.String
	return &s
}

func nullableFloat(f pgtype.Float8) *float64 {
	if !f.Valid {
		return nil
	}
	v := f.Float64
	return &v
}

func nullableTime(t pgtype.Timestamptz) *string {
	if !t.Valid {
		return nil
	}
	s := t.Time.UTC().Format(time.RFC3339)
	return &s
}

func nullableBool(b pgtype.Bool) *bool {
	if !b.Valid {
		return nil
	}
	v := b.Bool
	return &v
}

func nullableInt(v pgtype.Int4) *int {
	if !v.Valid {
		return nil
	}
	n := int(v.Int32)
	return &n
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func nonNilMap(in map[string]any) map[string]any {
	if in == nil {
		return map[string]any{}
	}
	return in
}

func rawOrEmptyObject(b []byte) json.RawMessage {
	if len(b) == 0 {
		return json.RawMessage("{}")
	}
	return json.RawMessage(b)
}

func rawOrEmptyArray(b []byte) json.RawMessage {
	if len(b) == 0 || string(b) == "null" {
		return json.RawMessage("[]")
	}
	return json.RawMessage(b)
}

func rawOrNullJSON(b []byte) json.RawMessage {
	if len(bytes.TrimSpace(b)) == 0 || string(bytes.TrimSpace(b)) == "null" {
		return nil
	}
	return json.RawMessage(b)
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
