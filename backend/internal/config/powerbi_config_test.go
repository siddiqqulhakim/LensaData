package config

import "testing"

func TestEffectivePowerBIEnvCredentials(t *testing.T) {
	t.Run("explicit powerbi env wins over oidc", func(t *testing.T) {
		cfg := &Config{
			PowerBITenantID:     "11111111-1111-1111-1111-111111111111",
			PowerBIClientID:     "22222222-2222-2222-2222-222222222222",
			PowerBIClientSecret: "pbi-secret",
			OIDCIssuer:          "https://login.microsoftonline.com/11111111-1111-1111-1111-111111111111/v2.0",
			OIDCClientID:        "oidc-client",
			OIDCClientSecret:    "oidc-secret",
		}
		tid, cid, sec, src := cfg.EffectivePowerBIEnvCredentials()
		if src != "powerbi_env" || tid != cfg.PowerBITenantID || cid != cfg.PowerBIClientID || sec != cfg.PowerBIClientSecret {
			t.Fatalf("unexpected result: src=%q tid=%q cid=%q", src, tid, cid)
		}
	})

	t.Run("falls back to entra oidc env", func(t *testing.T) {
		cfg := &Config{
			OIDCIssuer:       "https://login.microsoftonline.com/11111111-1111-1111-1111-111111111111/v2.0",
			OIDCClientID:     "22222222-2222-2222-2222-222222222222",
			OIDCClientSecret: "secret-val",
		}
		tid, cid, sec, src := cfg.EffectivePowerBIEnvCredentials()
		if src != "oidc_env" || tid != "11111111-1111-1111-1111-111111111111" || cid != cfg.OIDCClientID || sec != cfg.OIDCClientSecret {
			t.Fatalf("unexpected fallback: src=%q tid=%q cid=%q", src, tid, cid)
		}
	})

	t.Run("non-entra issuer returns none", func(t *testing.T) {
		cfg := &Config{
			OIDCIssuer:       "https://accounts.google.com",
			OIDCClientID:     "g-client",
			OIDCClientSecret: "g-secret",
		}
		_, _, _, src := cfg.EffectivePowerBIEnvCredentials()
		if src != "none" {
			t.Fatalf("expected none, got %q", src)
		}
	})
}
