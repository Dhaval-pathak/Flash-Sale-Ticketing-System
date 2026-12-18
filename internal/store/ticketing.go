package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/Dhaval-pathak/flash-sale-ticketing-system/internal/domain"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// TicketingRepository defines transactional ticketing operations consumed by HTTP handlers.
type TicketingRepository interface {
	Ping(ctx context.Context) error
	ListUsers(ctx context.Context) ([]domain.User, error)
	ListEvents(ctx context.Context) ([]domain.EventTier, error)
	GetEvent(ctx context.Context, eventID string) ([]domain.EventTier, error)
	ListReservations(ctx context.Context, userID string) ([]domain.ReservationItem, error)
	GetReservation(ctx context.Context, id string) (*domain.ReservationDetail, error)
	Reserve(ctx context.Context, req domain.ReserveRequest) (*domain.ReserveResponse, error)
	Checkout(ctx context.Context, reservationID string, req domain.CheckoutRequest) (*domain.CheckoutResponse, error)
	ListOrders(ctx context.Context, userID string) ([]domain.OrderItem, error)
	GetOrder(ctx context.Context, id string) (*domain.OrderItem, error)
	ExpirePendingReservations(ctx context.Context) (*domain.ExpireResult, error)
	AdminReset(ctx context.Context) error
	ListOutbox(ctx context.Context, limit int) ([]domain.OutboxEvent, error)
}

// ListUsers returns all buyer accounts ordered by creation timestamp.
func (s *Store) ListUsers(ctx context.Context) ([]domain.User, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, email, name, is_blocked, created_at
		FROM users
		ORDER BY created_at ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	users := make([]domain.User, 0)
	for rows.Next() {
		var u domain.User
		if err := rows.Scan(&u.ID, &u.Email, &u.Name, &u.IsBlocked, &u.CreatedAt); err != nil {
			return nil, err
		}
		users = append(users, u)
	}
	return users, rows.Err()
}

// ListEvents returns active inventory tiers sorted deterministically (VIP first via price DESC).
func (s *Store) ListEvents(ctx context.Context) ([]domain.EventTier, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT event_id, title, ticket_type, total_capacity, remaining_capacity, price::text
		FROM event_inventory_view
		ORDER BY event_id ASC, price DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	tiers := make([]domain.EventTier, 0)
	for rows.Next() {
		var t domain.EventTier
		if err := rows.Scan(&t.EventID, &t.Title, &t.TicketType, &t.TotalCapacity, &t.RemainingCapacity, &t.Price); err != nil {
			return nil, err
		}
		tiers = append(tiers, t)
	}
	return tiers, rows.Err()
}

// GetEvent returns tiers for a single event or ErrNotFound if no rows exist.
func (s *Store) GetEvent(ctx context.Context, eventID string) ([]domain.EventTier, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT event_id, title, ticket_type, total_capacity, remaining_capacity, price::text
		FROM event_inventory_view
		WHERE event_id = $1
		ORDER BY price DESC
	`, eventID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	tiers := make([]domain.EventTier, 0)
	for rows.Next() {
		var t domain.EventTier
		if err := rows.Scan(&t.EventID, &t.Title, &t.TicketType, &t.TotalCapacity, &t.RemainingCapacity, &t.Price); err != nil {
			return nil, err
		}
		tiers = append(tiers, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(tiers) == 0 {
		return nil, domain.ErrNotFound
	}
	return tiers, nil
}

// ListReservations returns up to 25 reservations optionally filtered by userID.
func (s *Store) ListReservations(ctx context.Context, userID string) ([]domain.ReservationItem, error) {
	var userFilter *string
	if strings.TrimSpace(userID) != "" {
		userFilter = &userID
	}

	rows, err := s.pool.Query(ctx, `
		SELECT
			r.id,
			r.user_id,
			u.name,
			u.email,
			r.event_id,
			e.title,
			r.ticket_type,
			r.quantity,
			COALESCE(ti.price::text, '0.00'),
			COALESCE((ti.price * r.quantity)::numeric(10,2)::text, '0.00'),
			r.status,
			r.expires_at,
			r.created_at
		FROM reservations r
		JOIN users u ON u.id = r.user_id
		JOIN events e ON e.id = r.event_id
		LEFT JOIN ticket_inventory ti ON ti.event_id = r.event_id AND ti.ticket_type = r.ticket_type
		WHERE ($1::text IS NULL OR r.user_id = $1)
		ORDER BY
			CASE
				WHEN r.status = 'PENDING' THEN 1
				WHEN r.status = 'PAID' THEN 2
				ELSE 3
			END,
			r.created_at DESC
		LIMIT 25
	`, userFilter)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]domain.ReservationItem, 0)
	for rows.Next() {
		var item domain.ReservationItem
		if err := rows.Scan(
			&item.ReservationID,
			&item.UserID,
			&item.UserName,
			&item.UserEmail,
			&item.EventID,
			&item.EventTitle,
			&item.TicketType,
			&item.Quantity,
			&item.PricePerTicket,
			&item.TotalPrice,
			&item.Status,
			&item.ExpiresAt,
			&item.CreatedAt,
		); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// GetReservation looks up a single reservation by ID.
func (s *Store) GetReservation(ctx context.Context, id string) (*domain.ReservationDetail, error) {
	var d domain.ReservationDetail
	err := s.pool.QueryRow(ctx, `
		SELECT
			r.id,
			r.user_id,
			u.name,
			r.event_id,
			e.title,
			r.ticket_type,
			r.quantity,
			COALESCE(ti.price::text, '0.00'),
			r.status,
			r.expires_at,
			r.created_at,
			r.paid_at,
			r.payment_reference
		FROM reservations r
		JOIN events e ON e.id = r.event_id
		JOIN users u ON u.id = r.user_id
		LEFT JOIN ticket_inventory ti ON ti.event_id = r.event_id AND ti.ticket_type = r.ticket_type
		WHERE r.id = $1
	`, id).Scan(
		&d.ID,
		&d.UserID,
		&d.UserName,
		&d.EventID,
		&d.EventTitle,
		&d.TicketType,
		&d.Quantity,
		&d.PricePerTicket,
		&d.Status,
		&d.ExpiresAt,
		&d.CreatedAt,
		&d.PaidAt,
		&d.PaymentReference,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &d, nil
}

// Reserve atomically acquires a row lock on ticket_inventory, decrements stock, inserts a PENDING hold, and writes an outbox event.
func (s *Store) Reserve(ctx context.Context, req domain.ReserveRequest) (*domain.ReserveResponse, error) {
	if req.EventID == "" || req.TicketType == "" {
		return nil, fmt.Errorf("%w: eventId and ticketType are required", domain.ErrBadRequest)
	}
	qty := req.Quantity
	if qty == 0 {
		qty = 1
	}
	if qty < 0 {
		return nil, fmt.Errorf("%w: quantity must be greater than 0", domain.ErrBadRequest)
	}
	expirySec := req.ExpiresInSeconds
	if expirySec <= 0 {
		expirySec = 300
	}

	if req.IdempotencyKey != "" {
		if replayed, ok, err := s.lookupReservationByIdempotency(ctx, req.IdempotencyKey); err != nil {
			return nil, err
		} else if ok {
			return replayed, nil
		}
	}

	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// 1. Resolve & validate buyer
	uid := req.UserID
	var userName string
	if uid != "" {
		var isBlocked bool
		err = tx.QueryRow(ctx, `SELECT id, name, is_blocked FROM users WHERE id = $1`, uid).Scan(&uid, &userName, &isBlocked)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("%w: user not found", domain.ErrNotFound)
		}
		if err != nil {
			return nil, err
		}
		if isBlocked {
			return nil, domain.ErrUserBlocked
		}
	} else {
		err = tx.QueryRow(ctx, `SELECT id, name FROM users ORDER BY created_at ASC LIMIT 1`).Scan(&uid, &userName)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("%w: no user configured", domain.ErrNotFound)
		}
		if err != nil {
			return nil, err
		}
	}

	// 2. Validate event and sale window
	var eventTitle, eventStatus string
	var saleStartsAt, saleEndsAt time.Time
	err = tx.QueryRow(ctx, `
		SELECT title, status, sale_starts_at, sale_ends_at
		FROM events
		WHERE id = $1
	`, req.EventID).Scan(&eventTitle, &eventStatus, &saleStartsAt, &saleEndsAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("%w: event not found", domain.ErrNotFound)
	}
	if err != nil {
		return nil, err
	}
	now := time.Now()
	if saleStartsAt.After(now) {
		return nil, fmt.Errorf("%w: ticket sale has not started yet", domain.ErrSaleNotActive)
	}
	if saleEndsAt.Before(now) {
		return nil, fmt.Errorf("%w: ticket sale has already ended", domain.ErrSaleNotActive)
	}

	// 3. Acquire pessimistic row-level lock on target ticket tier
	var invID, priceStr string
	var remaining, version int
	err = tx.QueryRow(ctx, `
		SELECT id, remaining_capacity, price::text, version
		FROM ticket_inventory
		WHERE event_id = $1 AND ticket_type = $2
		FOR UPDATE
	`, req.EventID, req.TicketType).Scan(&invID, &remaining, &priceStr, &version)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("%w: ticket type '%s' not found for this event", domain.ErrNotFound, req.TicketType)
	}
	if err != nil {
		return nil, err
	}

	if remaining < qty {
		return nil, &domain.StockConflictError{Remaining: remaining, Requested: qty}
	}

	// 4. Decrement stock with optimistic version guard inside the row lock
	tag, err := tx.Exec(ctx, `
		UPDATE ticket_inventory
		SET remaining_capacity = remaining_capacity - $1,
		    version = version + 1,
		    updated_at = NOW()
		WHERE id = $2 AND version = $3 AND remaining_capacity >= $1
	`, qty, invID, version)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, domain.ErrConflict
	}

	// 5. Insert PENDING reservation
	resID := generateID("res")
	var idemPtr *string
	if req.IdempotencyKey != "" {
		idemPtr = &req.IdempotencyKey
	}

	var expiresAt time.Time
	err = tx.QueryRow(ctx, `
		INSERT INTO reservations (id, user_id, event_id, ticket_type, quantity, status, expires_at, created_at, idempotency_key)
		VALUES ($1, $2, $3, $4, $5, 'PENDING', NOW() + ($6 * INTERVAL '1 second'), NOW(), $7)
		RETURNING expires_at
	`, resID, uid, req.EventID, req.TicketType, qty, expirySec, idemPtr).Scan(&expiresAt)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" && req.IdempotencyKey != "" {
			_ = tx.Rollback(ctx)
			if replayed, ok, lookupErr := s.lookupReservationByIdempotency(ctx, req.IdempotencyKey); lookupErr == nil && ok {
				return replayed, nil
			}
		}
		return nil, err
	}

	totalPrice := multiplyMoney(priceStr, qty)

	// 6. Write transactional outbox event in the same ACID commit
	payload, err := json.Marshal(map[string]any{
		"reservationId": resID,
		"userId":        uid,
		"eventId":       req.EventID,
		"ticketType":    req.TicketType,
		"quantity":      qty,
		"totalPrice":    totalPrice,
		"expiresAt":     expiresAt.UTC().Format(time.RFC3339),
	})
	if err != nil {
		return nil, err
	}

	outboxID := generateID("evt")
	_, err = tx.Exec(ctx, `
		INSERT INTO outbox_events (id, aggregate_type, aggregate_id, event_type, payload, status, next_retry_at, created_at)
		VALUES ($1, 'reservation', $2, 'reservation.created', $3, 'PENDING', NOW(), NOW())
	`, outboxID, resID, payload)
	if err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}

	return &domain.ReserveResponse{
		ReservationID:  resID,
		UserID:         uid,
		UserName:       userName,
		EventID:        req.EventID,
		EventTitle:     eventTitle,
		TicketType:     req.TicketType,
		Quantity:       qty,
		PricePerTicket: priceStr,
		TotalPrice:     totalPrice,
		Status:         "PENDING",
		ExpiresAt:      expiresAt,
		Replayed:       false,
	}, nil
}

func (s *Store) lookupReservationByIdempotency(ctx context.Context, key string) (*domain.ReserveResponse, bool, error) {
	var r domain.ReserveResponse
	err := s.pool.QueryRow(ctx, `
		SELECT id, user_id, event_id, ticket_type, quantity, status, expires_at
		FROM reservations
		WHERE idempotency_key = $1
	`, key).Scan(&r.ReservationID, &r.UserID, &r.EventID, &r.TicketType, &r.Quantity, &r.Status, &r.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	r.Message = "Reservation retrieved from idempotency key"
	r.Replayed = true
	return &r, true, nil
}

// Checkout idempotently finalizes payment for an active reservation and records an order + outbox event.
func (s *Store) Checkout(ctx context.Context, reservationID string, req domain.CheckoutRequest) (*domain.CheckoutResponse, error) {
	if strings.TrimSpace(reservationID) == "" {
		return nil, fmt.Errorf("%w: reservationId is required", domain.ErrBadRequest)
	}

	if existing, ok, err := s.lookupOrderByReservation(ctx, reservationID); err != nil {
		return nil, err
	} else if ok {
		return existing, nil
	}

	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var userID, eventID, eventTitle, ticketType, status, priceStr string
	var quantity int
	var expiresAt time.Time

	err = tx.QueryRow(ctx, `
		SELECT r.user_id, r.event_id, e.title, r.ticket_type, r.quantity, r.status, r.expires_at, ti.price::text
		FROM reservations r
		JOIN events e ON e.id = r.event_id
		JOIN ticket_inventory ti ON ti.event_id = r.event_id AND ti.ticket_type = r.ticket_type
		WHERE r.id = $1
		FOR UPDATE OF r
	`, reservationID).Scan(&userID, &eventID, &eventTitle, &ticketType, &quantity, &status, &expiresAt, &priceStr)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("%w: reservation not found", domain.ErrNotFound)
	}
	if err != nil {
		return nil, err
	}

	if req.UserID != "" && userID != req.UserID {
		return nil, fmt.Errorf("%w: reservation belongs to a different user", domain.ErrForbidden)
	}

	if status == "PAID" {
		_ = tx.Rollback(ctx)
		if existing, ok, lookupErr := s.lookupOrderByReservation(ctx, reservationID); lookupErr == nil && ok {
			return existing, nil
		}
		return nil, domain.ErrConflict
	}

	if status == "EXPIRED" || !expiresAt.After(time.Now()) {
		return nil, domain.ErrReservationExpired
	}

	if status != "PENDING" {
		return nil, fmt.Errorf("%w: invalid reservation status for checkout: %s", domain.ErrBadRequest, status)
	}

	orderID := generateID("ord")
	payRef := req.PaymentReference
	if payRef == "" {
		payRef = generateID("pay")
	}
	totalAmount := multiplyMoney(priceStr, quantity)

	var createdAt time.Time
	err = tx.QueryRow(ctx, `
		INSERT INTO orders (id, reservation_id, user_id, event_id, ticket_type, quantity, amount, status, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, 'PAID', NOW())
		RETURNING created_at
	`, orderID, reservationID, userID, eventID, ticketType, quantity, totalAmount).Scan(&createdAt)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			_ = tx.Rollback(ctx)
			if existing, ok, lookupErr := s.lookupOrderByReservation(ctx, reservationID); lookupErr == nil && ok {
				return existing, nil
			}
		}
		return nil, err
	}

	if _, err := tx.Exec(ctx, `
		UPDATE reservations
		SET status = 'PAID', paid_at = NOW(), payment_reference = $1
		WHERE id = $2
	`, payRef, reservationID); err != nil {
		return nil, err
	}

	payload, err := json.Marshal(map[string]any{
		"orderId":          orderID,
		"reservationId":    reservationID,
		"userId":           userID,
		"eventId":          eventID,
		"ticketType":       ticketType,
		"quantity":         quantity,
		"amount":           totalAmount,
		"paymentReference": payRef,
		"paidAt":           time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		return nil, err
	}

	outboxID := generateID("evt")
	if _, err := tx.Exec(ctx, `
		INSERT INTO outbox_events (id, aggregate_type, aggregate_id, event_type, payload, status, next_retry_at, created_at)
		VALUES ($1, 'order', $2, 'order.confirmed', $3, 'PENDING', NOW(), NOW())
	`, outboxID, orderID, payload); err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}

	return &domain.CheckoutResponse{
		Message:          "Checkout successful! Tickets confirmed.",
		OrderID:          orderID,
		ReservationID:    reservationID,
		UserID:           userID,
		EventID:          eventID,
		EventTitle:       eventTitle,
		TicketType:       ticketType,
		Quantity:         quantity,
		Amount:           totalAmount,
		PaymentReference: payRef,
		Status:           "PAID",
		CreatedAt:        createdAt,
		Replayed:         false,
	}, nil
}

func (s *Store) lookupOrderByReservation(ctx context.Context, reservationID string) (*domain.CheckoutResponse, bool, error) {
	var resp domain.CheckoutResponse
	err := s.pool.QueryRow(ctx, `
		SELECT o.id, o.reservation_id, o.user_id, o.event_id, e.title, o.ticket_type, o.quantity, o.amount::text, o.status, o.created_at
		FROM orders o
		JOIN events e ON e.id = o.event_id
		WHERE o.reservation_id = $1
	`, reservationID).Scan(
		&resp.OrderID,
		&resp.ReservationID,
		&resp.UserID,
		&resp.EventID,
		&resp.EventTitle,
		&resp.TicketType,
		&resp.Quantity,
		&resp.Amount,
		&resp.Status,
		&resp.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	resp.Message = "Order already completed (idempotent)"
	resp.Replayed = true
	return &resp, true, nil
}

// ListOrders returns confirmed orders optionally filtered by userID.
func (s *Store) ListOrders(ctx context.Context, userID string) ([]domain.OrderItem, error) {
	var userFilter *string
	if strings.TrimSpace(userID) != "" {
		userFilter = &userID
	}

	rows, err := s.pool.Query(ctx, `
		SELECT o.id, o.reservation_id, o.user_id, u.name, o.event_id, e.title, o.ticket_type, o.quantity, o.amount::text, o.status, o.created_at
		FROM orders o
		JOIN events e ON e.id = o.event_id
		JOIN users u ON u.id = o.user_id
		WHERE ($1::text IS NULL OR o.user_id = $1)
		ORDER BY o.created_at DESC
	`, userFilter)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	orders := make([]domain.OrderItem, 0)
	for rows.Next() {
		var o domain.OrderItem
		if err := rows.Scan(
			&o.ID,
			&o.ReservationID,
			&o.UserID,
			&o.UserName,
			&o.EventID,
			&o.EventTitle,
			&o.TicketType,
			&o.Quantity,
			&o.Amount,
			&o.Status,
			&o.CreatedAt,
		); err != nil {
			return nil, err
		}
		orders = append(orders, o)
	}
	return orders, rows.Err()
}

// GetOrder looks up a single order by ID.
func (s *Store) GetOrder(ctx context.Context, id string) (*domain.OrderItem, error) {
	var o domain.OrderItem
	err := s.pool.QueryRow(ctx, `
		SELECT o.id, o.reservation_id, o.user_id, u.name, o.event_id, e.title, o.ticket_type, o.quantity, o.amount::text, o.status, o.created_at
		FROM orders o
		JOIN events e ON e.id = o.event_id
		JOIN users u ON u.id = o.user_id
		WHERE o.id = $1
	`, id).Scan(
		&o.ID,
		&o.ReservationID,
		&o.UserID,
		&o.UserName,
		&o.EventID,
		&o.EventTitle,
		&o.TicketType,
		&o.Quantity,
		&o.Amount,
		&o.Status,
		&o.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &o, nil
}

// ExpirePendingReservations sweeps timed-out holds using FOR UPDATE SKIP LOCKED and restores inventory.
func (s *Store) ExpirePendingReservations(ctx context.Context) (*domain.ExpireResult, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rows, err := tx.Query(ctx, `
		SELECT id, event_id, ticket_type, quantity
		FROM reservations
		WHERE status = 'PENDING' AND expires_at <= NOW()
		FOR UPDATE SKIP LOCKED
	`)
	if err != nil {
		return nil, err
	}

	type expiredRow struct {
		id         string
		eventID    string
		ticketType string
		quantity   int
	}
	var batch []expiredRow
	for rows.Next() {
		var r expiredRow
		if err := rows.Scan(&r.id, &r.eventID, &r.ticketType, &r.quantity); err != nil {
			rows.Close()
			return nil, err
		}
		batch = append(batch, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	restored := make([]domain.RestoredReservation, 0, len(batch))
	for _, r := range batch {
		if _, err := tx.Exec(ctx, `UPDATE reservations SET status = 'EXPIRED' WHERE id = $1`, r.id); err != nil {
			return nil, err
		}

		if _, err := tx.Exec(ctx, `
			UPDATE ticket_inventory
			SET remaining_capacity = LEAST(total_capacity, remaining_capacity + $1),
			    version = version + 1,
			    updated_at = NOW()
			WHERE event_id = $2 AND ticket_type = $3
		`, r.quantity, r.eventID, r.ticketType); err != nil {
			return nil, err
		}

		payload, err := json.Marshal(map[string]any{
			"reservationId": r.id,
			"eventId":       r.eventID,
			"ticketType":    r.ticketType,
			"quantity":      r.quantity,
		})
		if err != nil {
			return nil, err
		}

		outboxID := generateID("evt")
		if _, err := tx.Exec(ctx, `
			INSERT INTO outbox_events (id, aggregate_type, aggregate_id, event_type, payload, status, next_retry_at, created_at)
			VALUES ($1, 'reservation', $2, 'reservation.expired', $3, 'PENDING', NOW(), NOW())
		`, outboxID, r.id, payload); err != nil {
			return nil, err
		}

		restored = append(restored, domain.RestoredReservation{
			ReservationID: r.id,
			TicketType:    r.ticketType,
			Quantity:      r.quantity,
		})
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}

	return &domain.ExpireResult{
		Message:      "Expiration sweep completed",
		ExpiredCount: len(restored),
		Restored:     restored,
	}, nil
}

// AdminReset clears transient orders/reservations/outbox rows and restores full inventory capacity.
func (s *Store) AdminReset(ctx context.Context) error {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	for _, stmt := range []string{
		`DELETE FROM orders`,
		`DELETE FROM reservations`,
		`DELETE FROM outbox_events`,
		`UPDATE ticket_inventory SET remaining_capacity = total_capacity, version = 0, updated_at = NOW()`,
	} {
		if _, err := tx.Exec(ctx, stmt); err != nil {
			return err
		}
	}

	return tx.Commit(ctx)
}

// multiplyMoney multiplies a decimal string (e.g. "99.99") by quantity using integer cents.
func multiplyMoney(priceStr string, qty int) string {
	parsed, err := strconv.ParseFloat(strings.TrimSpace(priceStr), 64)
	if err != nil {
		return "0.00"
	}
	cents := int64(math.Round(parsed*100)) * int64(qty)
	return fmt.Sprintf("%.2f", float64(cents)/100.0)
}
