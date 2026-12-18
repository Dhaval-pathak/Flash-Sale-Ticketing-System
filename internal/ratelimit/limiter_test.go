package ratelimit

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestMemoryLimiter_EnforcesWindowAndResets(t *testing.T) {
	now := time.Unix(1700000000, 0)
	lim := NewMemoryLimiter(3, 10*time.Second)
	lim.nowFn = func() time.Time { return now }

	ctx := context.Background()

	for i := 0; i < 3; i++ {
		d, err := lim.Allow(ctx, "usr_alice")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !d.Allowed {
			t.Fatalf("expected request %d to be allowed", i+1)
		}
	}

	blocked, err := lim.Allow(ctx, "usr_alice")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if blocked.Allowed {
		t.Fatalf("expected 4th request within window to be rejected")
	}

	// Other key remains unaffected.
	other, _ := lim.Allow(ctx, "usr_bob")
	if !other.Allowed {
		t.Fatalf("expected separate key usr_bob to be allowed")
	}

	// Advance past sliding window.
	now = now.Add(11 * time.Second)
	afterReset, _ := lim.Allow(ctx, "usr_alice")
	if !afterReset.Allowed {
		t.Fatalf("expected request after window expiration to be allowed")
	}
}

func TestMemoryLimiter_ConcurrentRaceSafe(t *testing.T) {
	lim := NewMemoryLimiter(25, 5*time.Second)
	ctx := context.Background()

	var allowed atomic.Int64
	var rejected atomic.Int64
	var wg sync.WaitGroup

	const goroutines = 80
	wg.Add(goroutines)
	for i := 0; i < goroutines; i++ {
		go func() {
			defer wg.Done()
			d, err := lim.Allow(ctx, "hot_ip")
			if err != nil {
				t.Errorf("unexpected error: %v", err)
				return
			}
			if d.Allowed {
				allowed.Add(1)
			} else {
				rejected.Add(1)
			}
		}()
	}
	wg.Wait()

	if allowed.Load() != 25 {
		t.Fatalf("expected strictly 25 allowed, got %d", allowed.Load())
	}
	if rejected.Load() != 55 {
		t.Fatalf("expected strictly 55 rejected, got %d", rejected.Load())
	}
}
