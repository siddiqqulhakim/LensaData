package authz

import (
	"context"

	"github.com/google/uuid"
)

// Binding represents a user's role binding, either global (DomainID nil)
// or scoped to a specific domain.
type Binding struct {
	Role     string
	DomainID *uuid.UUID
}

// User is the minimal authorization subject.
type User struct {
	ID       uuid.UUID
	Email    string
	Bindings []Binding
	// RolePermissions maps role name -> permission codes.
	RolePermissions map[string][]string
}

// Can reports whether user has permission perm.
//
// Semantics (agreed in design):
//   - domainID == nil: only global bindings (DomainID == nil) count.
//   - domainID != nil: global bindings AND bindings scoped to that domain
//     count (union of permissions).
//
// Default-deny: a user with no bindings has no permissions.
func Can(user User, perm string, domainID *uuid.UUID) bool {
	for _, b := range user.Bindings {
		if domainID == nil {
			if b.DomainID != nil {
				continue
			}
		} else {
			if b.DomainID != nil && *b.DomainID != *domainID {
				continue
			}
		}
		for _, p := range user.RolePermissions[b.Role] {
			if p == perm {
				return true
			}
		}
	}
	return false
}

// EffectivePermissions returns the sorted-unique permission set applicable for
// the given domain scope (nil = global only).
func EffectivePermissions(user User, domainID *uuid.UUID) []string {
	seen := map[string]struct{}{}
	var out []string
	for _, b := range user.Bindings {
		if domainID == nil {
			if b.DomainID != nil {
				continue
			}
		} else {
			if b.DomainID != nil && *b.DomainID != *domainID {
				continue
			}
		}
		for _, p := range user.RolePermissions[b.Role] {
			if _, ok := seen[p]; !ok {
				seen[p] = struct{}{}
				out = append(out, p)
			}
		}
	}
	sortStrings(out)
	return out
}

// DomainPermission is the effective permission set for one domain.
type DomainPermission struct {
	DomainID    uuid.UUID
	DomainSlug  string
	DomainName  string
	Permissions []string
}

// DomainChecker is satisfied by the DB-backed user loader for cross-domain UI checks.
type DomainChecker interface {
	CanInDomain(ctx context.Context, userID uuid.UUID, perm string, domainID uuid.UUID) (bool, error)
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}
