package worker

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Dhaval-pathak/flash-sale-ticketing-system/internal/domain"
)

type memOutboxRepo struct {
	mu       sync.Mutex
	events   map[string]domain.OutboxEvent
	expireFn func(ctx context.Context) (*domain.ExpireResult, error)
}

func newMemOutboxRepo(evts ...domain.OutboxEvent) *memOutboxRepo {
	m := &memOutboxRepo{events: make(map[string]domain.OutboxEvent)}
	for _, e := range evts {
		m.events[e.ID] = e
	}
	return m
}

func (r *memOutboxRepo) ClaimPendingOutbox(_ context.Context, limit int, lease time.Duration) ([]domain.OutboxEvent, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	now := time.Now()
	out := make([]domain.OutboxEvent, 0, limit)
	for id, e := range r.events {
		if e.Status == "PENDING" && !e.NextRetryAt.After(now) {
			e.NextRetryAt = now.Add(lease)
			r.events[id] = e
			out = append(out, e)
			if len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

func (r *memOutboxRepo) MarkOutboxPublished(_ context.Context, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	e := r.events[id]
	e.Status = "PUBLISHED"
	now := time.Now()
	e.PublishedAt = &now
	e.LastError = nil
	r.events[id] = e
	return nil
}

func (r *memOutboxRepo) MarkOutboxFailed(_ context.Context, id, errMsg string, nextRetryAt time.Time, deadLetter bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	e := r.events[id]
	e.Attempts++
	e.NextRetryAt = nextRetryAt
	e.LastError = &errMsg
	if deadLetter {
		e.Status = "DEAD_LETTER"
	} else {
		e.Status = "PENDING"
	}
	r.events[id] = e
	return nil
}

func (r *memOutboxRepo) ExpirePendingReservations(ctx context.Context) (*domain.ExpireResult, error) {
	if r.expireFn != nil {
		return r.expireFn(ctx)
	}
	return &domain.ExpireResult{Message: "ok", Restored: []domain.RestoredReservation{}}, nil
}

type stubPublisher struct {
	fail      bool
	inFlight  atomic.Int64
	maxSeen   atomic.Int64
	published atomic.Int64
}

func (p *stubPublisher) Publish(_ context.Context, _ domain.OutboxEvent) error {
	cur := p.inFlight.Add(1)
	for {
		prev := p.maxSeen.Load()
		if cur <= prev || p.maxSeen.CompareAndSwap(prev, cur) {
			break
		}
	}
	time.Sleep(15 * time.Millisecond)
	p.inFlight.Add(-1)

	if p.fail {
		return errors.New("broker unavailable")
	}
	p.published.Add(1)
	return nil
}

func TestEngine_BoundedPoolPublishesConcurrently(t *testing.T) {
	var evts []domain.OutboxEvent
	for i := 0; i < 20; i++ {
		evts = append(evts, domain.OutboxEvent{
			ID:          string(rune('a' + i)),
			EventType:   "reservation.created",
			Payload:     json.RawMessage(`{"ok":true}`),
			Status:      "PENDING",
			MaxAttempts: 5,
			NextRetryAt: time.Now().Add(-time.Second),
		})
	}

	repo := newMemOutboxRepo(evts...)
	pub := &stubPublisher{}
	eng := NewEngine(repo, pub, Options{PoolSize: 4, BatchSize: 50})

	stats, err := eng.RelayBatch(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if stats.Claimed != 20 || stats.Published != 20 {
		t.Fatalf("expected 20 claimed & published, got %+v", stats)
	}
	if pub.maxSeen.Load() > 4 {
		t.Fatalf("worker pool exceeded bound of 4: max concurrent=%d", pub.maxSeen.Load())
	}
}

func TestEngine_RetriesAndMovesToDeadLetter(t *testing.T) {
	repo := newMemOutboxRepo(domain.OutboxEvent{
		ID:          "evt_fail_1",
		EventType:   "order.confirmed",
		Payload:     json.RawMessage(`{"orderId":"ord_1"}`),
		Status:      "PENDING",
		Attempts:    1,
		MaxAttempts: 2,
		NextRetryAt: time.Now().Add(-time.Second),
	})
	pub := &stubPublisher{fail: true}
	eng := NewEngine(repo, pub, Options{PoolSize: 2, MaxAttempts: 2, BaseBackoff: 10 * time.Millisecond})

	stats, err := eng.RelayBatch(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if stats.DeadLetter != 1 {
		t.Fatalf("expected 1 dead-lettered event, got %+v", stats)
	}

	got := repo.events["evt_fail_1"]
	if got.Status != "DEAD_LETTER" || got.Attempts != 2 {
		t.Fatalf("expected DEAD_LETTER with 2 attempts, got status=%s attempts=%d", got.Status, got.Attempts)
	}
}

func TestEngine_RunGracefulShutdown(t *testing.T) {
	repo := newMemOutboxRepo()
	pub := &stubPublisher{}
	eng := NewEngine(repo, pub, Options{
		OutboxPollEvery: 20 * time.Millisecond,
		ExpirePollEvery: 20 * time.Millisecond,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()

	if err := eng.Run(ctx); err != nil {
		t.Fatalf("expected graceful nil return on context cancel, got %v", err)
	}
}
