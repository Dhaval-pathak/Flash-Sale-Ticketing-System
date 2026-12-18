package domain

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

var (
	ErrNotFound           = errors.New("resource not found")
	ErrBadRequest         = errors.New("invalid request")
	ErrForbidden          = errors.New("forbidden")
	ErrUserBlocked        = errors.New("user is blocked from purchasing tickets")
	ErrSaleNotActive      = errors.New("ticket sale is not active")
	ErrInsufficientStock  = errors.New("insufficient ticket inventory")
	ErrConflict           = errors.New("optimistic concurrency conflict")
	ErrReservationExpired = errors.New("reservation has expired")
)

// StockConflictError carries remaining vs requested counts for HTTP 409 responses.
type StockConflictError struct {
	Remaining int
	Requested int
}

func (e *StockConflictError) Error() string {
	return fmt.Sprintf("insufficient ticket inventory: remaining=%d requested=%d", e.Remaining, e.Requested)
}

func (e *StockConflictError) Is(target error) bool {
	return target == ErrInsufficientStock
}

// User represents a buyer account.
type User struct {
	ID        string    `json:"id"`
	Email     string    `json:"email"`
	Name      string    `json:"name"`
	IsBlocked bool      `json:"is_blocked"`
	CreatedAt time.Time `json:"created_at"`
}

// EventTier mirrors event_inventory_view consumed by the React frontend.
type EventTier struct {
	EventID           string `json:"event_id"`
	Title             string `json:"title"`
	TicketType        string `json:"ticket_type"`
	TotalCapacity     int    `json:"total_capacity"`
	RemainingCapacity int    `json:"remaining_capacity"`
	Price             string `json:"price"`
}

// ReserveRequest represents POST /api/reserve payload.
type ReserveRequest struct {
	UserID           string `json:"userId"`
	EventID          string `json:"eventId"`
	TicketType       string `json:"ticketType"`
	Quantity         int    `json:"quantity"`
	IdempotencyKey   string `json:"idempotencyKey"`
	ExpiresInSeconds int    `json:"expiresInSeconds"`
}

// ReserveResponse represents the created or replayed reservation payload.
type ReserveResponse struct {
	Message        string    `json:"message,omitempty"`
	ReservationID  string    `json:"reservationId"`
	UserID         string    `json:"userId"`
	UserName       string    `json:"userName,omitempty"`
	EventID        string    `json:"eventId"`
	EventTitle     string    `json:"eventTitle,omitempty"`
	TicketType     string    `json:"ticketType"`
	Quantity       int       `json:"quantity"`
	PricePerTicket string    `json:"pricePerTicket,omitempty"`
	TotalPrice     string    `json:"totalPrice,omitempty"`
	Status         string    `json:"status"`
	ExpiresAt      time.Time `json:"expiresAt"`
	Replayed       bool      `json:"-"`
}

// ReservationItem represents a reservation row returned by GET /api/reservations.
type ReservationItem struct {
	ReservationID  string    `json:"reservationId"`
	UserID         string    `json:"userId"`
	UserName       string    `json:"userName"`
	UserEmail      string    `json:"userEmail"`
	EventID        string    `json:"eventId"`
	EventTitle     string    `json:"eventTitle"`
	TicketType     string    `json:"ticketType"`
	Quantity       int       `json:"quantity"`
	PricePerTicket string    `json:"pricePerTicket"`
	TotalPrice     string    `json:"totalPrice"`
	Status         string    `json:"status"`
	ExpiresAt      time.Time `json:"expiresAt"`
	CreatedAt      time.Time `json:"createdAt"`
}

// ReservationDetail represents GET /api/reservations/{id}.
type ReservationDetail struct {
	ID               string     `json:"id"`
	UserID           string     `json:"user_id"`
	UserName         string     `json:"user_name"`
	EventID          string     `json:"event_id"`
	EventTitle       string     `json:"event_title"`
	TicketType       string     `json:"ticket_type"`
	Quantity         int        `json:"quantity"`
	PricePerTicket   string     `json:"price_per_ticket"`
	Status           string     `json:"status"`
	ExpiresAt        time.Time  `json:"expires_at"`
	CreatedAt        time.Time  `json:"created_at"`
	PaidAt           *time.Time `json:"paid_at,omitempty"`
	PaymentReference *string    `json:"payment_reference,omitempty"`
}

// CheckoutRequest represents POST /api/checkout/{reservationId} payload.
type CheckoutRequest struct {
	UserID           string `json:"userId"`
	PaymentReference string `json:"paymentReference"`
	IdempotencyKey   string `json:"idempotencyKey"`
}

// CheckoutResponse represents a confirmed or idempotently replayed order.
type CheckoutResponse struct {
	Message          string    `json:"message"`
	OrderID          string    `json:"orderId"`
	ReservationID    string    `json:"reservationId"`
	UserID           string    `json:"userId"`
	EventID          string    `json:"eventId"`
	EventTitle       string    `json:"eventTitle,omitempty"`
	TicketType       string    `json:"ticketType"`
	Quantity         int       `json:"quantity"`
	Amount           string    `json:"amount"`
	PaymentReference string    `json:"paymentReference,omitempty"`
	Status           string    `json:"status"`
	CreatedAt        time.Time `json:"createdAt"`
	Replayed         bool      `json:"-"`
}

// OrderItem matches the snake_case order fields expected by ui/src/App.jsx.
type OrderItem struct {
	ID            string    `json:"id"`
	ReservationID string    `json:"reservation_id"`
	UserID        string    `json:"user_id"`
	UserName      string    `json:"user_name,omitempty"`
	EventID       string    `json:"event_id"`
	EventTitle    string    `json:"event_title"`
	TicketType    string    `json:"ticket_type"`
	Quantity      int       `json:"quantity"`
	Amount        string    `json:"amount"`
	Status        string    `json:"status"`
	CreatedAt     time.Time `json:"created_at"`
}

// OutboxEvent models an atomic domain event queued for async delivery.
type OutboxEvent struct {
	ID            string          `json:"id"`
	AggregateType string          `json:"aggregate_type"`
	AggregateID   string          `json:"aggregate_id"`
	EventType     string          `json:"event_type"`
	Payload       json.RawMessage `json:"payload"`
	Status        string          `json:"status"`
	Attempts      int             `json:"attempts"`
	MaxAttempts   int             `json:"max_attempts"`
	NextRetryAt   time.Time       `json:"next_retry_at"`
	LastError     *string         `json:"last_error,omitempty"`
	CreatedAt     time.Time       `json:"created_at"`
	PublishedAt   *time.Time      `json:"published_at,omitempty"`
}

// RestoredReservation summarizes an expired hold released back into inventory.
type RestoredReservation struct {
	ReservationID string `json:"reservationId"`
	TicketType    string `json:"ticketType"`
	Quantity      int    `json:"quantity"`
}

// ExpireResult is returned by POST /api/worker/expire-now.
type ExpireResult struct {
	Message      string                `json:"message"`
	ExpiredCount int                   `json:"expiredCount"`
	Restored     []RestoredReservation `json:"restored"`
}
