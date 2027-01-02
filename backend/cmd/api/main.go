package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"

	"lensadata/backend/internal/auth"
	"lensadata/backend/internal/config"
	"lensadata/backend/internal/database"
	"lensadata/backend/internal/httpapi"
	"lensadata/backend/internal/jobs"
)

func main() {
	preCfg := &config.Config{LogLevel: os.Getenv("LOG_LEVEL")}
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: preCfg.LogLevelValue()}))
	slog.SetDefault(logger)

	cfg, err := config.Load()
	if err != nil {
		logger.Error("config_error", "error", err)
		os.Exit(1)
	}
	logger = slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: cfg.LogLevelValue()}))
	slog.SetDefault(logger)

	ctx := context.Background()
	pool, err := database.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		logger.Error("db_connect_failed", "error", err)
		os.Exit(1)
	}
	defer pool.Close()

	signer := auth.NewSigner(cfg.SessionSecret, cfg.SessionTTL)
	loader := auth.NewLoader(pool)

	enqueuer, err := jobs.NewEnqueuer(pool.Pool)
	if err != nil {
		logger.Error("river_client_failed", "error", err)
		os.Exit(1)
	}

	auditWriter := httpapi.NewAuditWriter(pool)
	if cfg.AlertWebhookURL != "" {
		auditWriter.SetPiiGapAlertEnqueue(enqueuer.EnqueuePiiGapAlertTx)
	}
	if cfg.VectorSearchEnabled {
		auditWriter.SetEmbedSyncEnqueue(enqueuer.EnqueueEmbedSyncTx)
	}
	ingestHandler, err := httpapi.NewIngestionHandler(
		auditWriter, cfg.IngestionServiceToken, logger,
	)
	if err != nil {
		logger.Error("ingestion_schema_failed", "error", err)
		os.Exit(1)
	}

	server := httpapi.NewServer(httpapi.Deps{
		Config:      cfg,
		Pool:        pool,
		Signer:      signer,
		Loader:      loader,
		Logger:      logger,
		Ingestion:   ingestHandler,
		DbtUploadEnqueue:    enqueuer.EnqueueDbtUploadTx,
		SnowflakeRunEnqueue: enqueuer.EnqueueSnowflakeIngestTx,
		PowerbiRunEnqueue:   enqueuer.EnqueuePowerbiIngestTx,
		PiiGapAlertEnqueue:  enqueuer.EnqueuePiiGapAlertTx,
		EmbedSyncEnqueue:    enqueuer.EnqueueEmbedSync,
		PingEnqueue: func(ctx context.Context, userID uuid.UUID) (httpapi.PingResult, error) {
			res, err := enqueuer.EnqueuePing(ctx, userID)
			if err != nil {
				return httpapi.PingResult{}, err
			}
			return httpapi.PingResult{JobID: res.JobID, Status: res.Status, EnqueuedAt: res.EnqueuedAt}, nil
		},
	})

	authMW := &auth.Middleware{Signer: signer, Loader: loader}

	r := chi.NewRouter()
	r.Use(httpapi.RequestIDMiddleware)
	r.Use(httpapi.SecurityHeadersMiddleware)
	r.Use(httpapi.RecoverMiddleware(logger))
	r.Use(httpapi.AccessLogMiddleware(logger))
	r.Use(httpapi.CSRFOriginMiddlewareWithOptions(cfg.TrustForwardedHost))
	r.Use(httpapi.DefaultMaxBodyBytesMiddleware(2 << 20))
	r.Use(middleware.Compress(5))
	server.Routes(r, authMW)

	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           r,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      185 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	go func() {
		logger.Info("api_starting", "addr", cfg.HTTPAddr, "env", cfg.AppEnv)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("api_listen_failed", "error", err)
			os.Exit(1)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	logger.Info("api_shutting_down")
	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Error("api_shutdown_error", "error", err)
	}
}
