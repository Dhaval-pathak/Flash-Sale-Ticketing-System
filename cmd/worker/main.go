package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Dhaval-pathak/flash-sale-ticketing-system/internal/config"
	"github.com/Dhaval-pathak/flash-sale-ticketing-system/internal/store"
	"github.com/Dhaval-pathak/flash-sale-ticketing-system/internal/worker"
	"github.com/redis/go-redis/v9"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	cfg := config.Load()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	dbStore, err := connectPostgres(ctx, cfg.DatabaseURL, logger)
	if err != nil {
		logger.Error("worker failed connecting to postgres", "error", err)
		os.Exit(1)
	}
	defer dbStore.Close()

	if err := dbStore.EnsureSchemaAndSeed(ctx); err != nil {
		logger.Error("worker failed schema check", "error", err)
		os.Exit(1)
	}

	var publisher worker.EventPublisher = worker.NewLogPublisher(logger)
	if opts, err := redis.ParseURL(cfg.RedisURL); err == nil {
		rdb := redis.NewClient(opts)
		defer func() { _ = rdb.Close() }()
		pingCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		if err := rdb.Ping(pingCtx).Err(); err == nil {
			publisher = worker.NewRedisStreamPublisher(rdb, cfg.RedisStreamKey)
			logger.Info("worker publishing outbox events to Redis Streams", "stream", cfg.RedisStreamKey)
		} else {
			logger.Warn("redis unreachable; using structured log outbox sink", "error", err)
		}
		cancel()
	}

	engine := worker.NewEngine(dbStore, publisher, worker.Options{
		PoolSize:        cfg.WorkerPoolSize,
		BatchSize:       cfg.OutboxBatchSize,
		MaxAttempts:     cfg.OutboxMaxAttempts,
		BaseBackoff:     cfg.OutboxBaseBackoff,
		OutboxPollEvery: cfg.OutboxPollEvery,
		ExpirePollEvery: cfg.WorkerPollEvery,
		Logger:          logger,
	})

	if err := engine.Run(ctx); err != nil {
		logger.Error("worker stopped with error", "error", err)
		os.Exit(1)
	}
}

func connectPostgres(ctx context.Context, dbURL string, logger *slog.Logger) (*store.Store, error) {
	var lastErr error
	for attempt := 1; attempt <= 10; attempt++ {
		s, err := store.New(ctx, dbURL)
		if err == nil {
			return s, nil
		}
		lastErr = err
		logger.Warn("worker waiting for postgres", "attempt", attempt, "error", err)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	return nil, lastErr
}
