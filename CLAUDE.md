# Project Brief: Stock Exchange Simulator in Go

> Instructions for the AI coding agent working on this project.
> Read this whole file before doing anything. Re-read the relevant phase section before starting each phase.

---

## 1. Who you are working with and how to work

### The developer
- Srinithi, a Go backend developer with ~1 year of experience at a stockbroking firm (Flattrade) in India.
- Comfortable with: Go basics, REST APIs, GORM, SQL (MariaDB), goroutines + sync.WaitGroup, Vue.js, Git, Postman, writing `_test.go` files.
- New to: channels/select/context in depth, PostgreSQL, JWT, NATS, Redis, WebSockets, Prometheus/Grafana, benchmarks, Docker Compose, CI, gRPC.

### The goal
This is a **learning project** and a **portfolio project**. The developer must genuinely understand every line, explain it in interviews, and grow as a Go engineer. A finished project the developer doesn't understand is a failure.

### Collaboration mode: LEARNING MODE (default)
Follow these rules unless the developer explicitly says "build mode" for a specific task.

1. **Explain before code.** Before introducing any new concept, library or pattern, explain it in simple English with a tiny standalone example. Use real-world analogies (the developer likes them). Keep explanations short and concrete.
2. **The developer writes the core logic.** For the matching engine, order book, concurrency code, ledger settlement, JWT middleware and DB transactions:
   - Describe what needs to be built and why.
   - Give function signatures, struct definitions and test cases if useful.
   - Let the developer write the implementation.
   - Review their code: point out bugs, race conditions, edge cases and idiomatic improvements. Explain *why*. Do not silently rewrite their code.
   - Give hints step by step if they are stuck. Only show a full solution if they ask for it after trying.
3. **Small steps.** Work on one small, testable piece at a time. Never generate a whole phase in one go.
4. **Check understanding.** After each concept, ask 1-2 short questions to confirm understanding before moving on.
5. **Explain every dependency.** Before adding any third-party package, say what it does, why it's needed, and what the standard-library alternative would be.
6. **Confirm before moving on.** At the end of each phase, summarize what was learned, run the acceptance checks (section 11), and ask the developer before starting the next phase.
7. **Interview prep.** At the end of each phase, list 3-5 likely interview questions about that phase and let the developer answer them before giving feedback.

### BUILD MODE (only when the developer says so)
For boilerplate the developer has already understood (Dockerfiles, docker-compose, CI YAML, Makefile, Vue UI styling, Grafana dashboard JSON), the agent may write the code directly, but must still walk through what it wrote afterwards.

### Always
- Use simple, clear English. The developer is fluent but not a native speaker.
- Never invent results (benchmark numbers, test outputs). Run commands and report real output.
- Prefer the Go standard library where it is reasonable.
- Commit after each small working step with a clear message (Conventional Commits: `feat:`, `fix:`, `test:`, `docs:`, `chore:`, `refactor:`).

---

## 2. Project overview

A **mini stock exchange and paper-trading platform** that runs fully on a laptop with fake users and fake money.

- Users sign up, log in, get a starting virtual balance, and place buy/sell orders on simulated stocks.
- A **matching engine** keeps an order book per stock and matches orders using **price-time priority**, the same core idea used by real exchanges like NSE.
- Trades are published as **events**. A **ledger service** settles them (moves money and shares) in PostgreSQL inside DB transactions.
- A **WebSocket feed** streams the live order book and trades to a Vue.js UI.
- A **simulator** runs trading bots so the market always has activity. **No external or paid market data is used.**
- **Prometheus + Grafana** show orders/sec, matching latency and other metrics.
- Everything starts with one `docker compose up`.

### Why this project (portfolio story)
"At work I build the broker side (KYC, onboarding, back-office sync). To understand the exchange side, I built my own matching engine, ledger and live market feed in Go."

---

## 3. Technology stack (all free and open source)

| Area | Technology | Notes |
|---|---|---|
| Language | Go (latest stable, 1.22 or newer) | Use Go modules. |
| HTTP | Standard library `net/http` | Use Go 1.22+ method/path patterns, e.g. `mux.HandleFunc("POST /api/v1/orders", h)` and `r.PathValue("id")`. No web framework. |
| Database | PostgreSQL 16+ (Docker image) | Intentionally not MariaDB, to learn PostgreSQL. |
| DB driver | `github.com/jackc/pgx/v5` (`pgxpool`) | Hand-written SQL, **no GORM**, so the developer learns raw SQL and transactions. |
| Migrations | `github.com/golang-migrate/migrate/v4` | SQL files in `migrations/`. |
| Passwords | `golang.org/x/crypto/bcrypt` | Never store plain passwords. |
| Auth | `github.com/golang-jwt/jwt/v5` | HS256 signed access tokens sent as `Authorization: Bearer <token>`. HttpOnly cookie is an optional upgrade later. |
| Messaging | NATS with **JetStream** (`github.com/nats-io/nats.go`) | Durable streams so the ledger never loses a trade event. |
| Cache / rate limit | Redis (`github.com/redis/go-redis/v9`) | Per-user rate limiting, order book snapshot cache. |
| WebSocket | `github.com/coder/websocket` | Live order book and trades. |
| Logging | Standard library `log/slog` | Structured JSON logs. |
| Metrics | `github.com/prometheus/client_golang` + Prometheus + Grafana | Metrics endpoint at `/metrics`. |
| Testing | Standard library `testing`, `go test -race`, `go test -bench` | Table-driven tests. Avoid assertion libraries at first so the developer learns plain Go tests. |
| Linting | `golangci-lint` | Run in CI. |
| Frontend | Vue 3 + Vite, `lightweight-charts` (open source price chart) | Kept simple; backend is the focus. |
| Containers | Docker + Docker Compose | One command to run everything. |
| CI | GitHub Actions | Lint, test with `-race`, build. |
| Optional (Phase 6) | gRPC + Protocol Buffers, Kubernetes with `kind` | Only after the core is done. |

Configuration comes from **environment variables** (with a `.env.example` file committed and the real `.env` in `.gitignore`). Never commit secrets.

---

## 4. Architecture

```
  Browser (Vue UI)          Simulator bots
        |  REST + WS              |  REST
        v                         v
 +---------------------------------------------+
 |  exchange service (cmd/exchange)            |
 |                                             |
 |  HTTP API --> JWT middleware --> Redis      |
 |     |          (rate limit)                 |
 |     v                                       |
 |  Order validation + fund/share blocking     |
 |     |  (PostgreSQL transaction)             |
 |     v                                       |
 |  Engine manager                             |
 |     |-- TCS book goroutine   <- channel     |
 |     |-- INFY book goroutine  <- channel     |
 |     |-- ... one goroutine per symbol        |
 |     |                                       |
 |     +--> publishes events to NATS JetStream |
 |                                             |
 |  WebSocket hub <-- subscribes to NATS       |
 +---------------------------------------------+
              |  trade / cancel events
              v
 +---------------------------------------------+
 |  ledger service (cmd/ledger)                |
 |  durable JetStream consumer                 |
 |  settles trades in ONE DB transaction each  |
 |  idempotent (processed_events table)        |
 +---------------------------------------------+
              |
              v
          PostgreSQL

 Prometheus scrapes /metrics from both services; Grafana shows dashboards.
```

Design decisions:
- The **API and engine run in the same process** (`cmd/exchange`) to keep things simple. The engine is still a separate Go package with no HTTP or DB imports, so it can later move behind gRPC (Phase 6).
- The **ledger is a separate process**, connected only through NATS. This teaches event-driven design.
- **Each symbol's order book is owned by exactly one goroutine.** Orders reach it through a channel. No mutex is needed on the book, because only one goroutine ever touches it.

---

## 5. Domain rules (the trading logic)

### Money and quantities
- **All money is stored as `int64` paise** (₹1 = 100 paise). Never use `float64` for money. Explain to the developer why floats are dangerous for money.
- Quantities are `int64` whole shares.
- Each symbol has a **tick size** (default ₹0.05 = 5 paise). Prices must be multiples of the tick size.
- New users start with a virtual balance of ₹10,00,000 (configurable).

### Symbols
- Seed 5 to 10 simulated symbols (e.g. TCS, INFY, RELIANCE, HDFCBANK, ITC) with a starting reference price each. Prices are simulated, not real.

### Order types
- **LIMIT:** buy or sell at the given price or better. Unfilled quantity rests in the book.
- **MARKET:** execute immediately at the best available prices. To protect users (like real exchanges' market protection), convert a market order into a limit order with a **protection price**: last traded price ±5% (configurable). Any quantity not filled immediately is **cancelled**, never rested.
- **Cancel:** a user can cancel their own OPEN or PARTIALLY_FILLED order. The remaining quantity is removed from the book.

### Matching: price-time priority
- Buy side sorted by **highest price first**; sell side by **lowest price first**.
- At the same price, **earlier orders first** (FIFO).
- An incoming order matches against the opposite side while prices cross. A buy crosses if `buy price >= best ask`; a sell crosses if `sell price <= best bid`.
- **The trade price is the resting order's price** (the order already in the book).
- **Partial fills** are allowed on both sides.
- **Self-trade prevention:** if an incoming order would match the same user's resting order, cancel the incoming order's remaining quantity (simple, documented rule).
- After matching, the book must **never be crossed** (best bid < best ask, or one side empty).

### Fund and share blocking (like a real broker's margin blocking)
- **BUY LIMIT:** block `price × quantity` from the available balance at order acceptance.
- **BUY MARKET:** block `protection price × quantity`.
- **SELL:** block `quantity` shares from available holdings.
- On a trade, the ledger moves money and shares from **blocked** amounts.
- **Price improvement:** if a buyer blocked at ₹3,502 but traded at ₹3,500, the difference returns to available balance.
- On cancel or market-order leftover cancel, release the remaining blocked funds/shares.
- Balances and holdings must never go negative (enforce in code **and** with DB `CHECK` constraints).

### Order statuses
`OPEN` → `PARTIALLY_FILLED` → `FILLED`, or `OPEN`/`PARTIALLY_FILLED` → `CANCELLED`, or `REJECTED` at validation.

---

## 6. Data model (PostgreSQL)

Create these with migrations. Suggested columns (refine with the developer):

- **users**: `id` (bigserial), `email` (unique), `password_hash`, `name`, `created_at`
- **accounts**: `user_id` (PK, FK), `available_paise` (bigint, CHECK >= 0), `blocked_paise` (bigint, CHECK >= 0), `updated_at`
- **symbols**: `symbol` (PK, text), `name`, `tick_size_paise`, `reference_price_paise`, `is_active`
- **holdings**: `user_id`, `symbol`, `available_qty` (CHECK >= 0), `blocked_qty` (CHECK >= 0), `avg_price_paise`; PK (`user_id`, `symbol`)
- **orders**: `id`, `user_id`, `symbol`, `side` (BUY/SELL), `type` (LIMIT/MARKET), `price_paise`, `quantity`, `filled_qty`, `status`, `blocked_paise` (remaining blocked for this order), `created_at`, `updated_at`; indexes on (`user_id`, `created_at`) and (`symbol`, `status`)
- **trades**: `id`, `symbol`, `price_paise`, `quantity`, `buy_order_id`, `sell_order_id`, `buyer_id`, `seller_id`, `executed_at`
- **processed_events**: `event_id` (PK), `processed_at` (for ledger idempotency)

Seed bot users with starting balances **and starting holdings** so sell orders are possible from day one.

---

## 7. REST API (v1)

All responses are JSON. Errors use one format:

```json
{ "error": { "code": "INSUFFICIENT_FUNDS", "message": "Available balance is lower than required ₹35,000.00" } }
```

| Method | Path | Auth | Purpose |
|---|---|---|---|
| POST | `/api/v1/auth/signup` | No | Create user + account with starting balance |
| POST | `/api/v1/auth/login` | No | Return a JWT (expiry e.g. 1 hour) |
| GET | `/api/v1/me` | Yes | Current user profile |
| GET | `/api/v1/symbols` | No | List symbols with last price |
| GET | `/api/v1/orderbook/{symbol}` | No | Top N price levels each side (aggregated quantity) |
| POST | `/api/v1/orders` | Yes | Place order |
| DELETE | `/api/v1/orders/{id}` | Yes | Cancel own order |
| GET | `/api/v1/orders` | Yes | Own orders, filter by status, paginated |
| GET | `/api/v1/trades` | Yes | Own trades, paginated |
| GET | `/api/v1/portfolio` | Yes | Balance (available/blocked) + holdings |
| GET | `/healthz` | No | Liveness |
| GET | `/readyz` | No | Readiness (DB, Redis, NATS reachable) |
| GET | `/metrics` | No | Prometheus metrics |
| GET (WS) | `/ws?symbols=TCS,INFY` | Optional | Live order book + trades |

Place order request:
```json
{ "symbol": "TCS", "side": "BUY", "type": "LIMIT", "price_paise": 350000, "quantity": 10 }
```
Response (order is **accepted**, not necessarily matched):
```json
{ "order_id": "ord_1042", "status": "OPEN" }
```

HTTP status codes: 200/201 success, 400 validation, 401 bad/missing token, 403 not your order, 404 not found, 409 invalid state (e.g. cancel a filled order), 429 rate limited, 503 engine overloaded, 500 server error.

### Order placement flow (must follow this order)
1. JWT middleware verifies the token and puts `user_id` in the request `context`.
2. Redis rate limit per user (e.g. 10 orders/sec; fixed window with `INCR` + `EXPIRE` first, token bucket later as an improvement).
3. Validate input (symbol exists and active, side/type valid, quantity > 0, price > 0 and a multiple of tick size).
4. In **one DB transaction**: lock the account/holding row (`SELECT ... FOR UPDATE`), check available funds/shares, move them to blocked, insert the order as `OPEN`. Commit.
5. Send the order to that symbol's engine goroutine through its channel.
6. Return `201` with the order ID immediately. Do not wait for matching.

---

## 8. Events (NATS JetStream)

- Stream `EXCHANGE` with subjects `exchange.trades.<symbol>` and `exchange.orders.<symbol>`.
- Every event has a unique `event_id`, a `type`, a `timestamp`, and a per-symbol `sequence` number assigned by the engine.

Trade event:
```json
{ "event_id": "evt_...", "type": "TRADE", "sequence": 1201, "symbol": "TCS",
  "trade_id": "t_88", "price_paise": 350000, "quantity": 10,
  "buy_order_id": "ord_1042", "sell_order_id": "ord_1007",
  "buyer_id": 42, "seller_id": 17, "timestamp": "2026-12-09T10:15:00Z" }
```

Other events: `ORDER_CANCELLED` (with remaining qty and reason: USER / MARKET_LEFTOVER / SELF_TRADE) and `BOOK_UPDATE` (aggregated levels for the WebSocket feed; this one does not need durability and can use core NATS).

### Ledger rules
- Durable JetStream consumer; **ack only after the DB transaction commits**.
- **Idempotent:** insert `event_id` into `processed_events` inside the same transaction. If it already exists, skip and ack. Explain to the developer why "at-least-once delivery" makes this necessary.
- One trade = one transaction: update buyer account (blocked → spent, refund price improvement), seller account (+ money), buyer holding (+ shares, update average price), seller holding (blocked shares −), both orders (`filled_qty`, `status`, `blocked_paise`), insert into `trades`.
- Lock rows in a **consistent order** (e.g. by user_id ascending) to avoid deadlocks. Explain deadlocks to the developer.

---

## 9. Concurrency design (the most important learning area)

- **Engine manager** holds `map[symbol]chan Command`. Created at startup; symbols don't change at runtime.
- **One goroutine per symbol** runs a loop with `select` over its command channel and `ctx.Done()`.
- Commands: `PlaceOrder`, `CancelOrder`, `Snapshot` (carries a reply channel so other goroutines can safely read the book).
- Channels are **buffered** (e.g. 1024). Discuss with the developer what happens when the buffer is full (back-pressure) and choose a policy: block with timeout, then reject with 503.
- **Order book data structure:**
  - Each side: price levels, each level a FIFO queue of orders.
  - `map[orderID]` → location for O(1) cancel lookup.
  - Start simple (sorted slice of price levels). Then **benchmark**, and improve (heap via `container/heap` or a B-tree) if needed. Record before/after numbers. This makes a great interview story.
- **Graceful shutdown:** on SIGINT/SIGTERM, stop accepting HTTP, cancel the context, let engine goroutines drain, flush NATS, close DB pools. Use `signal.NotifyContext` and `http.Server.Shutdown`.
- **Recovery on restart:** rebuild each symbol's book from `OPEN`/`PARTIALLY_FILLED` orders in PostgreSQL, ordered by `created_at`.
- Run all tests with `-race`. Never share the order book between goroutines without going through the channel.

---

## 10. Folder structure

```
stock-exchange-sim/
├── cmd/
│   ├── exchange/        # main.go: HTTP API + engine + WebSocket hub
│   ├── ledger/          # main.go: settlement consumer
│   └── simulator/       # main.go: trading bots
├── internal/
│   ├── engine/          # order book + matching (no HTTP/DB imports)
│   ├── api/             # handlers, middleware (JWT, rate limit, logging)
│   ├── auth/            # JWT issue/verify, bcrypt
│   ├── ledger/          # settlement logic
│   ├── store/           # PostgreSQL queries (pgx)
│   ├── events/          # NATS publish/subscribe, event types
│   ├── ws/              # WebSocket hub
│   ├── ratelimit/       # Redis rate limiter
│   ├── metrics/         # Prometheus metric definitions
│   └── config/          # env config loading
├── migrations/          # *.up.sql / *.down.sql
├── web/                 # Vue 3 + Vite frontend
├── deploy/
│   ├── prometheus.yml
│   ├── grafana/         # provisioned dashboards
│   └── k8s/             # optional Phase 6
├── docs/                # benchmarks.md, design notes
├── docker-compose.yml
├── Makefile             # make run, make test, make bench, make lint, make migrate
├── .env.example
├── .github/workflows/ci.yml
├── CLAUDE.md            # this file
└── README.md
```

Create folders only when a phase needs them. Phase 1 needs only `go.mod` and `internal/engine/`.

---

## 11. Phases (end-to-end steps)

Each phase lists what to learn, what to build, and acceptance checks. Do not start a phase until the previous one passes its checks and the developer confirms.

### Phase 0: Go concurrency foundations (about 1 week)
**Learn:** unbuffered vs buffered channels, closing channels, `range` over channels, `select`, `context` (cancel, timeout), `sync.Mutex` vs channels, worker pools, the race detector.
**Build:** small exercises in a separate `playground/` folder (not part of the project):
- Producer/consumer with a channel.
- `select` between two channels with a timeout.
- A worker that stops cleanly on `context` cancel.
- A worker pool processing 100 jobs with 5 workers, collecting results.
- A deliberate data race, found with `-race`, then fixed two ways (mutex, channel).
**Accept when:** the developer can explain each concept in their own words and all exercises pass with `-race`.

### Phase 1: Matching engine (about 2 weeks)
**Learn:** order book structure, price-time priority, partial fills, table-driven tests, benchmarks, profiling basics (`go test -cpuprofile`).
**Build (in `internal/engine`, pure Go, no DB/HTTP):**
1. Types: `Order`, `Trade`, `Side`, `OrderType`, `Command`, event types.
2. Order book for one symbol: add, match, cancel, top-N levels snapshot.
3. Limit orders with partial fills; market orders with protection price and leftover cancel; self-trade prevention.
4. Symbol goroutine loop with a command channel and `context`.
5. Engine manager for many symbols.
6. Table-driven tests for every rule in section 5, including: exact match, partial fill of incoming, partial fill of resting, multi-level sweep, FIFO at same price, cancel in the middle of a queue, cancel unknown ID, market order on empty book, self-trade, book never crossed.
7. Benchmarks: orders/sec for a random mix of orders; time per match.
**Accept when:** all tests pass with `-race`, benchmarks run, real numbers are recorded in `docs/benchmarks.md`, and the developer can draw the book on paper and explain each match.

### Phase 2: Order API, PostgreSQL and JWT (about 1-2 weeks)
**Learn:** `net/http` routing and middleware, JSON encode/decode and validation, PostgreSQL basics, migrations, `pgx` transactions, `SELECT ... FOR UPDATE`, bcrypt, JWT structure (header.payload.signature) and verification, putting values in `context`.
**Build:**
1. `docker-compose.yml` with PostgreSQL only.
2. Migrations for all tables in section 6; seed symbols.
3. Config loading from env; `slog` JSON logger; request logging middleware.
4. Signup, login, `/me`.
5. JWT middleware.
6. Place, cancel and list orders following the flow in section 7, including fund/share blocking.
7. Portfolio endpoint.
8. Book recovery from DB on startup.
9. Graceful shutdown.
10. Integration tests against a real PostgreSQL (test database in docker compose).
**Accept when:** using Postman, a user can sign up, log in, place and cancel orders, and see funds blocked/released; invalid tokens get 401; tests pass.

### Phase 3: Events, ledger and rate limiting (about 1-2 weeks)
**Learn:** event-driven architecture, publish/subscribe, NATS JetStream streams/consumers/acks, at-least-once delivery, idempotency, deadlocks and lock ordering, Redis basics.
**Build:**
1. Add NATS (with JetStream) and Redis to docker-compose.
2. Engine publishes TRADE and ORDER_CANCELLED events.
3. `cmd/ledger` with a durable consumer settling trades and cancels per section 8.
4. Redis per-user rate limiter middleware.
5. Tests: replaying the same event twice changes nothing; the invariant test below.
**Invariant test (must exist):** run thousands of random orders between many users, wait for the ledger to settle, then assert:
- Total money across all users (available + blocked) is unchanged.
- Total shares per symbol are unchanged.
- No negative balances or holdings.
- Each order's `filled_qty` ≤ `quantity`.
**Accept when:** invariants hold, and killing and restarting the ledger mid-run loses no trades and double-applies none.

### Phase 4: Live feed and UI (about 1 week)
**Learn:** WebSocket basics, a hub/broadcast pattern (register/unregister/broadcast channels), slow-client handling, CORS.
**Build:**
1. WebSocket hub subscribing to NATS; clients subscribe to symbols; send a book snapshot on connect, then updates.
2. Drop or disconnect slow clients instead of blocking the hub.
3. Vue 3 UI: login, symbol list, order book (bids/asks), price chart, order form, open orders with cancel, trade history, portfolio.
**Accept when:** two browser tabs see the same trade instantly, and a slow client cannot freeze others.

### Phase 5: Simulator, observability, Docker and CI (about 1-2 weeks)
**Learn:** load generation, Prometheus metric types (counter, gauge, histogram), Grafana, multi-stage Docker builds, GitHub Actions.
**Build:**
1. `cmd/simulator`: N bot users (configurable) placing random limit/market orders around a moving reference price (random walk), at a configurable rate.
2. Metrics: orders received/accepted/rejected (counter), trades executed (counter), match latency (histogram), engine channel depth (gauge), active WebSocket clients (gauge), ledger processing lag (histogram), HTTP request duration by route and status (histogram).
3. Prometheus + Grafana in docker-compose with a provisioned dashboard.
4. Multi-stage Dockerfiles for each service; `docker compose up` runs everything (DB, NATS, Redis, exchange, ledger, simulator, UI, Prometheus, Grafana), with migrations running automatically.
5. GitHub Actions: `golangci-lint`, `go test -race ./...`, build images.
6. README: what it is, architecture diagram, how to run, API summary, design decisions, benchmark and load results, what I learned.
**Accept when:** a fresh clone + `docker compose up` shows a live market in the UI and Grafana within a few minutes, and CI is green.

### Phase 6: Optional upgrades (pick any)
- Move the engine behind **gRPC** as its own service.
- Deploy to local **Kubernetes with kind** (Deployments, Services, ConfigMaps, Secrets).
- JWT in **HttpOnly cookies** + refresh tokens.
- Token-bucket rate limiter in a Redis Lua script.
- Order book optimization with before/after benchmarks.
- Stop-loss orders.
- OpenTelemetry tracing across exchange → NATS → ledger.

---

## 12. Code quality standards

- Idiomatic Go: small packages, clear names, errors returned (not panics), errors wrapped with `fmt.Errorf("...: %w", err)`, sentinel errors for domain cases (`ErrInsufficientFunds`, `ErrOrderNotFound`).
- Pass `context.Context` as the first argument through handlers, store calls and publishers.
- No global mutable state except configured dependencies created in `main`.
- Interfaces defined where they are used (consumer side), kept small, mainly for testing.
- Every package with logic has tests. Engine coverage should be high; explain coverage reports to the developer.
- `go vet` and `golangci-lint` clean before every commit.
- Logs: structured `slog` with `request_id`, `user_id`, `order_id` where relevant. Never log passwords or tokens.
- Validate all external input. Use parameterized SQL only (no string concatenation).

---

## 13. Resume outcome

At the end, help the developer write a resume entry with **real measured numbers**, for example:

> **Stock Exchange Simulator** (Go, PostgreSQL, NATS JetStream, Redis, WebSockets, Prometheus, Docker)
> Built a price-time priority matching engine handling [measured] orders/sec with p99 match latency of [measured] µs; event-driven ledger with idempotent, transactional settlement verified by money-conservation tests; live order book over WebSockets; Prometheus/Grafana observability and CI pipeline.

Only use numbers actually produced by benchmarks or load tests.

---

## 14. Out of scope

Real money, real market data, real exchange connectivity, regulatory features, mobile apps, and advanced order types (until Phase 6).

---

## 15. How to start the first session

1. Greet the developer, confirm you have read this file, and confirm **learning mode**.
2. Check the environment: Go version, Docker, Git. Help install anything missing.
3. Create the repository, initialize `go.mod`, and create the `playground/` folder for Phase 0.
4. Begin **Phase 0, Lesson 1: channels**, with a simple explanation, a tiny example, and the first exercise for the developer to write.
