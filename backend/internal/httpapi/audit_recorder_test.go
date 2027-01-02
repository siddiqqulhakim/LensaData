package httpapi

import (
	"testing"
)

func TestRedactSensitive(t *testing.T) {
	input := map[string]any{
		"account":                "org-acct",
		"username":               "svc_user",
		"password":               "super-secret-pass",
		"private_key":            "-----BEGIN PRIVATE KEY-----",
		"private_key_passphrase": "my-passphrase",
		"client_secret":          "entra-secret",
		"secrets_enc":            "base64blob",
		"credentials_configured": map[string]any{"password": true},
		"nested": map[string]any{
			"api_token": "tok-123",
			"warehouse": "WH_XS",
		},
	}
	redacted, ok := RedactSensitive(input).(map[string]any)
	if !ok {
		t.Fatalf("expected map[string]any, got %T", redacted)
	}
	for _, k := range []string{"password", "private_key", "private_key_passphrase", "client_secret", "secrets_enc"} {
		if redacted[k] != "[REDACTED]" {
			t.Errorf("key %s = %v, want [REDACTED]", k, redacted[k])
		}
	}
	if redacted["account"] != "org-acct" {
		t.Errorf("account mutated: %v", redacted["account"])
	}
	nested := redacted["nested"].(map[string]any)
	if nested["api_token"] != "[REDACTED]" {
		t.Errorf("nested api_token = %v, want [REDACTED]", nested["api_token"])
	}
	if nested["warehouse"] != "WH_XS" {
		t.Errorf("nested warehouse = %v, want WH_XS", nested["warehouse"])
	}
}

func TestComputeDiff_RedactsAndDetectsChanges(t *testing.T) {
	before := map[string]any{
		"display_name": "Orders",
		"description":  "Old description",
		"tier":         "tier_2",
		"password":     "old-secret",
		"config": map[string]any{
			"warehouse": "WH_SM",
			"role":      "ROLE_A",
		},
	}
	after := map[string]any{
		"display_name": "Orders",
		"description":  "New description",
		"tier":         "tier_1",
		"password":     "new-secret",
		"config": map[string]any{
			"warehouse": "WH_MD",
			"role":      "ROLE_A",
		},
	}
	diff := ComputeDiff(before, after)
	if diff == nil {
		t.Fatal("expected non-nil diff")
	}
	if _, unchanged := diff["display_name"]; unchanged {
		t.Errorf("unchanged field display_name should not appear in diff")
	}
	if _, hasPwd := diff["password"]; hasPwd {
		t.Errorf("redacted password identical on both sides should not leak or differ: %v", diff["password"])
	}
	descDiff, ok := diff["description"].(map[string]any)
	if !ok || descDiff["old"] != "Old description" || descDiff["new"] != "New description" {
		t.Errorf("unexpected description diff: %v", diff["description"])
	}
	whDiff, ok := diff["config.warehouse"].(map[string]any)
	if !ok || whDiff["old"] != "WH_SM" || whDiff["new"] != "WH_MD" {
		t.Errorf("unexpected config.warehouse diff: %v", diff["config.warehouse"])
	}
}

func TestSanitizeCSVCell_FormulaInjection(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"=CMD|' /C calc'!A0", "'=CMD|' /C calc'!A0"},
		{"+1+1", "'+1+1"},
		{"-2+3", "'-2+3"},
		{"@SUM(A1:A2)", "'@SUM(A1:A2)"},
		{"  =HYPERLINK()", "'  =HYPERLINK()"},
		{"normal text", "normal text"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := SanitizeCSVCell(tc.in); got != tc.want {
			t.Errorf("SanitizeCSVCell(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
