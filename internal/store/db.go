package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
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
	cfg.MaxConns = 40
	cfg.MinConns = 4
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

// PoolStat exposes pgxpool utilization metrics for the Telemetry dashboard.
func (s *Store) PoolStat() *pgxpool.Stat {
	if s.pool == nil {
		return nil
	}
	return s.pool.Stat()
}

// EnsureSchemaAndSeed guarantees required tables, poster URLs, showtimes, expanded seat grids, and view exist.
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
  category VARCHAR(64) NOT NULL DEFAULT 'Music',
  city VARCHAR(128) NOT NULL DEFAULT 'Bengaluru',
  venue VARCHAR(255),
  poster_gradient VARCHAR(255) NOT NULL DEFAULT 'linear-gradient(135deg,#0ea5e9,#6366f1)',
  image_url TEXT NOT NULL DEFAULT '',
  badge_label VARCHAR(64) NOT NULL DEFAULT 'Featured',
  starts_at TIMESTAMPTZ NOT NULL,
  ends_at TIMESTAMPTZ NOT NULL,
  sale_starts_at TIMESTAMPTZ NOT NULL,
  sale_ends_at TIMESTAMPTZ NOT NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'ACTIVE',
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

ALTER TABLE events ADD COLUMN IF NOT EXISTS category VARCHAR(64) NOT NULL DEFAULT 'Music';
ALTER TABLE events ADD COLUMN IF NOT EXISTS city VARCHAR(128) NOT NULL DEFAULT 'Bengaluru';
ALTER TABLE events ADD COLUMN IF NOT EXISTS poster_gradient VARCHAR(255) NOT NULL DEFAULT 'linear-gradient(135deg,#0ea5e9,#6366f1)';
ALTER TABLE events ADD COLUMN IF NOT EXISTS image_url TEXT NOT NULL DEFAULT '';
ALTER TABLE events ADD COLUMN IF NOT EXISTS badge_label VARCHAR(64) NOT NULL DEFAULT 'Featured';

CREATE TABLE IF NOT EXISTS event_showtimes (
  id VARCHAR(64) PRIMARY KEY,
  event_id VARCHAR(64) NOT NULL REFERENCES events(id) ON DELETE CASCADE,
  slot_label VARCHAR(64) NOT NULL,
  format_label VARCHAR(32) NOT NULL DEFAULT 'LIVE',
  starts_at TIMESTAMPTZ NOT NULL,
  sort_order INT NOT NULL DEFAULT 0,
  UNIQUE (event_id, slot_label)
);

CREATE TABLE IF NOT EXISTS ticket_inventory (
  id VARCHAR(64) PRIMARY KEY,
  event_id VARCHAR(64) NOT NULL REFERENCES events(id) ON DELETE CASCADE,
  showtime_id VARCHAR(64) NOT NULL DEFAULT '',
  ticket_type VARCHAR(64) NOT NULL,
  total_capacity INT NOT NULL,
  remaining_capacity INT NOT NULL,
  price NUMERIC(10,2) NOT NULL,
  base_price NUMERIC(10,2) NOT NULL DEFAULT 0,
  min_price NUMERIC(10,2) NOT NULL DEFAULT 0,
  max_price NUMERIC(10,2) NOT NULL DEFAULT 0,
  surge_enabled BOOLEAN NOT NULL DEFAULT TRUE,
  version INT NOT NULL DEFAULT 0,
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

ALTER TABLE ticket_inventory ADD COLUMN IF NOT EXISTS showtime_id VARCHAR(64) NOT NULL DEFAULT '';
ALTER TABLE ticket_inventory ADD COLUMN IF NOT EXISTS base_price NUMERIC(10,2) NOT NULL DEFAULT 0;
ALTER TABLE ticket_inventory ADD COLUMN IF NOT EXISTS min_price NUMERIC(10,2) NOT NULL DEFAULT 0;
ALTER TABLE ticket_inventory ADD COLUMN IF NOT EXISTS max_price NUMERIC(10,2) NOT NULL DEFAULT 0;
ALTER TABLE ticket_inventory ADD COLUMN IF NOT EXISTS surge_enabled BOOLEAN NOT NULL DEFAULT TRUE;
ALTER TABLE ticket_inventory DROP CONSTRAINT IF EXISTS ticket_inventory_event_id_ticket_type_key;

CREATE TABLE IF NOT EXISTS reservations (
  id VARCHAR(64) PRIMARY KEY,
  user_id VARCHAR(64) NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  event_id VARCHAR(64) NOT NULL REFERENCES events(id) ON DELETE CASCADE,
  showtime_id VARCHAR(64) NOT NULL DEFAULT '',
  ticket_type VARCHAR(64) NOT NULL,
  quantity INT NOT NULL CHECK (quantity > 0),
  seat_labels TEXT NOT NULL DEFAULT '',
  unit_price NUMERIC(10,2) NOT NULL DEFAULT 0,
  status VARCHAR(32) NOT NULL DEFAULT 'PENDING',
  expires_at TIMESTAMPTZ NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  paid_at TIMESTAMPTZ,
  payment_reference VARCHAR(255),
  idempotency_key VARCHAR(255) UNIQUE
);

ALTER TABLE reservations ADD COLUMN IF NOT EXISTS showtime_id VARCHAR(64) NOT NULL DEFAULT '';
ALTER TABLE reservations ADD COLUMN IF NOT EXISTS seat_labels TEXT NOT NULL DEFAULT '';
ALTER TABLE reservations ADD COLUMN IF NOT EXISTS unit_price NUMERIC(10,2) NOT NULL DEFAULT 0;

CREATE TABLE IF NOT EXISTS event_seats (
  id VARCHAR(128) PRIMARY KEY,
  event_id VARCHAR(64) NOT NULL REFERENCES events(id) ON DELETE CASCADE,
  showtime_id VARCHAR(64) NOT NULL DEFAULT '',
  ticket_type VARCHAR(64) NOT NULL,
  row_label VARCHAR(8) NOT NULL,
  seat_number INT NOT NULL,
  label VARCHAR(16) NOT NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'AVAILABLE',
  is_best_seat BOOLEAN NOT NULL DEFAULT FALSE,
  seat_kind VARCHAR(24) NOT NULL DEFAULT 'STANDARD',
  reservation_id VARCHAR(64),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

ALTER TABLE event_seats ALTER COLUMN id TYPE VARCHAR(128);
ALTER TABLE event_seats ADD COLUMN IF NOT EXISTS showtime_id VARCHAR(64) NOT NULL DEFAULT '';
ALTER TABLE event_seats ADD COLUMN IF NOT EXISTS is_best_seat BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE event_seats ADD COLUMN IF NOT EXISTS seat_kind VARCHAR(24) NOT NULL DEFAULT 'STANDARD';
ALTER TABLE event_seats DROP CONSTRAINT IF EXISTS event_seats_event_id_label_key;

CREATE TABLE IF NOT EXISTS orders (
  id VARCHAR(64) PRIMARY KEY,
  reservation_id VARCHAR(64) NOT NULL UNIQUE REFERENCES reservations(id) ON DELETE CASCADE,
  user_id VARCHAR(64) NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  event_id VARCHAR(64) NOT NULL REFERENCES events(id) ON DELETE CASCADE,
  showtime_id VARCHAR(64) NOT NULL DEFAULT '',
  ticket_type VARCHAR(64) NOT NULL,
  quantity INT NOT NULL,
  seat_labels TEXT NOT NULL DEFAULT '',
  amount NUMERIC(10,2) NOT NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'PAID',
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

ALTER TABLE orders ADD COLUMN IF NOT EXISTS showtime_id VARCHAR(64) NOT NULL DEFAULT '';
ALTER TABLE orders ADD COLUMN IF NOT EXISTS seat_labels TEXT NOT NULL DEFAULT '';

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

-- Clean up legacy demo events and pre-showtime un-scoped inventory/seat rows before creating showtime unique indexes.
DELETE FROM events WHERE id LIKE 'evt_demo%' OR slug LIKE 'demo%' OR LOWER(title) LIKE '%demo%';
DELETE FROM event_seats WHERE showtime_id = '';
DELETE FROM ticket_inventory WHERE showtime_id = '';

CREATE UNIQUE INDEX IF NOT EXISTS uq_ticket_inventory_event_showtime_tier ON ticket_inventory (event_id, showtime_id, ticket_type);
CREATE UNIQUE INDEX IF NOT EXISTS uq_event_seats_event_showtime_label ON event_seats (event_id, showtime_id, label);
CREATE INDEX IF NOT EXISTS idx_showtimes_event_sort ON event_showtimes (event_id, sort_order);
CREATE INDEX IF NOT EXISTS idx_reservations_status_expires ON reservations (status, expires_at);
CREATE INDEX IF NOT EXISTS idx_seats_event_status ON event_seats (event_id, showtime_id, status);
CREATE INDEX IF NOT EXISTS idx_seats_reservation ON event_seats (reservation_id);
CREATE INDEX IF NOT EXISTS idx_outbox_events_published ON outbox_events (published_at);
CREATE INDEX IF NOT EXISTS idx_outbox_relay ON outbox_events (status, next_retry_at);

DROP VIEW IF EXISTS event_inventory_view;
CREATE VIEW event_inventory_view AS
SELECT e.id AS event_id, e.title, e.category, e.city, e.venue, e.poster_gradient, e.image_url, e.badge_label,
       COALESCE(es.id, '') AS showtime_id,
       COALESCE(es.slot_label, '') AS slot_label,
       COALESCE(es.format_label, 'LIVE') AS format_label,
       COALESCE(es.starts_at, e.starts_at) AS starts_at,
       ti.ticket_type, ti.total_capacity, ti.remaining_capacity, ti.price, ti.base_price, ti.min_price, ti.max_price, ti.surge_enabled
FROM events e
JOIN ticket_inventory ti ON ti.event_id = e.id
LEFT JOIN event_showtimes es ON es.id = ti.showtime_id
ORDER BY COALESCE(es.starts_at, e.starts_at) ASC, e.id ASC, ti.price DESC;
`
	if _, err := tx.Exec(ctx, ddl); err != nil {
		return fmt.Errorf("ensure schema: %w", err)
	}

	usersSQL := `
INSERT INTO users (id, email, name, is_blocked)
VALUES
  ('usr_alice', 'aarav.mehta@stagedrop.in', 'Aarav Mehta', FALSE),
  ('usr_bob', 'rohan.kapoor@stagedrop.in', 'Rohan Kapoor', FALSE),
  ('usr_charlie', 'meera.nair@stagedrop.in', 'Meera Nair', FALSE)
ON CONFLICT (id) DO UPDATE SET name = EXCLUDED.name, email = EXCLUDED.email;
`
	if _, err := tx.Exec(ctx, usersSQL); err != nil {
		return fmt.Errorf("seed users: %w", err)
	}

	type seedShowtime struct {
		suffix string
		slot   string
		format string
		hour   int
		min    int
	}
	type seedTier struct {
		suffix       string
		tier         string
		basePrice    float64
		maxPrice     float64
		seatsPerRow  int
		rows         []string // ordered top-to-bottom visually; row A sits nearest stage
		bestMin      int
		bestMax      int
		accessibleAt string // row label whose aisle seats 1..2 are accessible
	}
	type seedEvent struct {
		id, slug, title, desc, category, city, venue, gradient, imageURL, badge string
		daysOut                                                                 int
		showtimes                                                               []seedShowtime
		tiers                                                                   []seedTier
	}

	concertShows := []seedShowtime{
		{"st1", "05:30 PM", "SUNSET", 17, 30},
		{"st2", "07:30 PM", "DOLBY 360", 19, 30},
		{"st3", "09:45 PM", "LASER", 21, 45},
	}
	comedyShows := []seedShowtime{
		{"st1", "06:00 PM", "LIVE", 18, 0},
		{"st2", "08:15 PM", "SPECIAL", 20, 15},
		{"st3", "10:15 PM", "LATE SHOW", 22, 15},
	}
	screeningShows := []seedShowtime{
		{"st1", "07:00 PM", "4K LASER", 19, 0},
		{"st2", "08:30 PM", "IMAX", 20, 30},
		{"st3", "10:00 PM", "LOUNGE", 22, 0},
	}
	techShows := []seedShowtime{
		{"st1", "09:30 AM", "KEYNOTE", 9, 30},
		{"st2", "01:30 PM", "SYSTEMS", 13, 30},
		{"st3", "04:30 PM", "AI LABS", 16, 30},
	}

	threeTiers := func(vipBase, vipMax, goldBase, goldMax, genBase, genMax float64) []seedTier {
		return []seedTier{
			{"vip", "VIP", vipBase, vipMax, 10, []string{"J", "I"}, 4, 7, ""},
			{"gold", "GOLD", goldBase, goldMax, 14, []string{"H", "G", "F", "E"}, 5, 10, ""},
			{"general", "GENERAL", genBase, genMax, 14, []string{"D", "C", "B", "A"}, 5, 10, "A"},
		}
	}
	twoTiers := func(vipBase, vipMax, genBase, genMax float64) []seedTier {
		return []seedTier{
			{"vip", "VIP", vipBase, vipMax, 10, []string{"H", "G"}, 4, 7, ""},
			{"general", "GENERAL", genBase, genMax, 14, []string{"F", "E", "D", "C", "B", "A"}, 5, 10, "A"},
		}
	}

	catalog := []seedEvent{
		{
			id: "evt_diljit_blr", slug: "diljit-dosanjh-dil-luminati-blr", title: "Diljit Dosanjh — Dil-Luminati Arena",
			desc: "Sold-out stadium production with 360-degree pyrotechnics, kinetic light rigs, and high-energy live hits.",
			category: "Music", city: "Bengaluru", venue: "M. Chinnaswamy Arena",
			gradient: "linear-gradient(135deg, #6366f1 0%, #ec4899 100%)", imageURL: "/assets/events/diljit-luminati.jpg",
			badge: "Flash Drop", daysOut: 7, showtimes: concertShows,
			tiers: threeTiers(4999, 7999, 2499, 3999, 1199, 1899),
		},
		{
			id: "evt_ar_rahman", slug: "ar-rahman-symphony-delhi", title: "A.R. Rahman — Symphony Live",
			desc: "An unforgettable orchestral evening featuring 60 live musicians and iconic cinematic scores.",
			category: "Music", city: "New Delhi", venue: "JLN Stadium",
			gradient: "linear-gradient(135deg, #f59e0b 0%, #ef4444 100%)", imageURL: "/assets/events/ar-rahman-symphony.jpg",
			badge: "Flagship", daysOut: 12, showtimes: concertShows,
			tiers: threeTiers(6999, 10999, 3499, 5499, 1499, 2399),
		},
		{
			id: "evt_zakir_khan", slug: "zakir-khan-tathastu-ggn", title: "Zakir Khan — Tathastu Special",
			desc: "Two hours of brand-new storytelling, sharp wit, and crowd favorites in an intimate theatre.",
			category: "Comedy", city: "Gurugram", venue: "Apparel House Auditorium",
			gradient: "linear-gradient(135deg, #10b981 0%, #0ea5e9 100%)", imageURL: "/assets/events/zakir-khan-tathastu.jpg",
			badge: "Limited Seats", daysOut: 5, showtimes: comedyShows,
			tiers: twoTiers(1999, 3199, 799, 1299),
		},
		{
			id: "evt_sunburn_blr", slug: "sunburn-arena-fred-blr", title: "Sunburn Arena: Electronic Nights",
			desc: "High-energy bass drops, laser tunnels, and late-night festival production under the stars.",
			category: "Festival", city: "Bengaluru", venue: "Bhartiya City Grounds",
			gradient: "linear-gradient(135deg, #8b5cf6 0%, #06b6d4 100%)", imageURL: "/assets/events/sunburn-electronic.jpg",
			badge: "Selling Fast", daysOut: 15, showtimes: concertShows,
			tiers: threeTiers(5499, 8799, 2999, 4799, 1599, 2499),
		},
		{
			id: "evt_f1_screening", slug: "f1-grand-prix-live-blr", title: "F1 Grand Prix Screening & Sim Zone",
			desc: "4K giant screen race screening with live telemetry commentary and racing simulators.",
			category: "Sports", city: "Bengaluru", venue: "Indiranagar Rooftop",
			gradient: "linear-gradient(135deg, #dc2626 0%, #1e293b 100%)", imageURL: "/assets/events/f1-screening.jpg",
			badge: "Watch Party", daysOut: 9, showtimes: screeningShows,
			tiers: twoTiers(1499, 2399, 599, 999),
		},
		{
			id: "evt_ai_summit", slug: "bengaluru-go-ai-summit", title: "Bengaluru Systems, Go & AI Summit",
			desc: "Deep-dive engineering talks on distributed locks, Go concurrency, and production RAG pipelines.",
			category: "Tech", city: "Bengaluru", venue: "BIEC Convention Hall",
			gradient: "linear-gradient(135deg, #0284c7 0%, #2dd4bf 100%)", imageURL: "/assets/events/go-ai-summit.jpg",
			badge: "Developers", daysOut: 18, showtimes: techShows,
			tiers: twoTiers(3999, 5999, 1299, 1999),
		},
		{
			id: "evt_prateek_kuhad", slug: "prateek-kuhad-silhouettes", title: "Prateek Kuhad — Silhouettes Tour",
			desc: "Acoustic indie evening under warm string lights with an extended encore set.",
			category: "Music", city: "Gurugram", venue: "CyberHub Open Grounds",
			gradient: "linear-gradient(135deg, #fb7185 0%, #f59e0b 100%)", imageURL: "/assets/events/prateek-kuhad-tour.jpg",
			badge: "Acoustic", daysOut: 21, showtimes: concertShows,
			tiers: twoTiers(3499, 5499, 1299, 1999),
		},
		{
			id: "evt_biswa_comedy", slug: "biswa-kalyan-rath-live", title: "Biswa Kalyan Rath — Unfiltered",
			desc: "Sharp observational comedy night recorded live with zero phones allowed in the front rows.",
			category: "Comedy", city: "Bengaluru", venue: "Good Shepherd Auditorium",
			gradient: "linear-gradient(135deg, #14b8a6 0%, #3b82f6 100%)", imageURL: "/assets/events/biswa-unfiltered.jpg",
			badge: "Weekend", daysOut: 4, showtimes: comedyShows,
			tiers: twoTiers(1499, 2399, 699, 1099),
		},
		{
			id: "evt_cricket_finale", slug: "champions-cricket-fanpark", title: "T20 Finale Fan Park & DJ Night",
			desc: "Stadium-grade LED walls, food trucks, team merch stalls, and post-match DJ set.",
			category: "Sports", city: "New Delhi", venue: "Select Citywalk Plaza",
			gradient: "linear-gradient(135deg, #2563eb 0%, #7c3aed 100%)", imageURL: "/assets/events/cricket-fanpark.jpg",
			badge: "Fan Park", daysOut: 11, showtimes: screeningShows,
			tiers: twoTiers(1799, 2799, 499, 899),
		},
		{
			id: "evt_nh7_indie", slug: "nh7-indie-weekender-pune", title: "NH7 Indie Weekender Showcase",
			desc: "Three stages of indie rock, hip-hop, and fusion artists across a two-day carnival.",
			category: "Festival", city: "Pune", venue: "Mahalakshmi Lawns",
			gradient: "linear-gradient(135deg, #ec4899 0%, #8b5cf6 100%)", imageURL: "/assets/events/nh7-weekender.jpg",
			badge: "2-Day Pass", daysOut: 28, showtimes: concertShows,
			tiers: threeTiers(4499, 6999, 2299, 3599, 999, 1599),
		},
	}

	nowDay := time.Now().Truncate(24 * time.Hour)
	seatBatch := &pgx.Batch{}

	for _, ev := range catalog {
		evDay := nowDay.Add(time.Duration(ev.daysOut) * 24 * time.Hour)
		firstShow := ev.showtimes[0]
		firstStartsAt := time.Date(evDay.Year(), evDay.Month(), evDay.Day(), firstShow.hour, firstShow.min, 0, 0, time.Local)

		_, err := tx.Exec(ctx, `
			INSERT INTO events (id, slug, title, description, category, city, venue, poster_gradient, image_url, badge_label, starts_at, ends_at, sale_starts_at, sale_ends_at, status)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10,
			        $11::timestamptz,
			        $11::timestamptz + INTERVAL '3 hours',
			        NOW() - INTERVAL '1 hour',
			        NOW() + INTERVAL '45 days',
			        'ACTIVE')
			ON CONFLICT (id) DO UPDATE SET
				slug = EXCLUDED.slug,
				title = EXCLUDED.title,
				description = EXCLUDED.description,
				category = EXCLUDED.category,
				city = EXCLUDED.city,
				venue = EXCLUDED.venue,
				poster_gradient = EXCLUDED.poster_gradient,
				image_url = EXCLUDED.image_url,
				badge_label = EXCLUDED.badge_label,
				starts_at = EXCLUDED.starts_at,
				ends_at = EXCLUDED.ends_at,
				sale_starts_at = EXCLUDED.sale_starts_at,
				sale_ends_at = EXCLUDED.sale_ends_at,
				status = 'ACTIVE'
		`, ev.id, ev.slug, ev.title, ev.desc, ev.category, ev.city, ev.venue, ev.gradient, ev.imageURL, ev.badge, firstStartsAt)
		if err != nil {
			return fmt.Errorf("seed event %s: %w", ev.id, err)
		}

		for stIdx, st := range ev.showtimes {
			showtimeID := fmt.Sprintf("%s_%s", ev.id, st.suffix)
			startsAt := time.Date(evDay.Year(), evDay.Month(), evDay.Day(), st.hour, st.min, 0, 0, time.Local)

			_, err := tx.Exec(ctx, `
				INSERT INTO event_showtimes (id, event_id, slot_label, format_label, starts_at, sort_order)
				VALUES ($1, $2, $3, $4, $5, $6)
				ON CONFLICT (id) DO UPDATE SET
					slot_label = EXCLUDED.slot_label,
					format_label = EXCLUDED.format_label,
					starts_at = EXCLUDED.starts_at,
					sort_order = EXCLUDED.sort_order
			`, showtimeID, ev.id, st.slot, st.format, startsAt, stIdx+1)
			if err != nil {
				return fmt.Errorf("seed showtime %s: %w", showtimeID, err)
			}

			for _, t := range ev.tiers {
				capCount := len(t.rows) * t.seatsPerRow
				invID := fmt.Sprintf("inv_%s_%s", showtimeID, t.suffix)
				_, err := tx.Exec(ctx, `
					INSERT INTO ticket_inventory (id, event_id, showtime_id, ticket_type, total_capacity, remaining_capacity, price, base_price, min_price, max_price, surge_enabled, version)
					VALUES ($1, $2, $3, $4, $5, $5, $6::numeric(10,2), $6::numeric(10,2), $6::numeric(10,2), $7::numeric(10,2), TRUE, 0)
					ON CONFLICT (event_id, showtime_id, ticket_type) DO UPDATE SET
						total_capacity = EXCLUDED.total_capacity,
						remaining_capacity = GREATEST(0, EXCLUDED.total_capacity - (
							SELECT COUNT(*) FROM event_seats es
							WHERE es.showtime_id = EXCLUDED.showtime_id
							  AND es.ticket_type = EXCLUDED.ticket_type
							  AND es.status IN ('HELD', 'SOLD')
						)),
						base_price = CASE WHEN ticket_inventory.base_price = 0 THEN EXCLUDED.base_price ELSE ticket_inventory.base_price END,
						min_price  = CASE WHEN ticket_inventory.min_price  = 0 THEN EXCLUDED.min_price  ELSE ticket_inventory.min_price  END,
						max_price  = CASE WHEN ticket_inventory.max_price  = 0 THEN EXCLUDED.max_price  ELSE ticket_inventory.max_price  END
				`, invID, ev.id, showtimeID, t.tier, capCount, t.basePrice, t.maxPrice)
				if err != nil {
					return fmt.Errorf("seed inventory %s/%s: %w", showtimeID, t.tier, err)
				}

				for _, rowLbl := range t.rows {
					for num := 1; num <= t.seatsPerRow; num++ {
						label := fmt.Sprintf("%s%d", rowLbl, num)
						seatID := fmt.Sprintf("%s_%s", showtimeID, label)
						isBest := num >= t.bestMin && num <= t.bestMax
						seatKind := "STANDARD"
						if t.accessibleAt != "" && rowLbl == t.accessibleAt && num <= 2 {
							seatKind = "ACCESSIBLE"
							isBest = false
						}
						seatBatch.Queue(`
							INSERT INTO event_seats (id, event_id, showtime_id, ticket_type, row_label, seat_number, label, status, is_best_seat, seat_kind)
							VALUES ($1, $2, $3, $4, $5, $6, $7, 'AVAILABLE', $8, $9)
							ON CONFLICT (event_id, showtime_id, label) DO UPDATE SET
								is_best_seat = EXCLUDED.is_best_seat,
								seat_kind = EXCLUDED.seat_kind
						`, seatID, ev.id, showtimeID, t.tier, rowLbl, num, label, isBest, seatKind)
					}
				}
			}
		}
	}

	br := tx.SendBatch(ctx, seatBatch)
	for i := 0; i < seatBatch.Len(); i++ {
		if _, err := br.Exec(); err != nil {
			_ = br.Close()
			return fmt.Errorf("seed seat batch item %d: %w", i, err)
		}
	}
	if err := br.Close(); err != nil {
		return fmt.Errorf("close seat batch: %w", err)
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
