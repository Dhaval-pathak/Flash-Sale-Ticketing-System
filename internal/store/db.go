package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Store wraps a PostgreSQL connection pool for transactional ticketing and outbox operations.
type Store struct {
	pool *pgxpool.Pool
}

// New creates a Store backed by a configured pgxpool.Pool.
func New(ctx context.Context, databaseURL string) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	cfg.MaxConns = 25
	cfg.MinConns = 2
	cfg.MaxConnLifetime = 30 * time.Minute
	cfg.MaxConnIdleTime = 5 * time.Minute

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("connect pgx pool: %w", err)
	}

	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping postgres: %w", err)
	}

	return &Store{pool: pool}, nil
}

// Close releases all pooled database connections.
func (s *Store) Close() {
	if s.pool != nil {
		s.pool.Close()
	}
}

// Ping verifies database connectivity for /health checks.
func (s *Store) Ping(ctx context.Context) error {
	return s.pool.Ping(ctx)
}

// EnsureSchemaAndSeed guarantees required tables, outbox columns, view, and demo seed rows exist.
func (s *Store) EnsureSchemaAndSeed(ctx context.Context) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin schema sync: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Serialize DDL across concurrent API and worker startups to prevent pg_type race errors.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(74829103)`); err != nil {
		return fmt.Errorf("acquire schema advisory lock: %w", err)
	}

	ddl := `
CREATE TABLE IF NOT EXISTS users (
  id VARCHAR(64) PRIMARY KEY,
  email VARCHAR(255) UNIQUE NOT NULL,
  name VARCHAR(255) NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  is_blocked BOOLEAN NOT NULL DEFAULT FALSE
);

CREATE TABLE IF NOT EXISTS events (
  id VARCHAR(64) PRIMARY KEY,
  slug VARCHAR(255) UNIQUE NOT NULL,
  title VARCHAR(255) NOT NULL,
  description TEXT,
  venue VARCHAR(255),
  starts_at TIMESTAMPTZ NOT NULL,
  ends_at TIMESTAMPTZ NOT NULL,
  sale_starts_at TIMESTAMPTZ NOT NULL,
  sale_ends_at TIMESTAMPTZ NOT NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'ACTIVE',
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS ticket_inventory (
  id VARCHAR(64) PRIMARY KEY,
  event_id VARCHAR(64) NOT NULL REFERENCES events(id) ON DELETE CASCADE,
  ticket_type VARCHAR(64) NOT NULL,
  total_capacity INT NOT NULL,
  remaining_capacity INT NOT NULL,
  price NUMERIC(10,2) NOT NULL,
  version INT NOT NULL DEFAULT 0,
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  UNIQUE (event_id, ticket_type)
);

CREATE TABLE IF NOT EXISTS reservations (
  id VARCHAR(64) PRIMARY KEY,
  user_id VARCHAR(64) NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  event_id VARCHAR(64) NOT NULL REFERENCES events(id) ON DELETE CASCADE,
  ticket_type VARCHAR(64) NOT NULL,
  quantity INT NOT NULL CHECK (quantity > 0),
  status VARCHAR(32) NOT NULL DEFAULT 'PENDING',
  expires_at TIMESTAMPTZ NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  paid_at TIMESTAMPTZ,
  payment_reference VARCHAR(255),
  idempotency_key VARCHAR(255) UNIQUE
);

CREATE TABLE IF NOT EXISTS orders (
  id VARCHAR(64) PRIMARY KEY,
  reservation_id VARCHAR(64) NOT NULL UNIQUE REFERENCES reservations(id) ON DELETE CASCADE,
  user_id VARCHAR(64) NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  event_id VARCHAR(64) NOT NULL REFERENCES events(id) ON DELETE CASCADE,
  ticket_type VARCHAR(64) NOT NULL,
  quantity INT NOT NULL,
  amount NUMERIC(10,2) NOT NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'PAID',
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS outbox_events (
  id VARCHAR(64) PRIMARY KEY,
  aggregate_type VARCHAR(128) NOT NULL,
  aggregate_id VARCHAR(64) NOT NULL,
  event_type VARCHAR(128) NOT NULL,
  payload JSONB NOT NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'PENDING',
  attempts INT NOT NULL DEFAULT 0,
  max_attempts INT NOT NULL DEFAULT 5,
  next_retry_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  last_error TEXT,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  published_at TIMESTAMPTZ
);

ALTER TABLE outbox_events ADD COLUMN IF NOT EXISTS status VARCHAR(32) NOT NULL DEFAULT 'PENDING';
ALTER TABLE outbox_events ADD COLUMN IF NOT EXISTS attempts INT NOT NULL DEFAULT 0;
ALTER TABLE outbox_events ADD COLUMN IF NOT EXISTS max_attempts INT NOT NULL DEFAULT 5;
ALTER TABLE outbox_events ADD COLUMN IF NOT EXISTS next_retry_at TIMESTAMPTZ NOT NULL DEFAULT NOW();
ALTER TABLE outbox_events ADD COLUMN IF NOT EXISTS last_error TEXT;

CREATE INDEX IF NOT EXISTS idx_reservations_status_expires ON reservations (status, expires_at);
CREATE INDEX IF NOT EXISTS idx_outbox_events_published ON outbox_events (published_at);
CREATE INDEX IF NOT EXISTS idx_outbox_relay ON outbox_events (status, next_retry_at);

CREATE OR REPLACE VIEW event_inventory_view AS
SELECT e.id AS event_id, e.title, ti.ticket_type, ti.total_capacity, ti.remaining_capacity, ti.price
FROM events e
JOIN ticket_inventory ti ON ti.event_id = e.id
ORDER BY e.id ASC, ti.price DESC;
`
	if _, err := tx.Exec(ctx, ddl); err != nil {
		return fmt.Errorf("ensure schema: %w", err)
	}

	seed := `
INSERT INTO users (id, email, name, is_blocked)
VALUES
  ('usr_alice', 'alice@example.com', 'Alice Demo', FALSE),
  ('usr_bob', 'bob@example.com', 'Bob VIP', FALSE),
  ('usr_charlie', 'charlie@example.com', 'Charlie Fan', FALSE)
ON CONFLICT (id) DO UPDATE SET name = EXCLUDED.name, email = EXCLUDED.email;

INSERT INTO events (id, slug, title, description, venue, starts_at, ends_at, sale_starts_at, sale_ends_at, status)
VALUES (
  'evt_demo_concert',
  'demo-concert-2026',
  'Demo Concert',
  'A live high-concurrency flash sale demo event.',
  'Grand Arena',
  NOW() + INTERVAL '35 days',
  NOW() + INTERVAL '35 days' + INTERVAL '3 hours',
  NOW() - INTERVAL '1 hour',
  NOW() + INTERVAL '30 days',
  'ACTIVE'
)
ON CONFLICT (id) DO UPDATE SET
  sale_starts_at = EXCLUDED.sale_starts_at,
  sale_ends_at = EXCLUDED.sale_ends_at,
  status = 'ACTIVE';

INSERT INTO ticket_inventory (id, event_id, ticket_type, total_capacity, remaining_capacity, price, version)
VALUES
  ('inv_demo_vip', 'evt_demo_concert', 'VIP', 10, 10, 99.99, 0),
  ('inv_demo_general', 'evt_demo_concert', 'GENERAL', 100, 100, 29.99, 0)
ON CONFLICT (event_id, ticket_type) DO NOTHING;
`
	if _, err := tx.Exec(ctx, seed); err != nil {
		return fmt.Errorf("seed demo records: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit schema sync: %w", err)
	}

	return nil
}

func generateID(prefix string) string {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano())
	}
	return prefix + "_" + hex.EncodeToString(b)
}
