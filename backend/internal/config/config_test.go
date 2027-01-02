package config

import "testing"

func TestIsDevFailClosed(t *testing.T) {
	cases := []struct {
		env  string
		want bool
	}{
		{"development", true},
		{"dev", false},
		{"Development", false},
		{"production", false},
		{"staging", false},
		{"", false},
		{"development ", false},
	}
	for _, tc := range cases {
		cfg := &Config{AppEnv: tc.env}
		if got := cfg.IsDev(); got != tc.want {
			t.Errorf("IsDev(%q) = %v, want %v", tc.env, got, tc.want)
		}
	}
}

func TestValidateAuth_FailClosedAndFailFast(t *testing.T) {
	validOIDC := func(appEnv, mode string) *Config {
		return &Config{
			AppEnv:          appEnv,
			AuthMode:        mode,
			OIDCIssuer:      "https://idp.example.com/realms/demo",
			OIDCClientID:    "lensadata-web",
			OIDCRedirectURI: "https://lensadata.example.com/api/v1/auth/callback",
		}
	}

	// Production with dev or both must fail-closed.
	for _, mode := range []string{"dev", "both"} {
		c := validOIDC("production", mode)
		if err := c.ValidateAuth(); err == nil {
			t.Errorf("production + AUTH_MODE=%s: expected error, got nil", mode)
		}
		if c.DevAuthEnabled() {
			t.Errorf("production + AUTH_MODE=%s: DevAuthEnabled() must be false", mode)
		}
	}

	// Production with valid OIDC passes.
	prod := validOIDC("production", "oidc")
	if err := prod.ValidateAuth(); err != nil {
		t.Fatalf("production + valid oidc: unexpected error: %v", err)
	}
	if prod.DevAuthEnabled() || !prod.OIDCAuthEnabled() {
		t.Fatalf("production oidc flags: dev=%v oidc=%v", prod.DevAuthEnabled(), prod.OIDCAuthEnabled())
	}

	// Development with both enables both.
	devBoth := validOIDC("development", "both")
	if err := devBoth.ValidateAuth(); err != nil {
		t.Fatalf("development + both: unexpected error: %v", err)
	}
	if !devBoth.DevAuthEnabled() || !devBoth.OIDCAuthEnabled() {
		t.Fatalf("development both flags: dev=%v oidc=%v", devBoth.DevAuthEnabled(), devBoth.OIDCAuthEnabled())
	}

	// OIDC enabled with missing required fields fails fast.
	for name, mutate := range map[string]func(*Config){
		"missing issuer":       func(c *Config) { c.OIDCIssuer = "" },
		"invalid issuer url":   func(c *Config) { c.OIDCIssuer = "not-a-url" },
		"missing client id":    func(c *Config) { c.OIDCClientID = "" },
		"missing redirect uri": func(c *Config) { c.OIDCRedirectURI = "" },
		"invalid logout url":   func(c *Config) { c.OIDCLogoutURL = "ftp://bad" },
		"invalid auth mode":    func(c *Config) { c.AuthMode = "saml" },
	} {
		c := validOIDC("development", "oidc")
		mutate(c)
		if err := c.ValidateAuth(); err == nil {
			t.Errorf("%s: expected validation error, got nil", name)
		}
	}
}

func TestAdminNukeEnabled(t *testing.T) {
	cases := []struct {
		name  string
		cfg   *Config
		want  bool
	}{
		{"nil config fails closed", nil, false},
		{"development enabled by default", &Config{AppEnv: "development"}, true},
		{"production disabled by default", &Config{AppEnv: "production"}, false},
		{"Production case-insensitive disabled by default", &Config{AppEnv: "Production"}, false},
		{"production enabled when explicitly opted in", &Config{AppEnv: "production", AllowAdminNuke: true}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.cfg.AdminNukeEnabled(); got != tc.want {
				t.Errorf("AdminNukeEnabled() = %v, want %v", got, tc.want)
			}
		})
	}
}
