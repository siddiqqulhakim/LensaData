package config

import (
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Config holds all runtime configuration loaded from environment variables.
type Config struct {
	AppEnv                string
	HTTPAddr              string
	LogLevel              string
	DatabaseURL           string
	SessionSecret         string
	SecretsEncryptionKey  string
	SessionTTL            time.Duration
	CookieSecure          bool
	TrustForwardedHost    bool
	AllowAdminNuke        bool
	IngestionServiceToken string
	IngestionWorkerURL    string
	UploadsDir            string
	SchedulerEnabled      bool
	SchedulerPollInterval time.Duration
	AlertWebhookURL       string
	VectorSearchEnabled   bool
	EmbeddingModel        string

	// Auth / OIDC (M4)
	AuthMode           string
	OIDCProviderName   string
	OIDCIssuer         string
	OIDCClientID       string
	OIDCClientSecret   string
	OIDCRedirectURI    string
	OIDCScopes         string
	OIDCLogoutURL      string
	OIDCEmailClaim     string
	OIDCNameClaim      string
	OIDCGroupsClaim    string
	OIDCAllowedDomains []string

	// Power BI Service Principal env defaults (optional; falls back to Entra ID OIDC vars)
	PowerBITenantID     string
	PowerBIClientID     string
	PowerBIClientSecret string
}

// Load reads and validates configuration from the environment.
func Load() (*Config, error) {
	appEnv := envOr("APP_ENV", "development")
	defaultAuthMode := "oidc"
	if appEnv == "development" {
		defaultAuthMode = "dev"
	}

	cfg := &Config{
		AppEnv:                appEnv,
		HTTPAddr:              envOr("HTTP_ADDR", ":8080"),
		LogLevel:              envOr("LOG_LEVEL", "info"),
		DatabaseURL:           os.Getenv("DATABASE_URL"),
		SessionSecret:         os.Getenv("SESSION_SECRET"),
		SecretsEncryptionKey:  strings.TrimSpace(os.Getenv("SECRETS_ENCRYPTION_KEY")),
		IngestionServiceToken: os.Getenv("INGESTION_SERVICE_TOKEN"),
		IngestionWorkerURL:    envOr("INGESTION_WORKER_URL", "http://ingestion-worker:8090"),
		UploadsDir:            envOr("UPLOADS_DIR", "/data/uploads"),
		AuthMode:              strings.ToLower(strings.TrimSpace(envOr("AUTH_MODE", defaultAuthMode))),
		OIDCProviderName:      strings.TrimSpace(envOr("OIDC_PROVIDER_NAME", "Snowflake SSO")),
		OIDCIssuer:            strings.TrimSpace(os.Getenv("OIDC_ISSUER")),
		OIDCClientID:          strings.TrimSpace(os.Getenv("OIDC_CLIENT_ID")),
		OIDCClientSecret:      strings.TrimSpace(os.Getenv("OIDC_CLIENT_SECRET")),
		OIDCRedirectURI:       strings.TrimSpace(os.Getenv("OIDC_REDIRECT_URI")),
		OIDCScopes:            strings.TrimSpace(envOr("OIDC_SCOPES", "openid profile email")),
		OIDCLogoutURL:         strings.TrimSpace(os.Getenv("OIDC_LOGOUT_URL")),
		OIDCEmailClaim:        strings.TrimSpace(envOr("OIDC_EMAIL_CLAIM", "email")),
		OIDCNameClaim:         strings.TrimSpace(envOr("OIDC_NAME_CLAIM", "name")),
		OIDCGroupsClaim:       strings.TrimSpace(os.Getenv("OIDC_GROUPS_CLAIM")),
		OIDCAllowedDomains:    parseCSV(os.Getenv("OIDC_ALLOWED_DOMAINS")),
		PowerBITenantID:       strings.TrimSpace(os.Getenv("POWERBI_TENANT_ID")),
		PowerBIClientID:       strings.TrimSpace(os.Getenv("POWERBI_CLIENT_ID")),
		PowerBIClientSecret:   strings.TrimSpace(os.Getenv("POWERBI_CLIENT_SECRET")),
		AlertWebhookURL:       strings.TrimSpace(os.Getenv("ALERT_WEBHOOK_URL")),
		EmbeddingModel:        strings.TrimSpace(envOr("EMBEDDING_MODEL", "sentence-transformers/paraphrase-multilingual-MiniLM-L12-v2")),
	}

	vecEnabled := strings.ToLower(strings.TrimSpace(envOr("VECTOR_SEARCH_ENABLED", "true")))
	cfg.VectorSearchEnabled = vecEnabled != "false" && vecEnabled != "0" && vecEnabled != "no" && vecEnabled != "off"

	ttlHours := envOr("SESSION_TTL_HOURS", "24")
	hours, err := strconv.Atoi(ttlHours)
	if err != nil || hours <= 0 {
		return nil, fmt.Errorf("invalid SESSION_TTL_HOURS: %q", ttlHours)
	}
	cfg.SessionTTL = time.Duration(hours) * time.Hour

	secure := strings.ToLower(envOr("COOKIE_SECURE", "false"))
	cfg.CookieSecure = secure == "true" || secure == "1"

	trustFH := strings.ToLower(strings.TrimSpace(envOr("TRUST_PROXY_FORWARDED_HOST", "false")))
	cfg.TrustForwardedHost = trustFH == "true" || trustFH == "1"

	allowNuke := strings.ToLower(strings.TrimSpace(envOr("ALLOW_ADMIN_NUKE", "false")))
	cfg.AllowAdminNuke = allowNuke == "true" || allowNuke == "1"

	schedEnabled := strings.ToLower(envOr("SCHEDULER_ENABLED", "true"))
	cfg.SchedulerEnabled = schedEnabled != "false" && schedEnabled != "0"

	pollRaw := strings.TrimSpace(envOr("SCHEDULER_POLL_INTERVAL", "15s"))
	pollDur, err := time.ParseDuration(pollRaw)
	if err != nil || pollDur < time.Second {
		return nil, fmt.Errorf("invalid SCHEDULER_POLL_INTERVAL: %q", pollRaw)
	}
	cfg.SchedulerPollInterval = pollDur

	if cfg.DatabaseURL == "" {
		user := envOr("POSTGRES_USER", "lensadata")
		pass := envOr("POSTGRES_PASSWORD", "")
		host := envOr("POSTGRES_HOST", "postgres")
		port := envOr("POSTGRES_PORT", "5432")
		name := envOr("POSTGRES_DB", "lensadata")
		sslmode := envOr("POSTGRES_SSLMODE", "disable")
		if pass == "" {
			return nil, fmt.Errorf("DATABASE_URL or POSTGRES_PASSWORD must be set")
		}
		u := &url.URL{
			Scheme:   "postgres",
			User:     url.UserPassword(user, pass),
			Host:     fmt.Sprintf("%s:%s", host, port),
			Path:     "/" + name,
			RawQuery: "sslmode=" + url.QueryEscape(sslmode),
		}
		cfg.DatabaseURL = u.String()
	}

	if len(cfg.SessionSecret) < 16 {
		return nil, fmt.Errorf("SESSION_SECRET must be at least 16 characters")
	}
	if cfg.SecretsEncryptionKey != "" && len(cfg.SecretsEncryptionKey) < 16 {
		return nil, fmt.Errorf("SECRETS_ENCRYPTION_KEY must be at least 16 characters when set")
	}
	if cfg.IngestionServiceToken == "" {
		return nil, fmt.Errorf("INGESTION_SERVICE_TOKEN must be set")
	}

	if err := cfg.ValidateAuth(); err != nil {
		return nil, err
	}

	return cfg, nil
}

// ValidateAuth enforces fail-closed AUTH_MODE rules and fail-fast OIDC config.
func (c *Config) ValidateAuth() error {
	mode := strings.ToLower(strings.TrimSpace(c.AuthMode))
	switch mode {
	case "dev", "oidc", "both":
		c.AuthMode = mode
	default:
		return fmt.Errorf("invalid AUTH_MODE %q: must be one of dev, oidc, both", c.AuthMode)
	}

	if !c.IsDev() && (mode == "dev" || mode == "both") {
		return fmt.Errorf("AUTH_MODE=%q is not allowed when APP_ENV=%q (fail-closed: use AUTH_MODE=oidc)", mode, c.AppEnv)
	}

	if c.OIDCAuthEnabled() {
		if err := validateHTTPURL("OIDC_ISSUER", c.OIDCIssuer); err != nil {
			return err
		}
		if strings.TrimSpace(c.OIDCClientID) == "" {
			return fmt.Errorf("OIDC_CLIENT_ID must be set when AUTH_MODE=%q", c.AuthMode)
		}
		if err := validateHTTPURL("OIDC_REDIRECT_URI", c.OIDCRedirectURI); err != nil {
			return err
		}
		if c.OIDCLogoutURL != "" {
			if err := validateHTTPURL("OIDC_LOGOUT_URL", c.OIDCLogoutURL); err != nil {
				return err
			}
		}
	}
	return nil
}

// LogLevelValue maps LOG_LEVEL (debug|info|warn|warning|error) to slog levels.
// Unknown values fall back to info.
func (c *Config) LogLevelValue() slog.Level {
	switch strings.ToLower(strings.TrimSpace(c.LogLevel)) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

// IsDev reports whether APP_ENV is strictly "development" (fail-closed).
func (c *Config) IsDev() bool {
	return c.AppEnv == "development"
}

// AdminNukeEnabled reports whether POST /api/v1/admin/nuke is enabled.
// In production (APP_ENV=production), nuke is disabled by default and requires
// explicit opt-in via ALLOW_ADMIN_NUKE=true.
func (c *Config) AdminNukeEnabled() bool {
	if c == nil {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(c.AppEnv), "production") {
		return c.AllowAdminNuke
	}
	return true
}

// DevAuthEnabled reports whether local dev-mode login endpoints are active.
// Fail-closed: always false outside APP_ENV=development. When AuthMode is empty
// (e.g. legacy struct literals in tests), APP_ENV=development defaults to dev enabled.
func (c *Config) DevAuthEnabled() bool {
	if !c.IsDev() {
		return false
	}
	mode := strings.ToLower(strings.TrimSpace(c.AuthMode))
	return mode == "" || mode == "dev" || mode == "both"
}

// OIDCAuthEnabled reports whether OIDC SSO authentication is enabled.
func (c *Config) OIDCAuthEnabled() bool {
	mode := strings.ToLower(strings.TrimSpace(c.AuthMode))
	return mode == "oidc" || mode == "both"
}

// EffectiveSecretsKey returns SECRETS_ENCRYPTION_KEY when configured, falling
// back to SESSION_SECRET for backward compatibility with existing deployments.
func (c *Config) EffectiveSecretsKey() string {
	if strings.TrimSpace(c.SecretsEncryptionKey) != "" {
		return c.SecretsEncryptionKey
	}
	return c.SessionSecret
}

// ProviderDisplayName returns the human-friendly SSO button label.
func (c *Config) ProviderDisplayName() string {
	if s := strings.TrimSpace(c.OIDCProviderName); s != "" {
		return s
	}
	return "Snowflake SSO"
}

var entraTenantRe = regexp.MustCompile(`login\.microsoftonline\.com/([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})`)

// EffectivePowerBIEnvCredentials resolves optional server-side Entra ID
// credentials for Power BI ingestion. Explicit POWERBI_* variables take
// precedence; otherwise Entra ID OIDC_* variables are used when present.
func (c *Config) EffectivePowerBIEnvCredentials() (tenantID, clientID, clientSecret, source string) {
	if c == nil {
		return "", "", "", "none"
	}
	if c.PowerBITenantID != "" && c.PowerBIClientID != "" && c.PowerBIClientSecret != "" {
		return c.PowerBITenantID, c.PowerBIClientID, c.PowerBIClientSecret, "powerbi_env"
	}
	if m := entraTenantRe.FindStringSubmatch(c.OIDCIssuer); len(m) == 2 && c.OIDCClientID != "" && c.OIDCClientSecret != "" {
		return m[1], c.OIDCClientID, c.OIDCClientSecret, "oidc_env"
	}
	return "", "", "", "none"
}

func validateHTTPURL(name, raw string) error {
	if strings.TrimSpace(raw) == "" {
		return fmt.Errorf("%s must be set when OIDC auth is enabled", name)
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("%s must be a valid http(s) URL: %q", name, raw)
	}
	return nil
}

func parseCSV(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		v := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(p), "@")))
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
