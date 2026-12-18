# Flash-Sale Ticketing System (Go + PostgreSQL + Redis)

A high-concurrency flash-sale ticketing engine engineered in **Go (Golang)**, **PostgreSQL**, **Redis**, and **React (Vite)** to guarantee **zero overselling**, **idempotent checkout**, **distributed sliding-window rate limiting**, and **atomic Transactional Outbox event delivery** under burst traffic.

---

## Core Engineering Highlights

- **Zero Overselling Under Contention:** `POST /api/reserve` wraps inventory checks and hold creation in an ACID PostgreSQL transaction with row-level pessimistic locking (`SELECT ... FOR UPDATE`) plus an optimistic `version` check (`UPDATE ... WHERE version = $version AND remaining_capacity >= $qty`).
- **Transactional Outbox + Concurrent Go Relay:** Every reservation, confirmed order, and expired hold writes an `outbox_events` record in the **same PostgreSQL transaction**. The background Go worker claims batches via `SELECT ... FOR UPDATE SKIP LOCKED` and fans out delivery across a **bounded goroutine worker pool** (`channels`, `sync.WaitGroup`, `context.Context` graceful shutdown) to **Redis Streams** (`XADD flashsale:events`), with exponential backoff retries and a `DEAD_LETTER` state after `max_attempts`.
- **Redis Sliding-Window Rate Limiter:** Atomic Redis Lua script (`ZREMRANGEBYSCORE` + `ZCARD` + `ZADD` + `PEXPIRE`) protects `POST /api/reserve` from burst abuse (`HTTP 429` + `Retry-After`), with an automatic mutex-guarded in-memory fallback if Redis is unreachable.
- **Idempotency & Hold Expiration:** Supports `Idempotency-Key` (body or header) on reservations and checkouts (`HTTP 200` replay), enforces 5-minute reservation TTLs (`HTTP 410 Gone` after expiry), and sweeps timed-out holds every 10 seconds to restore stock atomically.
- **Observability:** Exposes Prometheus-compatible counters at `GET /metrics` (`flashsale_reservations_total`, `flashsale_reservations_conflict_total`, `flashsale_checkouts_total`, `flashsale_rate_limited_total`, `flashsale_expiration_sweeps_total`) and outbox inspection at `GET /api/outbox`.

---

## Architecture

```mermaid
flowchart LR
    U[Buyer / Load Test] --> UI[React 18 + Vite UI :8501]
    UI --> API[Go API :3000 - Chi]
    API --> RL[Redis Lua Sliding-Window Limiter]
    API --> PG[(PostgreSQL 15)]
    PG --> OUTBOX[(outbox_events)]
    WORKER[Go Worker Pool - SKIP LOCKED] --> PG
    WORKER -->|Bounded Goroutines + Backoff| STREAM[(Redis Streams: flashsale:events)]
```

### Repository Layout

```text
├── cmd/
│   ├── api/main.go               # Go HTTP server + graceful SIGTERM shutdown
│   └── worker/main.go            # Go expiration sweeper + outbox relay worker
├── internal/
│   ├── config/                   # Environment configuration
│   ├── domain/                   # Domain models, DTOs, sentinel errors
│   ├── httpapi/                  # Chi router, CORS, /metrics, REST handlers + -race tests
│   ├── ratelimit/                # Redis Lua sliding-window limiter + mutex fallback + -race tests
│   ├── store/                    # pgxpool, schema/seed sync, ACID reservation/checkout/outbox SQL
│   └── worker/                   # Bounded goroutine pool, exponential backoff, DLQ + -race tests
├── scripts/loadtest.go           # Concurrent Go load generator verifying zero oversell
├── db/init.sql                   # PostgreSQL schema, outbox indexes, view, demo seed
├── ui/                           # React 18 + Vite SPA
├── api/Dockerfile                # Multi-stage Go build for API
├── worker/Dockerfile             # Multi-stage Go build for Worker
└── docker-compose.yml            # Postgres, Redis, Go API, Go Worker, React UI
```

---

## API Endpoints

| Method | Endpoint | Purpose |
| :--- | :--- | :--- |
| `GET` | `/health` | Database connectivity healthcheck |
| `GET` | `/metrics` | Prometheus-format counters |
| `GET` | `/api/users` | List demo buyers (`usr_alice`, `usr_bob`, `usr_charlie`) |
| `GET` | `/api/events` | List active event tiers ordered deterministically (`VIP` first) |
| `GET` | `/api/events/{eventId}` | Inspect tiers for a specific event |
| `POST` | `/api/reserve` | Atomically lock & reserve tickets (`201`, `200` replay, `409` sold out, `429` rate limit) |
| `GET` | `/api/reservations` | List reservations (`?userId=...`) |
| `GET` | `/api/reservations/{id}` | Fetch single reservation status |
| `POST` | `/api/checkout/{reservationId}` | Idempotently pay and confirm order (`201`, `200` replay, `410` expired) |
| `GET` | `/api/orders` | List confirmed orders (`?userId=...`) |
| `POST` | `/api/worker/expire-now` | Trigger immediate expired-hold sweep |
| `POST` | `/api/worker/relay-now` | Trigger immediate outbox relay batch |
| `GET` | `/api/outbox` | Inspect outbox delivery status (`PENDING`, `PUBLISHED`, `DEAD_LETTER`) |
| `POST` | `/api/admin/reset` | Clear holds/orders/outbox and restore full capacity |

---

## Running Locally

### Option 1: Using Local PostgreSQL (5432) & Local Redis (6379)

Copy `.env.example` to `.env`, set your local `POSTGRES_PASSWORD`, and start each service in separate terminals (`internal/config` loads `.env` automatically and `EnsureSchemaAndSeed` initializes the schema + seed data under a PostgreSQL advisory lock):

```powershell
# Terminal 1 — Go HTTP API (:3000)
go run ./cmd/api

# Terminal 2 — Go Outbox Relay & Expiration Worker
go run ./cmd/worker

# Terminal 3 — React UI (:8501)
cd ui; npm run dev
```

### Option 2: Full Stack with Docker Compose

```powershell
cp .env.example .env
docker compose up -d --build
```

- **React UI:** `http://localhost:8501`
- **Go API:** `http://localhost:3000/health`
- **Metrics:** `http://localhost:3000/metrics`

### Run Go Tests & UI Build

```powershell
powershell -ExecutionPolicy Bypass -File .\test_all.ps1
```

### Concurrent Contention Benchmark (Observed Results)

With the Go API + Worker running against local PostgreSQL 16 and Redis, firing 100 concurrent goroutines for 10 VIP tickets (`go run ./scripts/loadtest.go -url http://127.0.0.1:3000 -c 100 -tier VIP`):

```text
Flash-Sale Concurrency Benchmark (VIP tier, 100 goroutines)
  Total Time : 279ms (357.8 req/s)
  201 Created: 10
  409 SoldOut: 90
  429 Limited: 0
  Errors     : 0
  p95 / p99  : 257ms / 277ms
```
