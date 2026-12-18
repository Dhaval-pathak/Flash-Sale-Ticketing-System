package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Dhaval-pathak/flash-sale-ticketing-system/internal/domain"
	"github.com/Dhaval-pathak/flash-sale-ticketing-system/internal/ratelimit"
)

type fakeRepo struct {
	mu           sync.Mutex
	stock        int
	reservations map[string]domain.ReservationDetail
	idempotency  map[string]string
	orders       map[string]domain.CheckoutResponse
	outbox       []domain.OutboxEvent
	seq          int
}

func newFakeRepo(initialVIP int) *fakeRepo {
	return &fakeRepo{
		stock:        initialVIP,
		reservations: make(map[string]domain.ReservationDetail),
		idempotency:  make(map[string]string),
		orders:       make(map[string]domain.CheckoutResponse),
	}
}

func (f *fakeRepo) Ping(context.Context) error { return nil }

func (f *fakeRepo) ListUsers(context.Context) ([]domain.User, error) {
	return []domain.User{{ID: "usr_alice", Name: "Alice Demo", Email: "alice@example.com"}}, nil
}

func (f *fakeRepo) ListEvents(context.Context) ([]domain.EventTier, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return []domain.EventTier{{
		EventID:           "evt_demo_concert",
		Title:             "Demo Concert",
		TicketType:        "VIP",
		TotalCapacity:     10,
		RemainingCapacity: f.stock,
		Price:             "99.99",
	}}, nil
}

func (f *fakeRepo) GetEvent(_ context.Context, eventID string) ([]domain.EventTier, error) {
	if eventID != "evt_demo_concert" {
		return nil, domain.ErrNotFound
	}
	return f.ListEvents(context.Background())
}

func (f *fakeRepo) ListReservations(_ context.Context, userID string) ([]domain.ReservationItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]domain.ReservationItem, 0)
	for _, r := range f.reservations {
		if userID == "" || r.UserID == userID {
			out = append(out, domain.ReservationItem{
				ReservationID: r.ID,
				UserID:        r.UserID,
				UserName:      r.UserName,
				EventID:       r.EventID,
				EventTitle:    r.EventTitle,
				TicketType:    r.TicketType,
				Quantity:      r.Quantity,
				Status:        r.Status,
				ExpiresAt:     r.ExpiresAt,
				CreatedAt:     r.CreatedAt,
			})
		}
	}
	return out, nil
}

func (f *fakeRepo) GetReservation(_ context.Context, id string) (*domain.ReservationDetail, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.reservations[id]
	if !ok {
		return nil, domain.ErrNotFound
	}
	return &r, nil
}

func (f *fakeRepo) Reserve(_ context.Context, req domain.ReserveRequest) (*domain.ReserveResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if req.EventID == "" || req.TicketType == "" {
		return nil, domain.ErrBadRequest
	}
	qty := req.Quantity
	if qty == 0 {
		qty = 1
	}

	if req.IdempotencyKey != "" {
		if existingID, ok := f.idempotency[req.IdempotencyKey]; ok {
			r := f.reservations[existingID]
			return &domain.ReserveResponse{
				Message:       "Reservation retrieved from idempotency key",
				ReservationID: r.ID,
				UserID:        r.UserID,
				EventID:       r.EventID,
				TicketType:    r.TicketType,
				Quantity:      r.Quantity,
				Status:        r.Status,
				ExpiresAt:     r.ExpiresAt,
				Replayed:      true,
			}, nil
		}
	}

	if f.stock < qty {
		return nil, &domain.StockConflictError{Remaining: f.stock, Requested: qty}
	}

	f.stock -= qty
	f.seq++
	id := fmt.Sprintf("res_%d", f.seq)
	exp := time.Now().Add(5 * time.Minute)
	if req.ExpiresInSeconds < 0 {
		exp = time.Now().Add(-10 * time.Second)
	}
	uid := req.UserID
	if uid == "" {
		uid = "usr_alice"
	}

	f.reservations[id] = domain.ReservationDetail{
		ID:         id,
		UserID:     uid,
		UserName:   "Alice Demo",
		EventID:    req.EventID,
		EventTitle: "Demo Concert",
		TicketType: req.TicketType,
		Quantity:   qty,
		Status:     "PENDING",
		ExpiresAt:  exp,
		CreatedAt:  time.Now(),
	}
	if req.IdempotencyKey != "" {
		f.idempotency[req.IdempotencyKey] = id
	}

	return &domain.ReserveResponse{
		ReservationID: id,
		UserID:        uid,
		EventID:       req.EventID,
		TicketType:    req.TicketType,
		Quantity:      qty,
		TotalPrice:    "99.99",
		Status:        "PENDING",
		ExpiresAt:     exp,
	}, nil
}

func (f *fakeRepo) Checkout(_ context.Context, reservationID string, _ domain.CheckoutRequest) (*domain.CheckoutResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if ord, ok := f.orders[reservationID]; ok {
		ord.Replayed = true
		return &ord, nil
	}
	r, ok := f.reservations[reservationID]
	if !ok {
		return nil, domain.ErrNotFound
	}
	if r.Status == "EXPIRED" || !r.ExpiresAt.After(time.Now()) {
		return nil, domain.ErrReservationExpired
	}
	r.Status = "PAID"
	f.reservations[reservationID] = r
	ord := domain.CheckoutResponse{
		Message:       "Checkout successful",
		OrderID:       "ord_" + reservationID,
		ReservationID: reservationID,
		UserID:        r.UserID,
		EventID:       r.EventID,
		TicketType:    r.TicketType,
		Quantity:      r.Quantity,
		Amount:        "99.99",
		Status:        "PAID",
		CreatedAt:     time.Now(),
	}
	f.orders[reservationID] = ord
	return &ord, nil
}

func (f *fakeRepo) ListOrders(context.Context, string) ([]domain.OrderItem, error) {
	return []domain.OrderItem{}, nil
}

func (f *fakeRepo) GetOrder(_ context.Context, id string) (*domain.OrderItem, error) {
	return nil, domain.ErrNotFound
}

func (f *fakeRepo) ExpirePendingReservations(context.Context) (*domain.ExpireResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	restored := make([]domain.RestoredReservation, 0)
	for id, r := range f.reservations {
		if r.Status == "PENDING" && !r.ExpiresAt.After(time.Now()) {
			r.Status = "EXPIRED"
			f.reservations[id] = r
			f.stock += r.Quantity
			restored = append(restored, domain.RestoredReservation{
				ReservationID: id,
				TicketType:    r.TicketType,
				Quantity:      r.Quantity,
			})
		}
	}
	return &domain.ExpireResult{
		Message:      "Expiration sweep completed",
		ExpiredCount: len(restored),
		Restored:     restored,
	}, nil
}

func (f *fakeRepo) AdminReset(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stock = 10
	f.reservations = make(map[string]domain.ReservationDetail)
	f.orders = make(map[string]domain.CheckoutResponse)
	return nil
}

func (f *fakeRepo) ListOutbox(context.Context, int) ([]domain.OutboxEvent, error) {
	return f.outbox, nil
}

func TestHandlers_ConcurrentReservationsNeverOversell(t *testing.T) {
	repo := newFakeRepo(5)
	router := NewRouter(repo, ratelimit.NewMemoryLimiter(1000, time.Minute), nil, nil)

	var created atomic.Int64
	var conflicts atomic.Int64
	var wg sync.WaitGroup

	const racers = 50
	wg.Add(racers)
	for i := 0; i < racers; i++ {
		go func(idx int) {
			defer wg.Done()
			body, _ := json.Marshal(domain.ReserveRequest{
				UserID:     fmt.Sprintf("usr_%d", idx),
				EventID:    "evt_demo_concert",
				TicketType: "VIP",
				Quantity:   1,
			})
			req := httptest.NewRequest(http.MethodPost, "/api/reserve", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			switch rec.Code {
			case http.StatusCreated:
				created.Add(1)
			case http.StatusConflict:
				conflicts.Add(1)
			default:
				t.Errorf("unexpected status %d: %s", rec.Code, rec.Body.String())
			}
		}(i)
	}
	wg.Wait()

	if created.Load() != 5 {
		t.Fatalf("expected strictly 5 reservations created, got %d", created.Load())
	}
	if conflicts.Load() != 45 {
		t.Fatalf("expected strictly 45 conflicts, got %d", conflicts.Load())
	}
	if repo.stock != 0 {
		t.Fatalf("expected remaining stock 0, got %d", repo.stock)
	}
}

func TestHandlers_IdempotencyAndExpiredCheckoutAndRateLimit(t *testing.T) {
	repo := newFakeRepo(10)
	router := NewRouter(repo, ratelimit.NewMemoryLimiter(5, time.Minute), nil, nil)

	// 1. Idempotency replay returns 200 and same ID
	payload := `{"userId":"usr_alice","eventId":"evt_demo_concert","ticketType":"VIP","quantity":2,"idempotencyKey":"idem_abc"}`
	req1 := httptest.NewRequest(http.MethodPost, "/api/reserve", bytes.NewBufferString(payload))
	rec1 := httptest.NewRecorder()
	router.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d", rec1.Code)
	}

	req2 := httptest.NewRequest(http.MethodPost, "/api/reserve", bytes.NewBufferString(payload))
	rec2 := httptest.NewRecorder()
	router.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200 replay, got %d", rec2.Code)
	}

	// 2. Expired hold checkout returns 410 Gone
	expPayload := `{"userId":"usr_alice","eventId":"evt_demo_concert","ticketType":"VIP","quantity":1,"expiresInSeconds":-1}`
	expReq := httptest.NewRequest(http.MethodPost, "/api/reserve", bytes.NewBufferString(expPayload))
	expRec := httptest.NewRecorder()
	router.ServeHTTP(expRec, expReq)
	var expResp domain.ReserveResponse
	_ = json.Unmarshal(expRec.Body.Bytes(), &expResp)

	chkReq := httptest.NewRequest(http.MethodPost, "/api/checkout/"+expResp.ReservationID, nil)
	chkRec := httptest.NewRecorder()
	router.ServeHTTP(chkRec, chkReq)
	if chkRec.Code != http.StatusGone {
		t.Fatalf("expected 410 Gone on expired hold, got %d", chkRec.Code)
	}

	// 3. Bursting past rate limit returns 429
	for i := 0; i < 3; i++ {
		r := httptest.NewRequest(http.MethodPost, "/api/reserve", bytes.NewBufferString(payload))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
	}
	r429 := httptest.NewRequest(http.MethodPost, "/api/reserve", bytes.NewBufferString(payload))
	w429 := httptest.NewRecorder()
	router.ServeHTTP(w429, r429)
	if w429.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 Too Many Requests, got %d", w429.Code)
	}
}
