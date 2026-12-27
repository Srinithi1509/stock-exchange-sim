package api

// Integration tests: real HTTP server + real engine + real PostgreSQL
// (the exchange_test database from docker compose).
//
// Run:  docker compose up -d
//       go test ./internal/api/
// If PostgreSQL is not reachable, these tests are skipped.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Srinithi1509/stock-exchange-sim/internal/auth"
	"github.com/Srinithi1509/stock-exchange-sim/internal/engine"
	"github.com/Srinithi1509/stock-exchange-sim/internal/store"
)

const startingBalance = 100_000_000 // ₹10,00,000 in paise

type testEnv struct {
	url        string        // base URL of the test HTTP server
	pool       *pgxpool.Pool // direct DB access for setup and checks
	st         *store.Store
	eng        *engine.Engine
	stopEngine func() // safe to call more than once
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	return newTestEnvWith(t, func(engine.Event) {})
}

// newTestEnvWith lets a test choose what happens with engine events.
func newTestEnvWith(t *testing.T, onEvent func(engine.Event)) *testEnv {
	t.Helper()
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		dbURL = "postgres://exchange:exchange@localhost:5432/exchange_test?sslmode=disable"
	}
	ctx := context.Background()

	st, err := store.New(ctx, dbURL)
	if err != nil {
		t.Skipf("PostgreSQL not available (start it with: docker compose up -d): %v", err)
	}
	t.Cleanup(st.Close)
	if err := store.Migrate(dbURL); err != nil {
		t.Fatal(err)
	}

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	lockTestDB(t, pool)
	// Start every test from empty tables (symbols stay).
	_, err = pool.Exec(ctx, `TRUNCATE users, accounts, holdings, orders, trades, processed_events RESTART IDENTITY CASCADE`)
	if err != nil {
		t.Fatal(err)
	}

	symbols, err := st.Symbols(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var cfgs []engine.SymbolConfig
	for _, s := range symbols {
		cfgs = append(cfgs, engine.SymbolConfig{Symbol: s.Symbol, LastPricePaise: s.ReferencePricePaise})
	}
	eng := engine.New(cfgs, engine.Config{}, onEvent)
	engCtx, cancelEngine := context.WithCancel(ctx)
	eng.Start(engCtx)
	var once sync.Once
	stopEngine := func() { once.Do(func() { cancelEngine(); eng.Wait() }) }
	t.Cleanup(stopEngine)

	tokens := auth.NewTokens("test-secret-test-secret-test-secret!", time.Hour)
	srv := httptest.NewServer(New(st, eng, tokens, symbols, Options{
		StartingBalancePaise: startingBalance,
		MarketProtectionPct:  5,
	}).Handler())
	t.Cleanup(srv.Close)

	return &testEnv{url: srv.URL + "/api/v1", pool: pool, st: st, eng: eng, stopEngine: stopEngine}
}

// call sends a JSON request and decodes the JSON response into out (if not nil).
// It returns the HTTP status code.
func (e *testEnv) call(t *testing.T, method, path, token string, body, out any) int {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req, err := http.NewRequest(method, e.url+path, &buf)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatalf("%s %s: decode response: %v", method, path, err)
		}
	}
	return resp.StatusCode
}

// signupAndLogin creates a user and returns its token.
func (e *testEnv) signupAndLogin(t *testing.T, email string) string {
	t.Helper()
	body := map[string]string{"email": email, "password": "password123", "name": "Test"}
	if code := e.call(t, "POST", "/auth/signup", "", body, nil); code != http.StatusCreated {
		t.Fatalf("signup: status %d", code)
	}
	creds := map[string]string{"email": email, "password": "password123"}
	var login struct{ Token string }
	if code := e.call(t, "POST", "/auth/login", "", creds, &login); code != http.StatusOK {
		t.Fatalf("login: status %d", code)
	}
	return login.Token
}

func (e *testEnv) portfolio(t *testing.T, token string) store.Portfolio {
	t.Helper()
	var p store.Portfolio
	if code := e.call(t, "GET", "/portfolio", token, nil, &p); code != http.StatusOK {
		t.Fatalf("portfolio: status %d", code)
	}
	return p
}

type errorResp struct {
	Error struct{ Code string }
}

type placeResp struct {
	OrderID int64 `json:"order_id"`
	Status  string
}

func limitOrder(symbol, side string, price, qty int64) map[string]any {
	return map[string]any{"symbol": symbol, "side": side, "type": "LIMIT", "price_paise": price, "quantity": qty}
}

func TestSignupLoginMe(t *testing.T) {
	env := newTestEnv(t)
	body := map[string]string{"email": "Asha@Example.com", "password": "password123", "name": "Asha"}

	if code := env.call(t, "POST", "/auth/signup", "", body, nil); code != http.StatusCreated {
		t.Fatalf("signup: status %d", code)
	}
	var e errorResp
	if code := env.call(t, "POST", "/auth/signup", "", body, &e); code != http.StatusConflict || e.Error.Code != "EMAIL_TAKEN" {
		t.Errorf("duplicate signup: status %d code %q", code, e.Error.Code)
	}

	wrong := map[string]string{"email": "asha@example.com", "password": "wrong-password"}
	if code := env.call(t, "POST", "/auth/login", "", wrong, nil); code != http.StatusUnauthorized {
		t.Errorf("wrong password: status %d, want 401", code)
	}

	creds := map[string]string{"email": "asha@example.com", "password": "password123"}
	var login struct{ Token string }
	if code := env.call(t, "POST", "/auth/login", "", creds, &login); code != http.StatusOK || login.Token == "" {
		t.Fatalf("login: status %d", code)
	}

	var me store.User
	if code := env.call(t, "GET", "/me", login.Token, nil, &me); code != http.StatusOK {
		t.Fatalf("me: status %d", code)
	}
	if me.Email != "asha@example.com" { // stored lowercase
		t.Errorf("email = %q", me.Email)
	}

	for _, token := range []string{"", "not-a-token", login.Token + "x"} {
		if code := env.call(t, "GET", "/me", token, nil, nil); code != http.StatusUnauthorized {
			t.Errorf("token %q: status %d, want 401", token, code)
		}
	}
}

func TestBuyBlocksFundsAndCancelReleasesThem(t *testing.T) {
	env := newTestEnv(t)
	token := env.signupAndLogin(t, "buyer@example.com")

	var placed placeResp
	code := env.call(t, "POST", "/orders", token, limitOrder("TCS", "BUY", 350000, 10), &placed)
	if code != http.StatusCreated || placed.Status != "OPEN" {
		t.Fatalf("place: status %d, body %+v", code, placed)
	}

	p := env.portfolio(t, token)
	if p.AvailablePaise != startingBalance-3_500_000 || p.BlockedPaise != 3_500_000 {
		t.Errorf("after place: %+v, want ₹35,000 blocked", p)
	}

	var cancelled store.Order
	path := fmt.Sprintf("/orders/%d", placed.OrderID)
	if code := env.call(t, "DELETE", path, token, nil, &cancelled); code != http.StatusOK {
		t.Fatalf("cancel: status %d", code)
	}
	if cancelled.Status != store.StatusCancelled || cancelled.BlockedPaise != 0 {
		t.Errorf("cancelled order: %+v", cancelled)
	}

	p = env.portfolio(t, token)
	if p.AvailablePaise != startingBalance || p.BlockedPaise != 0 {
		t.Errorf("after cancel: %+v, want everything released", p)
	}

	if code := env.call(t, "DELETE", path, token, nil, nil); code != http.StatusConflict {
		t.Errorf("second cancel: status %d, want 409", code)
	}
}

func TestSellBlocksShares(t *testing.T) {
	env := newTestEnv(t)
	token := env.signupAndLogin(t, "seller@example.com")

	var e errorResp
	code := env.call(t, "POST", "/orders", token, limitOrder("TCS", "SELL", 350000, 10), &e)
	if code != http.StatusBadRequest || e.Error.Code != "INSUFFICIENT_SHARES" {
		t.Fatalf("sell without shares: status %d code %q", code, e.Error.Code)
	}

	// Give the user 100 TCS shares directly in the DB (user id 1).
	_, err := env.pool.Exec(context.Background(),
		`INSERT INTO holdings (user_id, symbol, available_qty) VALUES (1, 'TCS', 100)`)
	if err != nil {
		t.Fatal(err)
	}

	var placed placeResp
	if code := env.call(t, "POST", "/orders", token, limitOrder("TCS", "SELL", 360000, 10), &placed); code != http.StatusCreated {
		t.Fatalf("sell: status %d", code)
	}
	h := env.portfolio(t, token).Holdings
	if len(h) != 1 || h[0].AvailableQty != 90 || h[0].BlockedQty != 10 {
		t.Errorf("after sell: %+v, want 90 available / 10 blocked", h)
	}

	if code := env.call(t, "DELETE", fmt.Sprintf("/orders/%d", placed.OrderID), token, nil, nil); code != http.StatusOK {
		t.Fatalf("cancel: status %d", code)
	}
	h = env.portfolio(t, token).Holdings
	if len(h) != 1 || h[0].AvailableQty != 100 || h[0].BlockedQty != 0 {
		t.Errorf("after cancel: %+v, want 100 available / 0 blocked", h)
	}
}

func TestMarketBuyBlocksProtectionPrice(t *testing.T) {
	env := newTestEnv(t)
	token := env.signupAndLogin(t, "market@example.com")

	order := map[string]any{"symbol": "TCS", "side": "BUY", "type": "MARKET", "quantity": 2}
	var placed placeResp
	if code := env.call(t, "POST", "/orders", token, order, &placed); code != http.StatusCreated {
		t.Fatalf("market buy: status %d", code)
	}
	// TCS reference price ₹3,500.00 → protection price +5% = ₹3,675.00
	if got := env.portfolio(t, token).BlockedPaise; got != 367500*2 {
		t.Errorf("blocked = %d, want %d", got, 367500*2)
	}
}

func TestCancelPermissions(t *testing.T) {
	env := newTestEnv(t)
	alice := env.signupAndLogin(t, "alice@example.com")
	bob := env.signupAndLogin(t, "bob@example.com")

	var placed placeResp
	env.call(t, "POST", "/orders", alice, limitOrder("INFY", "BUY", 149000, 1), &placed)

	if code := env.call(t, "DELETE", fmt.Sprintf("/orders/%d", placed.OrderID), bob, nil, nil); code != http.StatusForbidden {
		t.Errorf("bob cancels alice's order: status %d, want 403", code)
	}
	if code := env.call(t, "DELETE", "/orders/999999", alice, nil, nil); code != http.StatusNotFound {
		t.Errorf("unknown order: status %d, want 404", code)
	}
	if code := env.call(t, "DELETE", "/orders/abc", alice, nil, nil); code != http.StatusBadRequest {
		t.Errorf("bad id: status %d, want 400", code)
	}
}

func TestPlaceOrderValidation(t *testing.T) {
	env := newTestEnv(t)
	token := env.signupAndLogin(t, "v@example.com")

	tests := []struct {
		name  string
		order map[string]any
		code  string
	}{
		{"unknown symbol", limitOrder("NOPE", "BUY", 100, 1), "UNKNOWN_SYMBOL"},
		{"bad side", limitOrder("TCS", "HOLD", 350000, 1), "INVALID_SIDE"},
		{"zero quantity", limitOrder("TCS", "BUY", 350000, 0), "INVALID_QUANTITY"},
		{"price not on tick", limitOrder("TCS", "BUY", 350003, 1), "INVALID_PRICE"},
		{"zero price", limitOrder("TCS", "BUY", 0, 1), "INVALID_PRICE"},
		{"bad type", map[string]any{"symbol": "TCS", "side": "BUY", "type": "STOP", "quantity": 1}, "INVALID_TYPE"},
		{"market with price", map[string]any{"symbol": "TCS", "side": "BUY", "type": "MARKET", "price_paise": 350000, "quantity": 1}, "INVALID_PRICE"},
		{"unknown field", map[string]any{"symbol": "TCS", "side": "BUY", "type": "LIMIT", "qty": 1}, "INVALID_JSON"},
		{"too expensive", limitOrder("TCS", "BUY", 350000, 1000), "INSUFFICIENT_FUNDS"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var e errorResp
			if status := env.call(t, "POST", "/orders", token, tc.order, &e); status != http.StatusBadRequest || e.Error.Code != tc.code {
				t.Errorf("status %d code %q, want 400 %q", status, e.Error.Code, tc.code)
			}
		})
	}
}

// TestConcurrentOrdersCannotOverspend: 20 orders of ₹1,00,000 each arrive at
// the same time from a user with ₹10,00,000. Exactly 10 must succeed.
// This proves SELECT ... FOR UPDATE prevents double-spending.
func TestConcurrentOrdersCannotOverspend(t *testing.T) {
	env := newTestEnv(t)
	token := env.signupAndLogin(t, "racer@example.com")

	var mu sync.Mutex
	codes := map[int]int{}
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// ₹1,000.00 × 100 = ₹1,00,000 each. Price below the market, so no matching.
			code := env.call(t, "POST", "/orders", token, limitOrder("INFY", "BUY", 100000, 100), nil)
			mu.Lock()
			codes[code]++
			mu.Unlock()
		}()
	}
	wg.Wait()

	if codes[http.StatusCreated] != 10 || codes[http.StatusBadRequest] != 10 {
		t.Errorf("status counts = %v, want 10×201 and 10×400", codes)
	}
	p := env.portfolio(t, token)
	if p.AvailablePaise != 0 || p.BlockedPaise != startingBalance {
		t.Errorf("portfolio = %+v, want all money blocked and none available", p)
	}
}

func TestListOrders(t *testing.T) {
	env := newTestEnv(t)
	token := env.signupAndLogin(t, "lister@example.com")

	var first placeResp
	env.call(t, "POST", "/orders", token, limitOrder("ITC", "BUY", 44000, 1), &first)
	env.call(t, "POST", "/orders", token, limitOrder("ITC", "BUY", 44005, 1), nil)
	env.call(t, "POST", "/orders", token, limitOrder("ITC", "BUY", 44010, 1), nil)
	env.call(t, "DELETE", fmt.Sprintf("/orders/%d", first.OrderID), token, nil, nil)

	var list struct{ Orders []store.Order }
	env.call(t, "GET", "/orders", token, nil, &list)
	if len(list.Orders) != 3 {
		t.Errorf("all orders: got %d, want 3", len(list.Orders))
	}
	env.call(t, "GET", "/orders?status=OPEN", token, nil, &list)
	if len(list.Orders) != 2 {
		t.Errorf("open orders: got %d, want 2", len(list.Orders))
	}
	env.call(t, "GET", "/orders?limit=1&offset=1", token, nil, &list)
	if len(list.Orders) != 1 || list.Orders[0].PricePaise != 44005 {
		t.Errorf("page 2 of size 1: %+v, want the middle order", list.Orders)
	}
	if code := env.call(t, "GET", "/orders?limit=500", token, nil, nil); code != http.StatusBadRequest {
		t.Errorf("limit=500: status %d, want 400", code)
	}
}

func TestOrderBookAndSymbols(t *testing.T) {
	env := newTestEnv(t)
	token := env.signupAndLogin(t, "book@example.com")
	env.call(t, "POST", "/orders", token, limitOrder("RELIANCE", "BUY", 249000, 4), nil)

	var snap engine.Snapshot
	if code := env.call(t, "GET", "/orderbook/RELIANCE", "", nil, &snap); code != http.StatusOK {
		t.Fatalf("orderbook: status %d", code)
	}
	if len(snap.Bids) != 1 || snap.Bids[0].Quantity != 4 {
		t.Errorf("bids = %+v", snap.Bids)
	}

	var syms struct{ Symbols []symbolResponse }
	env.call(t, "GET", "/symbols", "", nil, &syms)
	if len(syms.Symbols) != 5 {
		t.Errorf("symbols = %d, want 5", len(syms.Symbols))
	}
}

// lockTestDB takes a PostgreSQL advisory lock for the whole test. Test
// packages run in parallel and share one test database; the lock makes
// them take turns so one test never wipes another test's data.
func lockTestDB(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(424242)`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = conn.Exec(ctx, `SELECT pg_advisory_unlock(424242)`)
		conn.Release()
	})
}
