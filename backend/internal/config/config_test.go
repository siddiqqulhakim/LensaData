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
