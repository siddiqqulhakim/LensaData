package config

import (
	"fmt"
	"log/slog"
	"os"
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
	SessionTTL            time.Duration
	CookieSecure          bool
	IngestionServiceToken string
	IngestionWorkerURL    string
	UploadsDir            string
}

// Load reads and validates configuration from the environment.
func Load() (*Config, error) {
	cfg := &Config{
		AppEnv:                envOr("APP_ENV", "development"),
		HTTPAddr:              envOr("HTTP_ADDR", ":8080"),
		LogLevel:              envOr("LOG_LEVEL", "info"),
		DatabaseURL:           os.Getenv("DATABASE_URL"),
		SessionSecret:         os.Getenv("SESSION_SECRET"),
		IngestionServiceToken: os.Getenv("INGESTION_SERVICE_TOKEN"),
		IngestionWorkerURL:    envOr("INGESTION_WORKER_URL", "http://ingestion-worker:8090"),
		UploadsDir:            envOr("UPLOADS_DIR", "/data/uploads"),
	}

	ttlHours := envOr("SESSION_TTL_HOURS", "24")
	hours, err := strconv.Atoi(ttlHours)
	if err != nil || hours <= 0 {
		return nil, fmt.Errorf("invalid SESSION_TTL_HOURS: %q", ttlHours)
	}
	cfg.SessionTTL = time.Duration(hours) * time.Hour

	secure := strings.ToLower(envOr("COOKIE_SECURE", "false"))
	cfg.CookieSecure = secure == "true" || secure == "1"

	if cfg.DatabaseURL == "" {
		user := envOr("POSTGRES_USER", "lensadata")
		pass := envOr("POSTGRES_PASSWORD", "")
		host := envOr("POSTGRES_HOST", "postgres")
		port := envOr("POSTGRES_PORT", "5432")
		name := envOr("POSTGRES_DB", "lensadata")
		if pass == "" {
			return nil, fmt.Errorf("DATABASE_URL or POSTGRES_PASSWORD must be set")
		}
		cfg.DatabaseURL = fmt.Sprintf("postgres://%s:%s@%s:%s/%s?sslmode=disable", user, pass, host, port, name)
	}

	if len(cfg.SessionSecret) < 16 {
		return nil, fmt.Errorf("SESSION_SECRET must be at least 16 characters")
	}
	if cfg.IngestionServiceToken == "" {
		return nil, fmt.Errorf("INGESTION_SERVICE_TOKEN must be set")
	}

	return cfg, nil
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

// IsDev reports whether dev-only features (dev login) are enabled.
// Fail-closed: only exact APP_ENV=development enables dev login.
func (c *Config) IsDev() bool {
	return c.AppEnv == "development"
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
