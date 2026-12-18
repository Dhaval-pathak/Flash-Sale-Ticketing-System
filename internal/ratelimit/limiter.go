package ratelimit

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// Decision captures the outcome of a rate-limit check.
type Decision struct {
	Allowed   bool
	Remaining int
	ResetAt   time.Time
}

// Limiter checks whether a caller key is permitted within the active window.
type Limiter interface {
	Allow(ctx context.Context, key string) (Decision, error)
}

// slidingWindowScript atomically prunes expired hits, checks limit, and records the hit.
var slidingWindowScript = redis.NewScript(`
local key = KEYS[1]
local now_ms = tonumber(ARGV[1])
local window_ms = tonumber(ARGV[2])
local limit = tonumber(ARGV[3])
local member = ARGV[4]

redis.call('ZREMRANGEBYSCORE', key, 0, now_ms - window_ms)
local count = redis.call('ZCARD', key)
if count >= limit then
  local oldest = redis.call('ZRANGE', key, 0, 0, 'WITHSCORES')
  local reset_ms = now_ms + window_ms
  if oldest[2] then
    reset_ms = tonumber(oldest[2]) + window_ms
  end
  return {0, 0, reset_ms}
end

redis.call('ZADD', key, now_ms, member)
redis.call('PEXPIRE', key, window_ms)
return {1, limit - count - 1, now_ms + window_ms}
`)

// RedisLimiter enforces a distributed sliding-window limit with an in-memory fallback.
type RedisLimiter struct {
	client   *redis.Client
	limit    int
	window   time.Duration
	fallback *MemoryLimiter
	nowFn    func() time.Time
	seq      sync.Mutex
	counter  uint64
}

// NewRedisLimiter creates a Redis-backed limiter that falls back to MemoryLimiter if Redis is unreachable.
func NewRedisLimiter(client *redis.Client, limit int, window time.Duration) *RedisLimiter {
	return &RedisLimiter{
		client:   client,
		limit:    limit,
		window:   window,
		fallback: NewMemoryLimiter(limit, window),
		nowFn:    time.Now,
	}
}

func (r *RedisLimiter) nextMember(now int64) string {
	r.seq.Lock()
	r.counter++
	c := r.counter
	r.seq.Unlock()
	return fmt.Sprintf("%d-%d", now, c)
}

// Allow checks whether key has remaining quota in the current sliding window.
func (r *RedisLimiter) Allow(ctx context.Context, key string) (Decision, error) {
	if r.client == nil {
		return r.fallback.Allow(ctx, key)
	}

	now := r.nowFn()
	nowMs := now.UnixMilli()
	windowMs := r.window.Milliseconds()
	redisKey := "rl:flashsale:" + key

	vals, err := slidingWindowScript.Run(ctx, r.client, []string{redisKey}, nowMs, windowMs, r.limit, r.nextMember(nowMs)).Int64Slice()
	if err != nil || len(vals) < 3 {
		// Fail open to local in-memory limiter so transient Redis issues do not halt checkout.
		return r.fallback.Allow(ctx, key)
	}

	return Decision{
		Allowed:   vals[0] == 1,
		Remaining: int(vals[1]),
		ResetAt:   time.UnixMilli(vals[2]),
	}, nil
}

// MemoryLimiter is a goroutine-safe sliding-window rate limiter using sync.Mutex.
type MemoryLimiter struct {
	mu     sync.Mutex
	limit  int
	window time.Duration
	hits   map[string][]time.Time
	nowFn  func() time.Time
}

// NewMemoryLimiter constructs an in-process sliding-window rate limiter.
func NewMemoryLimiter(limit int, window time.Duration) *MemoryLimiter {
	return &MemoryLimiter{
		limit:  limit,
		window: window,
		hits:   make(map[string][]time.Time),
		nowFn:  time.Now,
	}
}

// Allow checks and records a request timestamp for key under a mutex lock.
func (m *MemoryLimiter) Allow(_ context.Context, key string) (Decision, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	now := m.nowFn()
	cutoff := now.Add(-m.window)

	existing := m.hits[key]
	pruned := existing[:0]
	for _, ts := range existing {
		if ts.After(cutoff) {
			pruned = append(pruned, ts)
		}
	}

	if len(pruned) >= m.limit {
		m.hits[key] = pruned
		resetAt := pruned[0].Add(m.window)
		return Decision{
			Allowed:   false,
			Remaining: 0,
			ResetAt:   resetAt,
		}, nil
	}

	pruned = append(pruned, now)
	m.hits[key] = pruned

	return Decision{
		Allowed:   true,
		Remaining: m.limit - len(pruned),
		ResetAt:   now.Add(m.window),
	}, nil
}
