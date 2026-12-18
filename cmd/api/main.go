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

	"github.com/Dhaval-pathak/flash-sale-ticketing-system/internal/config"
	"github.com/Dhaval-pathak/flash-sale-ticketing-system/internal/httpapi"
	"github.com/Dhaval-pathak/flash-sale-ticketing-system/internal/ratelimit"
	"github.com/Dhaval-pathak/flash-sale-ticketing-system/internal/store"
	"github.com/Dhaval-pathak/flash-sale-ticketing-system/internal/worker"
	"github.com/redis/go-redis/v9"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	cfg := config.Load()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	dbStore, err := connectWithRetry(ctx, cfg.DatabaseURL, logger)
	if err != nil {
		logger.Error("failed connecting to postgres", "error", err)
		os.Exit(1)
	}
	defer dbStore.Close()

	if err := dbStore.EnsureSchemaAndSeed(ctx); err != nil {
		logger.Error("failed initializing schema and seed data", "error", err)
		os.Exit(1)
	}

	rdb := connectRedis(ctx, cfg.RedisURL, logger)
	if rdb != nil {
		defer func() { _ = rdb.Close() }()
	}

	limiter := ratelimit.NewRedisLimiter(rdb, cfg.RateLimitMax, cfg.RateLimitWindow)

	var pub worker.EventPublisher = worker.NewLogPublisher(logger)
	if rdb != nil {
		pub = worker.NewRedisStreamPublisher(rdb, cfg.RedisStreamKey)
	}
	relayEngine := worker.NewEngine(dbStore, pub, worker.Options{
		PoolSize:    cfg.WorkerPoolSize,
		BatchSize:   cfg.OutboxBatchSize,
		MaxAttempts: cfg.OutboxMaxAttempts,
		BaseBackoff: cfg.OutboxBaseBackoff,
		Logger:      logger,
	})

	router := httpapi.NewRouter(dbStore, limiter, relayEngine, logger)
	srv := &http.Server{
		Addr:              ":" + cfg.APIPort,
		Handler:           router,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("flash-sale Go API listening", "port", cfg.APIPort)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case err := <-errCh:
		logger.Error("HTTP server error", "error", err)
		os.Exit(1)
	case <-ctx.Done():
		logger.Info("shutting down HTTP server gracefully")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Error("graceful shutdown failed", "error", err)
	}
}

func connectWithRetry(ctx context.Context, dbURL string, logger *slog.Logger) (*store.Store, error) {
	var lastErr error
	for attempt := 1; attempt <= 10; attempt++ {
		s, err := store.New(ctx, dbURL)
		if err == nil {
			return s, nil
		}
		lastErr = err
		logger.Warn("waiting for postgres", "attempt", attempt, "error", err)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	return nil, lastErr
}

func connectRedis(ctx context.Context, redisURL string, logger *slog.Logger) *redis.Client {
	opts, err := redis.ParseURL(redisURL)
	if err != nil {
		logger.Warn("invalid redis URL; using in-memory rate limit fallback", "error", err)
		return nil
	}
	rdb := redis.NewClient(opts)
	pingCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := rdb.Ping(pingCtx).Err(); err != nil {
		logger.Warn("redis unreachable at startup; using fallback", "error", err)
	}
	return rdb
}
