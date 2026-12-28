package authz

// This file contains a small DB-free loader helper used by tests and by the
// server when constructing authz.User values from query rows.

import (
	"github.com/google/uuid"
)

// BuildUserFromRows constructs an authz.User from role bindings and role->permissions map.
func BuildUserFromRows(id uuid.UUID, email string, bindings []Binding, rolePerms map[string][]string) User {
	return User{
		ID:              id,
		Email:           email,
		Bindings:        bindings,
		RolePermissions: rolePerms,
	}
}
