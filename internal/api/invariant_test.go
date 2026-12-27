package api

// The invariant test: the whole system (HTTP → DB blocking → engine → NATS
// → ledger → DB settlement) under thousands of random orders.
//
// After everything has settled, nothing may be created or lost:
//   - total money (available + blocked) over all users is unchanged
//   - total shares per symbol are unchanged
//   - no negative balances or holdings, filled_qty <= quantity
//   - blocked money/shares exactly match what open orders still need
//   - the engine's books match the open orders in the database
//
// Halfway through, the ledger is stopped and started again, to prove that
// no trade is lost and none is applied twice.
//
// Needs PostgreSQL and NATS: docker compose up -d

import (
	"context"
	"fmt"
	"math/rand/v2"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/Srinithi1509/stock-exchange-sim/internal/events"
	"github.com/Srinithi1509/stock-exchange-sim/internal/ledger"
)

func TestInvariantsUnderRandomTrading(t *testing.T) {
	if testing.Short() {
		t.Skip("slow test")
	}
	nc, err := nats.Connect(nats.DefaultURL, nats.Timeout(time.Second))
	if err != nil {
		t.Skipf("NATS not available (start it with: docker compose up -d): %v", err)
	}
	defer nc.Close()
	js, err := jetstream.New(nc)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// Own stream names, so this test never touches the real EXCHANGE stream.
	suffix := fmt.Sprint(time.Now().UnixNano())
	names := events.Names{Stream: "TEST_INV_" + suffix, SubjectPrefix: "testinv" + suffix, Consumer: "ledger"}
	if _, err := events.SetupStream(ctx, js, names); err != nil {
		t.Fatal(err)
	}
	defer js.DeleteStream(ctx, names.Stream)

	// Wire it like production: engine → publisher → NATS → ledger → DB.
	pub := events.NewPublisher(js, names, 10_000)
	env := newTestEnvWith(t, pub.Handle)
	go pub.Run(ctx)

	startLedger := func() (stop func()) {
		lctx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			if err := ledger.New(env.st).Consume(lctx, js, names); err != nil {
				t.Errorf("ledger: %v", err)
			}
		}()
		return func() { cancel(); <-done }
	}
	stopLedger := startLedger()

	// 20 users, each with ₹10,00,000 and 1,000 TCS + 1,000 INFY shares.
	const users = 20
	tokens := make([]string, users)
	for i := range users {
		tokens[i] = env.signupAndLogin(t, fmt.Sprintf("user%d@example.com", i))
	}
	if _, err := env.pool.Exec(ctx,
		`INSERT INTO holdings (user_id, symbol, available_qty, avg_price_paise)
		 SELECT u.id, s.symbol, 1000, s.reference_price_paise
		 FROM users u CROSS JOIN symbols s WHERE s.symbol IN ('TCS', 'INFY')`); err != nil {
		t.Fatal(err)
	}
	moneyBefore := env.sumInt(t, `SELECT SUM(available_paise + blocked_paise) FROM accounts`)
	tcsBefore := env.sumInt(t, `SELECT SUM(available_qty + blocked_qty) FROM holdings WHERE symbol = 'TCS'`)
	infyBefore := env.sumInt(t, `SELECT SUM(available_qty + blocked_qty) FROM holdings WHERE symbol = 'INFY'`)

	// Phase 1 → restart the ledger → phase 2.
	trader := &randomTrader{env: env, tokens: tokens}
	trader.run(t, 1000, 1)
	stopLedger()
	t.Log("ledger stopped; trading continues while it is down")
	trader.run(t, 500, 2)
	stopLedger = startLedger()
	t.Log("ledger started again")
	trader.run(t, 500, 3)
	t.Logf("orders accepted: %d, cancels: %d", trader.accepted, trader.cancelled)

	env.waitUntilSettled(t, pub, js, names)
	stopLedger()

	// ---- Invariants ----
	if got := env.sumInt(t, `SELECT SUM(available_paise + blocked_paise) FROM accounts`); got != moneyBefore {
		t.Errorf("total money changed: before %d, after %d", moneyBefore, got)
	}
	if got := env.sumInt(t, `SELECT SUM(available_qty + blocked_qty) FROM holdings WHERE symbol = 'TCS'`); got != tcsBefore {
		t.Errorf("total TCS shares changed: before %d, after %d", tcsBefore, got)
	}
	if got := env.sumInt(t, `SELECT SUM(available_qty + blocked_qty) FROM holdings WHERE symbol = 'INFY'`); got != infyBefore {
		t.Errorf("total INFY shares changed: before %d, after %d", infyBefore, got)
	}

	zeroChecks := map[string]string{
		"negative balances": `SELECT COUNT(*) FROM accounts WHERE available_paise < 0 OR blocked_paise < 0`,
		"negative holdings": `SELECT COUNT(*) FROM holdings WHERE available_qty < 0 OR blocked_qty < 0`,
		"overfilled orders": `SELECT COUNT(*) FROM orders WHERE filled_qty > quantity`,
		"closed orders still blocking money": `SELECT COUNT(*) FROM orders
			WHERE status NOT IN ('OPEN', 'PARTIALLY_FILLED') AND blocked_paise <> 0`,
		"account blocked != sum of its orders' blocked": `SELECT COUNT(*) FROM accounts a
			WHERE a.blocked_paise <> (SELECT COALESCE(SUM(o.blocked_paise), 0) FROM orders o WHERE o.user_id = a.user_id)`,
		"holding blocked != open sell quantity": `SELECT COUNT(*) FROM holdings h
			WHERE h.blocked_qty <> (SELECT COALESCE(SUM(o.quantity - o.filled_qty), 0) FROM orders o
			                        WHERE o.user_id = h.user_id AND o.symbol = h.symbol AND o.side = 'SELL'
			                          AND o.status IN ('OPEN', 'PARTIALLY_FILLED'))`,
		"filled_qty != sum of its trades": `SELECT COUNT(*) FROM orders o
			WHERE o.filled_qty <> (SELECT COALESCE(SUM(t.quantity), 0) FROM trades t
			                       WHERE t.buy_order_id = o.id OR t.sell_order_id = o.id)`,
		"market orders left open": `SELECT COUNT(*) FROM orders WHERE type = 'MARKET' AND status IN ('OPEN', 'PARTIALLY_FILLED')`,
	}
	for name, query := range zeroChecks {
		if got := env.sumInt(t, query); got != 0 {
			t.Errorf("%s: %d rows", name, got)
		}
	}

	// The engine's books must hold exactly what the DB says is still open.
	for _, symbol := range []string{"TCS", "INFY"} {
		snap, err := env.eng.Snapshot(ctx, symbol, 1_000_000)
		if err != nil {
			t.Fatal(err)
		}
		var inBook int64
		for _, lvl := range append(snap.Bids, snap.Asks...) {
			inBook += lvl.Quantity
		}
		inDB := env.sumInt(t, fmt.Sprintf(`SELECT COALESCE(SUM(quantity - filled_qty), 0) FROM orders
			WHERE symbol = '%s' AND status IN ('OPEN', 'PARTIALLY_FILLED')`, symbol))
		if inBook != inDB {
			t.Errorf("%s: engine book has %d shares resting, DB open orders have %d", symbol, inBook, inDB)
		}
	}

	trades := env.sumInt(t, `SELECT COUNT(*) FROM trades`)
	if trades < 100 {
		t.Errorf("only %d trades: the test did not exercise matching enough", trades)
	}
	t.Logf("trades settled: %d", trades)

	// Stop the engine before closing the publisher (Close must come last).
	env.stopEngine()
	pub.Close()
	<-pub.Done()
}

// randomTrader sends random orders and cancels from many goroutines.
type randomTrader struct {
	env    *testEnv
	tokens []string

	mu        sync.Mutex
	placed    []placedOrder // so we can cancel some later
	accepted  int
	cancelled int
}

type placedOrder struct {
	id    int64
	token string
}

func (rt *randomTrader) run(t *testing.T, orders int, seed uint64) {
	t.Helper()
	const workers = 8
	var wg sync.WaitGroup
	for w := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rng := rand.New(rand.NewPCG(seed, uint64(w)))
			for range orders / workers {
				if rng.IntN(10) == 0 {
					rt.cancelRandom(t, rng)
					continue
				}
				rt.placeRandom(t, rng)
			}
		}()
	}
	wg.Wait()
}

func (rt *randomTrader) placeRandom(t *testing.T, rng *rand.Rand) {
	token := rt.tokens[rng.IntN(len(rt.tokens))]
	symbol, ref := "TCS", int64(350000)
	if rng.IntN(2) == 0 {
		symbol, ref = "INFY", 150000
	}
	side := "BUY"
	if rng.IntN(2) == 0 {
		side = "SELL"
	}
	order := map[string]any{"symbol": symbol, "side": side, "quantity": rng.Int64N(20) + 1}
	if rng.IntN(10) == 0 {
		order["type"] = "MARKET"
	} else {
		order["type"] = "LIMIT"
		order["price_paise"] = ref + (rng.Int64N(41)-20)*5 // within ±₹1.00 of the reference
	}

	var resp placeResp
	code := rt.env.call(t, "POST", "/orders", token, order, &resp)
	switch code {
	case http.StatusCreated:
		rt.mu.Lock()
		rt.placed = append(rt.placed, placedOrder{resp.OrderID, token})
		rt.accepted++
		rt.mu.Unlock()
	case http.StatusBadRequest: // not enough money or shares: fine
	default:
		t.Errorf("place order: unexpected status %d", code)
	}
}

func (rt *randomTrader) cancelRandom(t *testing.T, rng *rand.Rand) {
	rt.mu.Lock()
	if len(rt.placed) == 0 {
		rt.mu.Unlock()
		return
	}
	p := rt.placed[rng.IntN(len(rt.placed))]
	rt.mu.Unlock()

	code := rt.env.call(t, "DELETE", fmt.Sprintf("/orders/%d", p.id), p.token, nil, nil)
	switch code {
	case http.StatusOK:
		rt.mu.Lock()
		rt.cancelled++
		rt.mu.Unlock()
	case http.StatusConflict: // already filled or cancelled: fine
	default:
		t.Errorf("cancel order: unexpected status %d", code)
	}
}

// waitUntilSettled waits until every event has gone engine → NATS → ledger → DB.
func (e *testEnv) waitUntilSettled(t *testing.T, pub *events.Publisher, js jetstream.JetStream, names events.Names) {
	t.Helper()
	ctx := context.Background()
	// 1. A snapshot queues behind all earlier commands, so after it answers,
	//    the engine has emitted every event for that symbol.
	for _, symbol := range []string{"TCS", "INFY"} {
		if _, err := e.eng.Snapshot(ctx, symbol, 1); err != nil {
			t.Fatal(err)
		}
	}
	// 2. Publisher queue empty, and 3. ledger has acked everything.
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		if pub.Pending() == 0 {
			cons, err := js.Consumer(ctx, names.Stream, names.Consumer)
			if err != nil {
				t.Fatal(err)
			}
			info, err := cons.Info(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if info.NumPending == 0 && info.NumAckPending == 0 {
				return
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("events were not settled within 60s")
}

func (e *testEnv) sumInt(t *testing.T, query string) int64 {
	t.Helper()
	var n int64
	if err := e.pool.QueryRow(context.Background(), query).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}
