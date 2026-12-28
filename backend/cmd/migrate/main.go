package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivermigrate"

	"lensadata/backend/internal/config"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	cfg, err := config.Load()
	if err != nil {
		logger.Error("config_error", "error", err)
		os.Exit(1)
	}
	ctx := context.Background()

	// Run goose migrations.
	if err := runGoose(ctx, cfg.DatabaseURL); err != nil {
		logger.Error("goose_migrate_failed", "error", err)
		os.Exit(1)
	}
	logger.Info("goose_migrations_complete")

	// Run River schema migrations (keeps River tables in sync with library version).
	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		logger.Error("db_connect_failed", "error", err)
		os.Exit(1)
	}
	defer pool.Close()

	migrator, err := rivermigrate.New(riverpgxv5.New(pool), nil)
	if err != nil {
		logger.Error("river_migrator_init_failed", "error", err)
		os.Exit(1)
	}
	res, err := migrator.Migrate(ctx, rivermigrate.DirectionUp, nil)
	if err != nil {
		logger.Error("river_migrate_failed", "error", err)
		os.Exit(1)
	}
	logger.Info("river_migrations_complete", "versions_applied", len(res.Versions))

	// Verify required extensions are active.
	var extCount int
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM pg_extension
		WHERE extname IN ('pg_search', 'vector', 'pg_trgm')
	`).Scan(&extCount); err != nil {
		logger.Error("extension_check_failed", "error", err)
		os.Exit(1)
	}
	if extCount != 3 {
		logger.Error("required_extensions_missing", "found", extCount, "expected", 3)
		os.Exit(1)
	}
	logger.Info("extensions_verified", "extensions", []string{"pg_search", "vector", "pg_trgm"})
	logger.Info("migrate_exit", "status", "success")
}

func runGoose(ctx context.Context, databaseURL string) error {
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	db := stdlib.OpenDBFromPool(pool)
	defer func() { _ = db.Close() }()

	dir := migrationsDir()
	if err := goose.SetDialect("postgres"); err != nil {
		return err
	}
	if err := goose.UpContext(ctx, db, dir); err != nil {
		return err
	}
	return nil
}

func migrationsDir() string {
	if v := os.Getenv("MIGRATIONS_DIR"); v != "" {
		return v
	}
	// Container layout: /app/migrations; local layout: ./db/migrations.
	candidates := []string{
		"/app/migrations",
		"db/migrations",
		filepath.Join("backend", "db", "migrations"),
	}
	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && info.IsDir() {
			return c
		}
	}
	return "db/migrations"
}

var _ = errors.New
