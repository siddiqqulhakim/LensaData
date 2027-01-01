package authz

import (
	"testing"

	"github.com/google/uuid"
)

func uid(s string) uuid.UUID {
	u, err := uuid.Parse(s)
	if err != nil {
		panic(err)
	}
	return u
}

func newUser() User {
	return User{
		ID: uid("11111111-1111-1111-1111-111111111111"),
		RolePermissions: map[string][]string{
			"viewer":        {"metadata:read"},
			"data_engineer": {"metadata:read", "metadata:write", "ingestion:run"},
			"admin":         {"metadata:read", "metadata:write", "glossary:approve", "ingestion:run", "admin:manage"},
		},
	}
}

func TestCan_GlobalRole(t *testing.T) {
	domainID := uid("22222222-2222-2222-2222-222222222222")
	u := newUser()
	u.Bindings = []Binding{{Role: "data_engineer", DomainID: nil}}

	if !Can(u, "ingestion:run", nil) {
		t.Fatal("expected global binding to grant ingestion:run for nil domain")
	}
	if !Can(u, "ingestion:run", &domainID) {
		t.Fatal("expected global binding to grant ingestion:run for any domain")
	}
	if Can(u, "admin:manage", nil) {
		t.Fatal("expected admin:manage to be denied")
	}
}

func TestCan_DomainScopedRole(t *testing.T) {
	mining := uid("33333333-3333-3333-3333-333333333333")
	processing := uid("44444444-4444-4444-4444-444444444444")
	u := newUser()
	u.Bindings = []Binding{{Role: "data_engineer", DomainID: &mining}}

	if !Can(u, "ingestion:run", &mining) {
		t.Fatal("expected domain-scoped binding to grant permission in its domain")
	}
	if Can(u, "ingestion:run", &processing) {
		t.Fatal("expected domain-scoped binding to deny in another domain")
	}
	if Can(u, "ingestion:run", nil) {
		t.Fatal("expected domain-scoped binding to deny for global scope")
	}
}

func TestCan_DefaultDeny(t *testing.T) {
	u := newUser()
	u.Bindings = nil
	if Can(u, "metadata:read", nil) {
		t.Fatal("expected user with no bindings to be denied")
	}
	if len(EffectivePermissions(u, nil)) != 0 {
		t.Fatal("expected empty effective permissions")
	}
}

func TestCan_UnionGlobalAndDomain(t *testing.T) {
	mining := uid("55555555-5555-5555-5555-555555555555")
	u := newUser()
	u.Bindings = []Binding{
		{Role: "viewer", DomainID: nil},
		{Role: "data_engineer", DomainID: &mining},
	}

	if Can(u, "ingestion:run", nil) {
		t.Fatal("ingestion:run should not be granted globally")
	}
	if !Can(u, "ingestion:run", &mining) {
		t.Fatal("expected union to grant ingestion:run in mining")
	}
	if !Can(u, "metadata:read", &mining) {
		t.Fatal("expected union to grant metadata:read in mining")
	}
	if !Can(u, "metadata:read", nil) {
		t.Fatal("expected global viewer to grant metadata:read")
	}

	perms := EffectivePermissions(u, &mining)
	if len(perms) != 3 {
		t.Fatalf("expected 3 effective permissions in mining, got %v", perms)
	}
}

func TestCan_AdminManage(t *testing.T) {
	u := newUser()
	u.Bindings = []Binding{{Role: "admin", DomainID: nil}}
	if !Can(u, "admin:manage", nil) {
		t.Fatal("expected admin binding to grant admin:manage")
	}
}
