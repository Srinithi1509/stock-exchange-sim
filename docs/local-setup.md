# Local setup

## 1. Start PostgreSQL, NATS and Redis (in Docker)

```
docker compose up -d        # start in the background
docker compose ps           # all 3 should say "healthy"
docker compose logs postgres
docker compose down         # stop (your data is kept in the "pgdata" volume)
docker compose down -v      # stop AND delete all data (fresh start)
```

The first start creates two databases:
- `exchange`: used when you run the app
- `exchange_test`: used by `go test` (tests wipe it each time)

## 2. Connect to PostgreSQL

**Option A: psql inside the container (nothing to install)**
```
docker compose exec postgres psql -U exchange -d exchange
```
Useful commands inside psql:
```
\dt                              -- list tables
\d orders                        -- show columns of a table
SELECT * FROM users;
SELECT * FROM accounts;
SELECT id, symbol, side, price_paise, quantity, status FROM orders ORDER BY id DESC LIMIT 10;
\q                               -- quit
```

**Option B: a GUI tool (DBeaver, pgAdmin, TablePlus, or the VS Code PostgreSQL extension)**

| Setting  | Value       |
|----------|-------------|
| Host     | localhost   |
| Port     | 5432        |
| Database | exchange    |
| User     | exchange    |
| Password | exchange    |

## 3. Run the exchange and the ledger (two terminals)

```
copy .env.example .env      # first time only; then put a long random JWT_SECRET in .env
go run ./cmd/exchange       # terminal 1: HTTP API + matching engine
go run ./cmd/ledger         # terminal 2: settles trades (moves money and shares)
```
The exchange runs the migrations, rebuilds the order books, and listens on http://localhost:8080. Press Ctrl+C in each terminal to stop it gracefully.

You can stop the ledger at any time. Trades keep happening, and their events wait in NATS. When you start the ledger again, it settles everything it missed.

**Look inside NATS and Redis:**
- NATS monitoring page: http://localhost:8222/jsz?streams=true&consumers=true (shows messages in the `EXCHANGE` stream and how many the `ledger` consumer has not acked yet)
- Redis: `docker compose exec redis redis-cli` then `KEYS ratelimit:*`

## 4. Open the trading UI (Vue)

Needs Node.js 20.19+ or 22.12+ (`node --version`). With the exchange and the ledger running:
```
cd web
npm install        # first time only
npm run dev        # dev server on http://localhost:5173
```
Open http://localhost:5173, create an account and trade.

- Vite forwards `/api` and `/ws` to the exchange on :8080 (see `web/vite.config.js`). The browser sees one origin, so no CORS setup is needed.
- **Buyer and seller in two tabs:** every tab has its own login (the token is in `sessionStorage`), so you can be two users in two tabs. New users own no shares: give the seller some with the SQL in section 5 first.
- The live feed is a WebSocket: `ws://localhost:8080/ws?symbols=TCS,INFY`. It sends `BOOK_UPDATE` (top 10 levels, at most 5 times per second) and `TRADE` (every trade, at once, without user IDs). If the exchange restarts, the page reconnects by itself.

## 5. Try the API (Postman or curl)

1. `POST /api/v1/auth/signup` with body `{"email":"asha@example.com","password":"secret123","name":"Asha"}`
2. `POST /api/v1/auth/login` with body `{"email":"asha@example.com","password":"secret123"}` and copy `token` from the response
3. In Postman, set Authorization → Bearer Token → paste the token
4. `GET /api/v1/portfolio` shows the ₹10,00,000 balance (100000000 paise)
5. `POST /api/v1/orders` with body `{"symbol":"TCS","side":"BUY","type":"LIMIT","price_paise":350000,"quantity":10}`
6. `GET /api/v1/portfolio` now shows 3500000 paise (₹35,000) blocked
7. `DELETE /api/v1/orders/1` releases the blocked money
8. `GET /api/v1/orderbook/TCS` shows the live book
9. After a match, `GET /api/v1/trades` and `GET /api/v1/portfolio` show the settled trade (the ledger must be running)
10. More than 10 orders in one second gives `429 RATE_LIMITED`

**To test SELL orders**, give yourself shares in psql first (new users own no shares):
```sql
INSERT INTO holdings (user_id, symbol, available_qty) VALUES (1, 'TCS', 100);
```

## 6. Run tests

```
docker compose up -d                 # DB/NATS/Redis tests need these running
go test -race ./...                  # includes the invariant test (~40s)
go test -short ./...                 # skips the slow invariant test
cd web && npm run build              # checks that the UI compiles
```
