package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Dhaval-pathak/flash-sale-ticketing-system/internal/domain"
	"github.com/Dhaval-pathak/flash-sale-ticketing-system/internal/store"
	"github.com/redis/go-redis/v9"
)

// EventPublisher delivers outbox domain events to an external stream or broker.
type EventPublisher interface {
	Publish(ctx context.Context, evt domain.OutboxEvent) error
}

// RedisStreamPublisher publishes outbox events onto a Redis Stream (XADD).
type RedisStreamPublisher struct {
	client    *redis.Client
	streamKey string
}

// NewRedisStreamPublisher creates a Redis Streams publisher.
func NewRedisStreamPublisher(client *redis.Client, streamKey string) *RedisStreamPublisher {
	return &RedisStreamPublisher{
		client:    client,
		streamKey: streamKey,
	}
}

// Publish appends the outbox event to a Redis Stream (XADD), falling back to RPUSH+PUBLISH on Redis <5.0.
func (p *RedisStreamPublisher) Publish(ctx context.Context, evt domain.OutboxEvent) error {
	if p.client == nil {
		return fmt.Errorf("redis client not configured")
	}
	err := p.client.XAdd(ctx, &redis.XAddArgs{
		Stream: p.streamKey,
		MaxLen: 10000,
		Approx: true,
		Values: map[string]any{
			"id":             evt.ID,
			"aggregate_type": evt.AggregateType,
			"aggregate_id":   evt.AggregateID,
			"event_type":     evt.EventType,
			"payload":        string(evt.Payload),
		},
	}).Err()
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "unknown command") {
		msg, mErr := json.Marshal(evt)
		if mErr != nil {
			return mErr
		}
		pipe := p.client.TxPipeline()
		pipe.LPush(ctx, p.streamKey+":queue", msg)
		pipe.LTrim(ctx, p.streamKey+":queue", 0, 9999)
		pipe.Publish(ctx, p.streamKey, msg)
		_, pipeErr := pipe.Exec(ctx)
		return pipeErr
	}
	return err
}

// LogPublisher acts as a fallback publisher when Redis is disabled or unavailable.
type LogPublisher struct {
	logger *slog.Logger
}

// NewLogPublisher creates a structured-logging publisher.
func NewLogPublisher(logger *slog.Logger) *LogPublisher {
	if logger == nil {
		logger = slog.Default()
	}
	return &LogPublisher{logger: logger}
}

// Publish logs the delivered event.
func (p *LogPublisher) Publish(_ context.Context, evt domain.OutboxEvent) error {
	p.logger.Info("outbox event published (log sink)",
		"event_id", evt.ID,
		"event_type", evt.EventType,
		"aggregate_id", evt.AggregateID,
	)
	return nil
}

// RelayStats summarizes a single outbox relay batch execution.
type RelayStats struct {
	Claimed    int `json:"claimed"`
	Published  int `json:"published"`
	Retried    int `json:"retried"`
	DeadLetter int `json:"deadLetter"`
}

// Options configures worker pool concurrency, polling intervals, and retry policy.
type Options struct {
	PoolSize         int
	BatchSize        int
	MaxAttempts      int
	BaseBackoff      time.Duration
	ClaimLease       time.Duration
	OutboxPollEvery  time.Duration
	ExpirePollEvery  time.Duration
	Logger           *slog.Logger
}

// Engine coordinates concurrent outbox delivery and hold expiration sweeps.
type Engine struct {
	repo      store.OutboxRepository
	publisher EventPublisher
	opts      Options
	logger    *slog.Logger
}

// NewEngine constructs a worker Engine with safe defaults.
func NewEngine(repo store.OutboxRepository, publisher EventPublisher, opts Options) *Engine {
	if opts.PoolSize <= 0 {
		opts.PoolSize = 8
	}
	if opts.BatchSize <= 0 {
		opts.BatchSize = 50
	}
	if opts.MaxAttempts <= 0 {
		opts.MaxAttempts = 5
	}
	if opts.BaseBackoff <= 0 {
		opts.BaseBackoff = 500 * time.Millisecond
	}
	if opts.ClaimLease <= 0 {
		opts.ClaimLease = 30 * time.Second
	}
	if opts.OutboxPollEvery <= 0 {
		opts.OutboxPollEvery = time.Second
	}
	if opts.ExpirePollEvery <= 0 {
		opts.ExpirePollEvery = 10 * time.Second
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}

	return &Engine{
		repo:      repo,
		publisher: publisher,
		opts:      opts,
		logger:    logger,
	}
}

// Run executes the expiration and outbox relay loops until ctx is cancelled, draining active work cleanly.
func (e *Engine) Run(ctx context.Context) error {
	outboxTicker := time.NewTicker(e.opts.OutboxPollEvery)
	expireTicker := time.NewTicker(e.opts.ExpirePollEvery)
	defer outboxTicker.Stop()
	defer expireTicker.Stop()

	e.logger.Info("worker engine started",
		"pool_size", e.opts.PoolSize,
		"outbox_poll", e.opts.OutboxPollEvery,
		"expire_poll", e.opts.ExpirePollEvery,
	)

	// Run initial cycle on boot so stale rows recover promptly.
	if _, err := e.ExpireOnce(ctx); err != nil {
		e.logger.Warn("initial expiration sweep failed", "error", err)
	}
	if _, err := e.RelayBatch(ctx); err != nil {
		e.logger.Warn("initial outbox relay failed", "error", err)
	}

	for {
		select {
		case <-ctx.Done():
			e.logger.Info("worker engine shutting down cleanly")
			return nil
		case <-outboxTicker.C:
			if _, err := e.RelayBatch(ctx); err != nil && ctx.Err() == nil {
				e.logger.Error("outbox relay error", "error", err)
			}
		case <-expireTicker.C:
			res, err := e.ExpireOnce(ctx)
			if err != nil && ctx.Err() == nil {
				e.logger.Error("expiration sweep error", "error", err)
				continue
			}
			if res != nil && res.ExpiredCount > 0 {
				e.logger.Info("expired holds restored", "count", res.ExpiredCount)
			}
		}
	}
}

// ExpireOnce runs one expiration sweep cycle.
func (e *Engine) ExpireOnce(ctx context.Context) (*domain.ExpireResult, error) {
	return e.repo.ExpirePendingReservations(ctx)
}

// RelayBatch claims due outbox events and fans delivery out across a bounded goroutine pool.
func (e *Engine) RelayBatch(ctx context.Context) (RelayStats, error) {
	events, err := e.repo.ClaimPendingOutbox(ctx, e.opts.BatchSize, e.opts.ClaimLease)
	if err != nil {
		return RelayStats{}, err
	}
	if len(events) == 0 {
		return RelayStats{}, nil
	}

	workers := e.opts.PoolSize
	if len(events) < workers {
		workers = len(events)
	}

	jobs := make(chan domain.OutboxEvent, len(events))
	var published atomic.Int64
	var retried atomic.Int64
	var deadLettered atomic.Int64

	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			for evt := range jobs {
				if err := e.processEvent(ctx, evt); err != nil {
					if e.shouldDeadLetter(evt) {
						deadLettered.Add(1)
					} else {
						retried.Add(1)
					}
					continue
				}
				published.Add(1)
			}
		}()
	}

sendLoop:
	for _, evt := range events {
		select {
		case <-ctx.Done():
			break sendLoop
		case jobs <- evt:
		}
	}
	close(jobs)
	wg.Wait()

	return RelayStats{
		Claimed:    len(events),
		Published:  int(published.Load()),
		Retried:    int(retried.Load()),
		DeadLetter: int(deadLettered.Load()),
	}, nil
}

func (e *Engine) processEvent(ctx context.Context, evt domain.OutboxEvent) error {
	pubCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	err := e.publisher.Publish(pubCtx, evt)
	if err == nil {
		return e.repo.MarkOutboxPublished(ctx, evt.ID)
	}

	deadLetter := e.shouldDeadLetter(evt)
	nextRetry := time.Now().Add(e.backoffDuration(evt.Attempts + 1))
	if markErr := e.repo.MarkOutboxFailed(ctx, evt.ID, err.Error(), nextRetry, deadLetter); markErr != nil {
		e.logger.Error("failed updating outbox retry state", "event_id", evt.ID, "error", markErr)
	}
	return err
}

func (e *Engine) shouldDeadLetter(evt domain.OutboxEvent) bool {
	maxAttempts := evt.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = e.opts.MaxAttempts
	}
	return evt.Attempts+1 >= maxAttempts
}

func (e *Engine) backoffDuration(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	mult := math.Pow(2, float64(attempt-1))
	d := time.Duration(float64(e.opts.BaseBackoff) * mult)
	const maxBackoff = 60 * time.Second
	if d > maxBackoff {
		return maxBackoff
	}
	return d
}
