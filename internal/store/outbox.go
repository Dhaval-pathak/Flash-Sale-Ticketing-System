package store

import (
	"context"
	"time"

	"github.com/Dhaval-pathak/flash-sale-ticketing-system/internal/domain"
	"github.com/jackc/pgx/v5"
)

// OutboxRepository coordinates atomic claiming, publishing, retry backoff, and DLQ state updates.
type OutboxRepository interface {
	ClaimPendingOutbox(ctx context.Context, limit int, lease time.Duration) ([]domain.OutboxEvent, error)
	MarkOutboxPublished(ctx context.Context, id string) error
	MarkOutboxFailed(ctx context.Context, id, errMsg string, nextRetryAt time.Time, deadLetter bool) error
	ExpirePendingReservations(ctx context.Context) (*domain.ExpireResult, error)
}

// ClaimPendingOutbox locks a batch of due outbox rows with SKIP LOCKED and extends a short visibility lease.
func (s *Store) ClaimPendingOutbox(ctx context.Context, limit int, lease time.Duration) ([]domain.OutboxEvent, error) {
	if limit <= 0 {
		limit = 50
	}
	if lease <= 0 {
		lease = 30 * time.Second
	}

	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rows, err := tx.Query(ctx, `
		WITH due AS (
			SELECT id
			FROM outbox_events
			WHERE status = 'PENDING' AND next_retry_at <= NOW()
			ORDER BY created_at ASC
			LIMIT $1
			FOR UPDATE SKIP LOCKED
		)
		UPDATE outbox_events o
		SET next_retry_at = NOW() + ($2 * INTERVAL '1 millisecond')
		FROM due
		WHERE o.id = due.id
		RETURNING o.id, o.aggregate_type, o.aggregate_id, o.event_type, o.payload, o.status,
		          o.attempts, o.max_attempts, o.next_retry_at, o.last_error, o.created_at, o.published_at
	`, limit, lease.Milliseconds())
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	events := make([]domain.OutboxEvent, 0)
	for rows.Next() {
		var e domain.OutboxEvent
		if err := rows.Scan(
			&e.ID,
			&e.AggregateType,
			&e.AggregateID,
			&e.EventType,
			&e.Payload,
			&e.Status,
			&e.Attempts,
			&e.MaxAttempts,
			&e.NextRetryAt,
			&e.LastError,
			&e.CreatedAt,
			&e.PublishedAt,
		); err != nil {
			return nil, err
		}
		events = append(events, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}

	return events, nil
}

// MarkOutboxPublished marks an outbox event as delivered.
func (s *Store) MarkOutboxPublished(ctx context.Context, id string) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE outbox_events
		SET status = 'PUBLISHED',
		    published_at = NOW(),
		    last_error = NULL
		WHERE id = $1
	`, id)
	return err
}

// MarkOutboxFailed increments attempts and either schedules retry or moves the event to DEAD_LETTER.
func (s *Store) MarkOutboxFailed(ctx context.Context, id, errMsg string, nextRetryAt time.Time, deadLetter bool) error {
	nextStatus := "PENDING"
	if deadLetter {
		nextStatus = "DEAD_LETTER"
	}

	_, err := s.pool.Exec(ctx, `
		UPDATE outbox_events
		SET attempts = attempts + 1,
		    status = $2,
		    next_retry_at = $3,
		    last_error = $4
		WHERE id = $1
	`, id, nextStatus, nextRetryAt, errMsg)
	return err
}

// ListOutbox returns recent outbox events for observability and debugging.
func (s *Store) ListOutbox(ctx context.Context, limit int) ([]domain.OutboxEvent, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}

	rows, err := s.pool.Query(ctx, `
		SELECT id, aggregate_type, aggregate_id, event_type, payload, status,
		       attempts, max_attempts, next_retry_at, last_error, created_at, published_at
		FROM outbox_events
		ORDER BY created_at DESC
		LIMIT $1
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	events := make([]domain.OutboxEvent, 0)
	for rows.Next() {
		var e domain.OutboxEvent
		if err := rows.Scan(
			&e.ID,
			&e.AggregateType,
			&e.AggregateID,
			&e.EventType,
			&e.Payload,
			&e.Status,
			&e.Attempts,
			&e.MaxAttempts,
			&e.NextRetryAt,
			&e.LastError,
			&e.CreatedAt,
			&e.PublishedAt,
		); err != nil {
			return nil, err
		}
		events = append(events, e)
	}
	return events, rows.Err()
}

// OutboxCounts returns aggregated outbox queue status counts for the Ops Telemetry dashboard.
func (s *Store) OutboxCounts(ctx context.Context) (pending, published, deadLetter int, err error) {
	rows, err := s.pool.Query(ctx, `
		SELECT status, COUNT(*)::int
		FROM outbox_events
		GROUP BY status
	`)
	if err != nil {
		return 0, 0, 0, err
	}
	defer rows.Close()

	for rows.Next() {
		var st string
		var cnt int
		if err := rows.Scan(&st, &cnt); err != nil {
			return 0, 0, 0, err
		}
		switch st {
		case "PENDING":
			pending = cnt
		case "PUBLISHED":
			published = cnt
		case "DEAD_LETTER":
			deadLetter = cnt
		}
	}
	return pending, published, deadLetter, rows.Err()
}
