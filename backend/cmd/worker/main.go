package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"lensadata/backend/internal/config"
	"lensadata/backend/internal/database"
	"lensadata/backend/internal/jobs"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	cfg, err := config.Load()
	if err != nil {
		logger.Error("config_error", "error", err)
		os.Exit(1)
	}
	logger = slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: cfg.LogLevelValue()}))
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	pool, err := database.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		logger.Error("db_connect_failed", "error", err)
		os.Exit(1)
	}
	defer pool.Close()

	errCh := make(chan error, 1)
	client, err := jobs.StartWorker(ctx, cfg, pool.Pool, logger, errCh)
	if err != nil {
		logger.Error("river_worker_failed", "error", err)
		os.Exit(1)
	}
	logger.Info("job_worker_started", "env", cfg.AppEnv)

	select {
	case <-ctx.Done():
		logger.Info("job_worker_shutting_down")
	case err := <-errCh:
		logger.Error("job_worker_stopped_unexpectedly", "error", err)
	}

	stopCtx, stopCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer stopCancel()
	if err := client.Stop(stopCtx); err != nil {
		logger.Error("job_worker_stop_error", "error", err)
	}
}
