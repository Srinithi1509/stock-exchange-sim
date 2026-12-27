# Local setup

## 1. Start PostgreSQL (in Docker)

```
docker compose up -d        # start in the background
docker compose ps           # STATUS should say "healthy"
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

## 3. Run the exchange

```
copy .env.example .env      # first time only; then put a long random JWT_SECRET in .env
go run ./cmd/exchange
```
On start it runs the migrations (creates tables), rebuilds the order books, and listens on http://localhost:8080. Press Ctrl+C to stop it gracefully.

## 4. Try the API (Postman or curl)

1. `POST /api/v1/auth/signup` with body `{"email":"asha@example.com","password":"secret123","name":"Asha"}`
2. `POST /api/v1/auth/login` with body `{"email":"asha@example.com","password":"secret123"}` and copy `token` from the response
3. In Postman, set Authorization → Bearer Token → paste the token
4. `GET /api/v1/portfolio` shows the ₹10,00,000 balance (100000000 paise)
5. `POST /api/v1/orders` with body `{"symbol":"TCS","side":"BUY","type":"LIMIT","price_paise":350000,"quantity":10}`
6. `GET /api/v1/portfolio` now shows 3500000 paise (₹35,000) blocked
7. `DELETE /api/v1/orders/1` releases the blocked money
8. `GET /api/v1/orderbook/TCS` shows the live book

**To test SELL orders**, give yourself shares in psql first (new users own no shares):
```sql
INSERT INTO holdings (user_id, symbol, available_qty) VALUES (1, 'TCS', 100);
```

## 5. Run tests

```
docker compose up -d                 # API tests need PostgreSQL
go test -race ./...
```
