package store

// Settlement tests against the exchange_test database.
// Run: docker compose up -d && go test ./internal/store/

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const balance = 100_000_000 // ₹10,00,000

func newTestStore(t *testing.T) *Store {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		url = "postgres://exchange:exchange@localhost:5432/exchange_test?sslmode=disable"
	}
	ctx := context.Background()
	s, err := New(ctx, url)
	if err != nil {
		t.Skipf("PostgreSQL not available (start it with: docker compose up -d): %v", err)
	}
	t.Cleanup(s.Close)
	lockTestDB(t, s.pool)
	if err := Migrate(url); err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(ctx,
		`TRUNCATE users, accounts, holdings, orders, trades, processed_events RESTART IDENTITY CASCADE`); err != nil {
		t.Fatal(err)
	}
	return s
}

func newUser(t *testing.T, s *Store, email string) int64 {
	t.Helper()
	u, err := s.CreateUser(context.Background(), email, "hash", "Test", balance)
	if err != nil {
		t.Fatal(err)
	}
	return u.ID
}

func giveShares(t *testing.T, s *Store, userID int64, symbol string, qty, avg int64) {
	t.Helper()
	_, err := s.pool.Exec(context.Background(),
		`INSERT INTO holdings (user_id, symbol, available_qty, avg_price_paise) VALUES ($1, $2, $3, $4)`,
		userID, symbol, qty, avg)
	if err != nil {
		t.Fatal(err)
	}
}

func place(t *testing.T, s *Store, n NewOrder) Order {
	t.Helper()
	o, err := s.PlaceOrder(context.Background(), n)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

type accountRow struct{ available, blocked int64 }

func account(t *testing.T, s *Store, userID int64) accountRow {
	t.Helper()
	var a accountRow
	err := s.pool.QueryRow(context.Background(),
		`SELECT available_paise, blocked_paise FROM accounts WHERE user_id = $1`, userID).Scan(&a.available, &a.blocked)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

type holdingRow struct{ available, blocked, avg int64 }

func holding(t *testing.T, s *Store, userID int64, symbol string) holdingRow {
	t.Helper()
	var h holdingRow
	err := s.pool.QueryRow(context.Background(),
		`SELECT available_qty, blocked_qty, avg_price_paise FROM holdings WHERE user_id = $1 AND symbol = $2`,
		userID, symbol).Scan(&h.available, &h.blocked, &h.avg)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func order(t *testing.T, s *Store, id int64) Order {
	t.Helper()
	o, err := s.OrderByID(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func TestSettleTradeMovesMoneyAndShares(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	buyer, seller := newUser(t, s, "b@x.com"), newUser(t, s, "s@x.com")
	giveShares(t, s, seller, "TCS", 100, 300000)

	// Buyer bids ₹3,510, seller asks ₹3,500. Trade happens at ₹3,500 (the
	// resting sell price), so the buyer gets ₹10 × 10 = ₹100 back.
	sell := place(t, s, NewOrder{UserID: seller, Symbol: "TCS", Side: SideSell, Type: TypeLimit, PricePaise: 350000, Quantity: 10})
	buy := place(t, s, NewOrder{UserID: buyer, Symbol: "TCS", Side: SideBuy, Type: TypeLimit, PricePaise: 351000, Quantity: 10})

	fill := Fill{EventID: "evt_1", Symbol: "TCS", PricePaise: 350000, Quantity: 10,
		BuyOrderID: buy.ID, SellOrderID: sell.ID, BuyerID: buyer, SellerID: seller, ExecutedAt: time.Now()}
	applied, err := s.SettleTrade(ctx, fill)
	if err != nil || !applied {
		t.Fatalf("SettleTrade: applied=%v err=%v", applied, err)
	}

	check := func() {
		t.Helper()
		if got, want := account(t, s, buyer), (accountRow{balance - 3_500_000, 0}); got != want {
			t.Errorf("buyer account = %+v, want %+v", got, want)
		}
		if got, want := account(t, s, seller), (accountRow{balance + 3_500_000, 0}); got != want {
			t.Errorf("seller account = %+v, want %+v", got, want)
		}
		if got, want := holding(t, s, buyer, "TCS"), (holdingRow{10, 0, 350000}); got != want {
			t.Errorf("buyer holding = %+v, want %+v", got, want)
		}
		if got, want := holding(t, s, seller, "TCS"), (holdingRow{90, 0, 300000}); got != want {
			t.Errorf("seller holding = %+v, want %+v", got, want)
		}
		for _, id := range []int64{buy.ID, sell.ID} {
			if o := order(t, s, id); o.Status != StatusFilled || o.FilledQty != 10 || o.BlockedPaise != 0 {
				t.Errorf("order %d = %+v", id, o)
			}
		}
		trades, _ := s.ListTrades(ctx, buyer, 10, 0)
		if len(trades) != 1 || trades[0].Side != "BUY" || trades[0].OrderID != buy.ID {
			t.Errorf("buyer trades = %+v", trades)
		}
	}
	check()

	// At-least-once delivery: the SAME event arrives again. Nothing must change.
	applied, err = s.SettleTrade(ctx, fill)
	if err != nil || applied {
		t.Fatalf("replay: applied=%v err=%v, want applied=false", applied, err)
	}
	check()
}

func TestSettleTradePartialFillThenCancel(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	buyer, seller := newUser(t, s, "b@x.com"), newUser(t, s, "s@x.com")
	giveShares(t, s, seller, "TCS", 4, 0)

	buy := place(t, s, NewOrder{UserID: buyer, Symbol: "TCS", Side: SideBuy, Type: TypeLimit, PricePaise: 350000, Quantity: 10})
	sell := place(t, s, NewOrder{UserID: seller, Symbol: "TCS", Side: SideSell, Type: TypeLimit, PricePaise: 350000, Quantity: 4})

	if _, err := s.SettleTrade(ctx, Fill{EventID: "evt_1", Symbol: "TCS", PricePaise: 350000, Quantity: 4,
		BuyOrderID: buy.ID, SellOrderID: sell.ID, BuyerID: buyer, SellerID: seller, ExecutedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if o := order(t, s, buy.ID); o.Status != StatusPartiallyFilled || o.BlockedPaise != 6*350000 {
		t.Errorf("after fill: %+v", o)
	}

	if _, err := s.CancelOrder(ctx, buy.ID, 6); err != nil {
		t.Fatal(err)
	}
	if o := order(t, s, buy.ID); o.Status != StatusCancelled || o.FilledQty != 4 || o.BlockedPaise != 0 {
		t.Errorf("after cancel: %+v", o)
	}
	if got, want := account(t, s, buyer), (accountRow{balance - 4*350000, 0}); got != want {
		t.Errorf("buyer account = %+v, want %+v", got, want)
	}
}

// The user cancels BEFORE the ledger settles an earlier fill. The fill must
// still settle correctly and the order must stay CANCELLED.
func TestSettleTradeAfterUserCancel(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	buyer, seller := newUser(t, s, "b@x.com"), newUser(t, s, "s@x.com")
	giveShares(t, s, seller, "TCS", 4, 0)

	buy := place(t, s, NewOrder{UserID: buyer, Symbol: "TCS", Side: SideBuy, Type: TypeLimit, PricePaise: 350000, Quantity: 10})
	sell := place(t, s, NewOrder{UserID: seller, Symbol: "TCS", Side: SideSell, Type: TypeLimit, PricePaise: 350000, Quantity: 4})

	// Engine matched 4, user cancelled the other 6; the API updates the DB first.
	if _, err := s.CancelOrder(ctx, buy.ID, 6); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SettleTrade(ctx, Fill{EventID: "evt_1", Symbol: "TCS", PricePaise: 350000, Quantity: 4,
		BuyOrderID: buy.ID, SellOrderID: sell.ID, BuyerID: buyer, SellerID: seller, ExecutedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}

	if o := order(t, s, buy.ID); o.Status != StatusCancelled || o.FilledQty != 4 || o.BlockedPaise != 0 {
		t.Errorf("buy order = %+v", o)
	}
	if got, want := account(t, s, buyer), (accountRow{balance - 4*350000, 0}); got != want {
		t.Errorf("buyer account = %+v, want %+v", got, want)
	}
}

func TestSettleCancelReleasesMarketLeftover(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	buyer := newUser(t, s, "b@x.com")
	buy := place(t, s, NewOrder{UserID: buyer, Symbol: "TCS", Side: SideBuy, Type: TypeMarket, PricePaise: 367500, Quantity: 2})

	applied, err := s.SettleCancel(ctx, "evt_c1", buy.ID, 2)
	if err != nil || !applied {
		t.Fatalf("SettleCancel: applied=%v err=%v", applied, err)
	}
	if got, want := account(t, s, buyer), (accountRow{balance, 0}); got != want {
		t.Errorf("account = %+v, want %+v", got, want)
	}
	if applied, err := s.SettleCancel(ctx, "evt_c1", buy.ID, 2); err != nil || applied {
		t.Errorf("replay: applied=%v err=%v, want applied=false", applied, err)
	}
	if got, want := account(t, s, buyer), (accountRow{balance, 0}); got != want {
		t.Errorf("after replay: account = %+v, want %+v", got, want)
	}
}

func TestSettleTradeAveragePrice(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	buyer, seller := newUser(t, s, "b@x.com"), newUser(t, s, "s@x.com")
	giveShares(t, s, buyer, "ITC", 10, 40000) // already owns 10 @ ₹400
	giveShares(t, s, seller, "ITC", 10, 0)

	sell := place(t, s, NewOrder{UserID: seller, Symbol: "ITC", Side: SideSell, Type: TypeLimit, PricePaise: 50000, Quantity: 10})
	buy := place(t, s, NewOrder{UserID: buyer, Symbol: "ITC", Side: SideBuy, Type: TypeLimit, PricePaise: 50000, Quantity: 10})
	if _, err := s.SettleTrade(ctx, Fill{EventID: "evt_1", Symbol: "ITC", PricePaise: 50000, Quantity: 10,
		BuyOrderID: buy.ID, SellOrderID: sell.ID, BuyerID: buyer, SellerID: seller, ExecutedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	// (10 × ₹400 + 10 × ₹500) / 20 = ₹450
	if got := holding(t, s, buyer, "ITC"); got.available != 20 || got.avg != 45000 {
		t.Errorf("holding = %+v, want 20 shares @ 45000", got)
	}
	prices, err := s.LastTradePrices(ctx)
	if err != nil || prices["ITC"] != 50000 {
		t.Errorf("last prices = %v, err %v", prices, err)
	}
}

func TestRecentTradesNewestFirst(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	buyer, seller := newUser(t, s, "b@x.com"), newUser(t, s, "s@x.com")
	giveShares(t, s, seller, "TCS", 10, 0)
	buy := place(t, s, NewOrder{UserID: buyer, Symbol: "TCS", Side: SideBuy, Type: TypeLimit, PricePaise: 350000, Quantity: 10})
	sell := place(t, s, NewOrder{UserID: seller, Symbol: "TCS", Side: SideSell, Type: TypeLimit, PricePaise: 350000, Quantity: 10})

	// Two fills, one second apart: 4 shares, then 6 shares.
	start := time.Now()
	for i, f := range []Fill{{EventID: "evt_1", Quantity: 4}, {EventID: "evt_2", Quantity: 6}} {
		f.Symbol, f.PricePaise = "TCS", 350000
		f.BuyOrderID, f.SellOrderID, f.BuyerID, f.SellerID = buy.ID, sell.ID, buyer, seller
		f.ExecutedAt = start.Add(time.Duration(i) * time.Second)
		if _, err := s.SettleTrade(ctx, f); err != nil {
			t.Fatal(err)
		}
	}

	trades, err := s.RecentTrades(ctx, "TCS", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(trades) != 2 || trades[0].Quantity != 6 || trades[1].Quantity != 4 || trades[0].PricePaise != 350000 {
		t.Errorf("trades = %+v, want the 6 (newest) then the 4", trades)
	}
	if trades, _ := s.RecentTrades(ctx, "TCS", 1); len(trades) != 1 || trades[0].Quantity != 6 {
		t.Errorf("limit 1: %+v, want only the newest", trades)
	}
	if trades, _ := s.RecentTrades(ctx, "INFY", 10); len(trades) != 0 {
		t.Errorf("INFY: %+v, want none", trades)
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
