package httpapi

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Dhaval-pathak/flash-sale-ticketing-system/internal/domain"
)

// BurstRequest configures an adjustable server-side load test (up to 100,000 calls).
type BurstRequest struct {
	TotalCalls     int    `json:"totalCalls"`
	Concurrency    int    `json:"concurrency"`
	EventID        string `json:"eventId"`
	TicketType     string `json:"ticketType"`
	UseRateLimiter bool   `json:"useRateLimiter"`
}

// BurstStatus reports real-time progress and latency stats of the active or latest burst run.
type BurstStatus struct {
	Running        bool      `json:"running"`
	BurstID        string    `json:"burstId"`
	EventID        string    `json:"eventId"`
	TicketType     string    `json:"ticketType"`
	UseRateLimiter bool      `json:"useRateLimiter"`
	TotalCalls     int       `json:"totalCalls"`
	Concurrency    int       `json:"concurrency"`
	Completed      int64     `json:"completed"`
	Created201     int64     `json:"created201"`
	Conflict409    int64     `json:"conflict409"`
	RateLimited429 int64     `json:"rateLimited429"`
	Errors5xx      int64     `json:"errors5xx"`
	ElapsedMs      int64     `json:"elapsedMs"`
	RPS            float64   `json:"rps"`
	P50Ms          float64   `json:"p50Ms"`
	P95Ms          float64   `json:"p95Ms"`
	P99Ms          float64   `json:"p99Ms"`
	StartedAt      time.Time `json:"startedAt,omitempty"`
	FinishedAt     *time.Time `json:"finishedAt,omitempty"`
}

type burstRunner struct {
	mu      sync.Mutex
	cancel  context.CancelFunc
	current *burstRun
}

type burstRun struct {
	id             string
	req            BurstRequest
	startedAt      time.Time
	finishedAt     atomic.Pointer[time.Time]
	running        atomic.Bool
	completed      atomic.Int64
	created201     atomic.Int64
	conflict409    atomic.Int64
	rateLimited429 atomic.Int64
	errors5xx      atomic.Int64

	latMu     sync.Mutex
	latencies []float64
}

func newBurstRunner() *burstRunner {
	return &burstRunner{}
}

func (b *burstRunner) Start(s *Server, req BurstRequest) (BurstStatus, error) {
	if req.TotalCalls <= 0 {
		req.TotalCalls = 1000
	}
	if req.TotalCalls > 100000 {
		req.TotalCalls = 100000
	}
	if req.Concurrency <= 0 {
		req.Concurrency = 100
	}
	if req.Concurrency > 400 {
		req.Concurrency = 400
	}
	if req.EventID == "" {
		req.EventID = "evt_diljit_blr"
	}
	if req.TicketType == "" {
		req.TicketType = "VIP"
	}

	b.mu.Lock()
	if b.current != nil && b.current.running.Load() {
		st := b.current.snapshot()
		b.mu.Unlock()
		return st, fmt.Errorf("a burst test (%s) is already running", st.BurstID)
	}

	ctx, cancel := context.WithCancel(context.Background())
	run := &burstRun{
		id:        fmt.Sprintf("burst_%d", time.Now().UnixMilli()),
		req:       req,
		startedAt: time.Now(),
		latencies: make([]float64, 0, 2000),
	}
	run.running.Store(true)
	b.cancel = cancel
	b.current = run
	b.mu.Unlock()

	s.logger.Info("burst test started",
		"burst_id", run.id,
		"total_calls", req.TotalCalls,
		"concurrency", req.Concurrency,
		"event_id", req.EventID,
		"ticket_type", req.TicketType,
		"rate_limiter", req.UseRateLimiter,
	)

	go func() {
		defer cancel()
		run.execute(ctx, s)
		now := time.Now()
		run.finishedAt.Store(&now)
		run.running.Store(false)
		st := run.snapshot()
		s.logger.Info("burst test finished",
			"burst_id", st.BurstID,
			"completed", st.Completed,
			"created_201", st.Created201,
			"conflict_409", st.Conflict409,
			"rate_limited_429", st.RateLimited429,
			"errors_5xx", st.Errors5xx,
			"rps", fmt.Sprintf("%.1f", st.RPS),
		)
	}()

	return run.snapshot(), nil
}

func (b *burstRunner) Stop() BurstStatus {
	b.mu.Lock()
	cancel := b.cancel
	run := b.current
	b.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if run == nil {
		return BurstStatus{}
	}
	return run.snapshot()
}

func (b *burstRunner) Status() BurstStatus {
	b.mu.Lock()
	run := b.current
	b.mu.Unlock()
	if run == nil {
		return BurstStatus{}
	}
	return run.snapshot()
}

func (r *burstRun) execute(ctx context.Context, s *Server) {
	users := []string{"usr_alice", "usr_bob", "usr_charlie"}
	var nextIdx atomic.Int64
	sampleRate := 1
	if r.req.TotalCalls > 1000 {
		sampleRate = r.req.TotalCalls / 500
	}

	var wg sync.WaitGroup
	wg.Add(r.req.Concurrency)
	for w := 0; w < r.req.Concurrency; w++ {
		go func() {
			defer wg.Done()
			for {
				if ctx.Err() != nil {
					return
				}
				idx := int(nextIdx.Add(1) - 1)
				if idx >= r.req.TotalCalls {
					return
				}

				userID := users[idx%len(users)]
				t0 := time.Now()
				status, errMsg := r.fireOne(ctx, s, userID, idx)
				lat := time.Since(t0)

				r.completed.Add(1)
				switch status {
				case 201:
					r.created201.Add(1)
				case 409:
					r.conflict409.Add(1)
				case 429:
					r.rateLimited429.Add(1)
				default:
					if status >= 500 {
						r.errors5xx.Add(1)
					}
				}

				sample := (idx%sampleRate == 0) || status == 201 || status >= 500
				if sample {
					ms := float64(lat.Microseconds()) / 1000.0
					r.latMu.Lock()
					if len(r.latencies) < 4000 {
						r.latencies = append(r.latencies, ms)
					}
					r.latMu.Unlock()
				}
				if s.tracker != nil {
					s.tracker.RecordSample("POST", "/api/reserve", status, lat, errMsg, "burst", sample)
				}
			}
		}()
	}
	wg.Wait()
}

func (r *burstRun) fireOne(ctx context.Context, s *Server, userID string, idx int) (int, string) {
	if r.req.UseRateLimiter && s.limiter != nil {
		dec, err := s.limiter.Allow(ctx, "user:"+userID)
		if err == nil && !dec.Allowed {
			s.metrics.RateLimitedTotal.Add(1)
			return 429, "rate limit exceeded"
		}
	}

	_, err := s.repo.Reserve(ctx, domain.ReserveRequest{
		UserID:         userID,
		EventID:        r.req.EventID,
		TicketType:     r.req.TicketType,
		Quantity:       1,
		IdempotencyKey: fmt.Sprintf("%s_%d", r.id, idx),
	})
	if err != nil {
		var stockErr *domain.StockConflictError
		switch {
		case errors.As(err, &stockErr), errors.Is(err, domain.ErrConflict), errors.Is(err, domain.ErrSeatUnavailable):
			s.metrics.ReservationsConflict.Add(1)
			return 409, err.Error()
		default:
			return 500, err.Error()
		}
	}

	s.metrics.ReservationsTotal.Add(1)
	return 201, ""
}

func (r *burstRun) snapshot() BurstStatus {
	fin := r.finishedAt.Load()
	end := time.Now()
	if fin != nil {
		end = *fin
	}
	elapsed := end.Sub(r.startedAt)
	completed := r.completed.Load()
	rps := 0.0
	if elapsed.Seconds() > 0 {
		rps = float64(completed) / elapsed.Seconds()
	}

	r.latMu.Lock()
	lats := make([]float64, len(r.latencies))
	copy(lats, r.latencies)
	r.latMu.Unlock()

	sort.Float64s(lats)
	pct := func(p float64) float64 {
		if len(lats) == 0 {
			return 0
		}
		return lats[int(float64(len(lats)-1)*p)]
	}

	return BurstStatus{
		Running:        r.running.Load(),
		BurstID:        r.id,
		EventID:        r.req.EventID,
		TicketType:     r.req.TicketType,
		UseRateLimiter: r.req.UseRateLimiter,
		TotalCalls:     r.req.TotalCalls,
		Concurrency:    r.req.Concurrency,
		Completed:      completed,
		Created201:     r.created201.Load(),
		Conflict409:    r.conflict409.Load(),
		RateLimited429: r.rateLimited429.Load(),
		Errors5xx:      r.errors5xx.Load(),
		ElapsedMs:      elapsed.Milliseconds(),
		RPS:            rps,
		P50Ms:          pct(0.50),
		P95Ms:          pct(0.95),
		P99Ms:          pct(0.99),
		StartedAt:      r.startedAt,
		FinishedAt:     fin,
	}
}
