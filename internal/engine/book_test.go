package engine

import (
	"errors"
	"math/rand/v2"
	"slices"
	"testing"
)

// Small helpers so test cases stay short and readable.
func limit(id, user int64, side Side, price, qty int64) Order {
	return Order{ID: id, UserID: user, Side: side, Type: Limit, PricePaise: price, Quantity: qty}
}

func market(id, user int64, side Side, protection, qty int64) Order {
	return Order{ID: id, UserID: user, Side: side, Type: Market, PricePaise: protection, Quantity: qty}
}

func trade(price, qty, buyID, sellID, buyer, seller int64) Trade {
	return Trade{Symbol: "TCS", PricePaise: price, Quantity: qty,
		BuyOrderID: buyID, SellOrderID: sellID, BuyerID: buyer, SellerID: seller}
}

// TestPlace is a table-driven test: each case places some orders in sequence,
// then checks every trade, every cancel, and the final book.
func TestPlace(t *testing.T) {
	tests := []struct {
		name        string
		orders      []Order
		wantTrades  []Trade
		wantCancels []Cancel
		wantBids    []Level
		wantAsks    []Level
	}{
		{
			name: "no cross: both orders rest",
			orders: []Order{
				limit(1, 1, Buy, 9900, 10),
				limit(2, 2, Sell, 10000, 10),
			},
			wantBids: []Level{{9900, 10, 1}},
			wantAsks: []Level{{10000, 10, 1}},
		},
		{
			name: "exact match empties the book",
			orders: []Order{
				limit(1, 1, Sell, 10000, 10),
				limit(2, 2, Buy, 10000, 10),
			},
			wantTrades: []Trade{trade(10000, 10, 2, 1, 2, 1)},
		},
		{
			name: "partial fill of incoming: leftover rests",
			orders: []Order{
				limit(1, 1, Sell, 10000, 5),
				limit(2, 2, Buy, 10000, 10),
			},
			wantTrades: []Trade{trade(10000, 5, 2, 1, 2, 1)},
			wantBids:   []Level{{10000, 5, 1}},
		},
		{
			name: "partial fill of resting: resting keeps the rest",
			orders: []Order{
				limit(1, 1, Sell, 10000, 10),
				limit(2, 2, Buy, 10000, 4),
			},
			wantTrades: []Trade{trade(10000, 4, 2, 1, 2, 1)},
			wantAsks:   []Level{{10000, 6, 1}},
		},
		{
			name: "trade happens at the resting price",
			orders: []Order{
				limit(1, 1, Sell, 10000, 10),
				limit(2, 2, Buy, 10500, 10), // willing to pay more, pays 10000
			},
			wantTrades: []Trade{trade(10000, 10, 2, 1, 2, 1)},
		},
		{
			name: "incoming sell matches the highest bid",
			orders: []Order{
				limit(1, 1, Buy, 9900, 10),
				limit(2, 2, Buy, 10000, 10),
				limit(3, 3, Sell, 9800, 10),
			},
			wantTrades: []Trade{trade(10000, 10, 2, 3, 2, 3)},
			wantBids:   []Level{{9900, 10, 1}},
		},
		{
			name: "multi-level sweep, leftover rests at limit price",
			orders: []Order{
				limit(1, 1, Sell, 10000, 5),
				limit(2, 2, Sell, 10010, 5),
				limit(3, 3, Sell, 10020, 5),
				limit(4, 9, Buy, 10010, 12),
			},
			wantTrades: []Trade{
				trade(10000, 5, 4, 1, 9, 1),
				trade(10010, 5, 4, 2, 9, 2),
			},
			wantBids: []Level{{10010, 2, 1}},
			wantAsks: []Level{{10020, 5, 1}},
		},
		{
			name: "FIFO: older order at same price fills first",
			orders: []Order{
				limit(1, 1, Sell, 10000, 5),
				limit(2, 2, Sell, 10000, 5),
				limit(3, 3, Buy, 10000, 7),
			},
			wantTrades: []Trade{
				trade(10000, 5, 3, 1, 3, 1),
				trade(10000, 2, 3, 2, 3, 2),
			},
			wantAsks: []Level{{10000, 3, 1}},
		},
		{
			name: "better price beats earlier time",
			orders: []Order{
				limit(1, 1, Sell, 10010, 5), // earlier but worse price
				limit(2, 2, Sell, 10000, 5), // later but better price
				limit(3, 3, Buy, 10010, 5),
			},
			wantTrades: []Trade{trade(10000, 5, 3, 2, 3, 2)},
			wantAsks:   []Level{{10010, 5, 1}},
		},
		{
			name: "levels are sorted best first on both sides",
			orders: []Order{
				limit(1, 1, Buy, 9900, 1),
				limit(2, 1, Buy, 9950, 1),
				limit(3, 1, Buy, 9950, 2),
				limit(4, 2, Sell, 10100, 1),
				limit(5, 2, Sell, 10050, 1),
			},
			wantBids: []Level{{9950, 3, 2}, {9900, 1, 1}},
			wantAsks: []Level{{10050, 1, 1}, {10100, 1, 1}},
		},
		{
			name:        "market order on empty book is cancelled",
			orders:      []Order{market(1, 1, Buy, 10500, 5)},
			wantCancels: []Cancel{{1, 1, Buy, 5, ReasonMarketLeftover}},
		},
		{
			name: "market order: fills what it can, leftover cancelled (never rests)",
			orders: []Order{
				limit(1, 1, Sell, 10000, 5),
				market(2, 2, Buy, 10500, 10),
			},
			wantTrades:  []Trade{trade(10000, 5, 2, 1, 2, 1)},
			wantCancels: []Cancel{{2, 2, Buy, 5, ReasonMarketLeftover}},
		},
		{
			name: "market order stops at its protection price",
			orders: []Order{
				limit(1, 1, Sell, 10000, 5),
				limit(2, 1, Sell, 11000, 5), // above protection price 10500
				market(3, 2, Buy, 10500, 10),
			},
			wantTrades:  []Trade{trade(10000, 5, 3, 1, 2, 1)},
			wantCancels: []Cancel{{3, 2, Buy, 5, ReasonMarketLeftover}},
			wantAsks:    []Level{{11000, 5, 1}},
		},
		{
			name: "market sell sweeps bids",
			orders: []Order{
				limit(1, 1, Buy, 10000, 3),
				limit(2, 2, Buy, 9990, 3),
				market(3, 3, Sell, 9500, 5),
			},
			wantTrades: []Trade{
				trade(10000, 3, 1, 3, 1, 3),
				trade(9990, 2, 2, 3, 2, 3),
			},
			wantBids: []Level{{9990, 1, 1}},
		},
		{
			name: "self-trade: incoming order is cancelled, resting stays",
			orders: []Order{
				limit(1, 7, Sell, 10000, 10),
				limit(2, 7, Buy, 10000, 10),
			},
			wantCancels: []Cancel{{2, 7, Buy, 10, ReasonSelfTrade}},
			wantAsks:    []Level{{10000, 10, 1}},
		},
		{
			name: "self-trade after a partial fill cancels only the rest",
			orders: []Order{
				limit(1, 2, Sell, 10000, 5),
				limit(2, 7, Sell, 10000, 5),
				limit(3, 7, Buy, 10000, 10),
			},
			wantTrades:  []Trade{trade(10000, 5, 3, 1, 7, 2)},
			wantCancels: []Cancel{{3, 7, Buy, 5, ReasonSelfTrade}},
			wantAsks:    []Level{{10000, 5, 1}},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			b := NewBook("TCS", 10000)
			var trades []Trade
			var cancels []Cancel

			for _, o := range tc.orders {
				res, err := b.Place(o)
				if err != nil {
					t.Fatalf("Place(%d): unexpected error: %v", o.ID, err)
				}
				trades = append(trades, res.Trades...)
				cancels = append(cancels, res.Cancels...)
				assertNotCrossed(t, b)
			}

			if !slices.Equal(trades, tc.wantTrades) {
				t.Errorf("trades\n got: %+v\nwant: %+v", trades, tc.wantTrades)
			}
			if !slices.Equal(cancels, tc.wantCancels) {
				t.Errorf("cancels\n got: %+v\nwant: %+v", cancels, tc.wantCancels)
			}
			snap := b.Snapshot(100)
			if !slices.Equal(snap.Bids, tc.wantBids) {
				t.Errorf("bids\n got: %+v\nwant: %+v", snap.Bids, tc.wantBids)
			}
			if !slices.Equal(snap.Asks, tc.wantAsks) {
				t.Errorf("asks\n got: %+v\nwant: %+v", snap.Asks, tc.wantAsks)
			}
		})
	}
}

func TestPlaceUpdatesLastPrice(t *testing.T) {
	b := NewBook("TCS", 10000)
	mustPlace(t, b, limit(1, 1, Sell, 10050, 5))
	mustPlace(t, b, limit(2, 2, Buy, 10100, 5))
	if got := b.LastPrice(); got != 10050 {
		t.Errorf("LastPrice = %d, want 10050", got)
	}
}

func TestPlaceRejectsBadOrders(t *testing.T) {
	tests := []struct {
		name  string
		order Order
		want  error
	}{
		{"zero quantity", limit(1, 1, Buy, 10000, 0), ErrInvalidOrder},
		{"negative quantity", limit(1, 1, Buy, 10000, -5), ErrInvalidOrder},
		{"zero price", limit(1, 1, Buy, 0, 5), ErrInvalidOrder},
		{"missing side", Order{ID: 1, UserID: 1, Type: Limit, PricePaise: 10000, Quantity: 5}, ErrInvalidOrder},
		{"missing type", Order{ID: 1, UserID: 1, Side: Buy, PricePaise: 10000, Quantity: 5}, ErrInvalidOrder},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			b := NewBook("TCS", 10000)
			if _, err := b.Place(tc.order); !errors.Is(err, tc.want) {
				t.Errorf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestPlaceRejectsDuplicateID(t *testing.T) {
	b := NewBook("TCS", 10000)
	mustPlace(t, b, limit(1, 1, Buy, 9900, 5))
	if _, err := b.Place(limit(1, 1, Buy, 9900, 5)); !errors.Is(err, ErrDuplicateOrder) {
		t.Errorf("err = %v, want ErrDuplicateOrder", err)
	}
}

func TestCancel(t *testing.T) {
	t.Run("cancel in the middle of a queue keeps FIFO for the others", func(t *testing.T) {
		b := NewBook("TCS", 10000)
		mustPlace(t, b, limit(1, 1, Buy, 10000, 5))
		mustPlace(t, b, limit(2, 2, Buy, 10000, 5))
		mustPlace(t, b, limit(3, 3, Buy, 10000, 5))

		c, err := b.Cancel(2)
		if err != nil {
			t.Fatalf("Cancel: %v", err)
		}
		want := Cancel{OrderID: 2, UserID: 2, Side: Buy, Remaining: 5, Reason: ReasonUser}
		if c != want {
			t.Errorf("cancel = %+v, want %+v", c, want)
		}

		res := mustPlace(t, b, limit(4, 9, Sell, 10000, 10))
		wantTrades := []Trade{trade(10000, 5, 1, 4, 1, 9), trade(10000, 5, 3, 4, 3, 9)}
		if !slices.Equal(res.Trades, wantTrades) {
			t.Errorf("trades\n got: %+v\nwant: %+v", res.Trades, wantTrades)
		}
	})

	t.Run("cancel a partly filled order returns only the remaining qty", func(t *testing.T) {
		b := NewBook("TCS", 10000)
		mustPlace(t, b, limit(1, 1, Sell, 10000, 10))
		mustPlace(t, b, limit(2, 2, Buy, 10000, 4))
		c, err := b.Cancel(1)
		if err != nil {
			t.Fatalf("Cancel: %v", err)
		}
		if c.Remaining != 6 {
			t.Errorf("Remaining = %d, want 6", c.Remaining)
		}
		if snap := b.Snapshot(10); len(snap.Asks) != 0 {
			t.Errorf("asks = %+v, want empty", snap.Asks)
		}
	})

	t.Run("cancel unknown id", func(t *testing.T) {
		b := NewBook("TCS", 10000)
		if _, err := b.Cancel(42); !errors.Is(err, ErrOrderNotFound) {
			t.Errorf("err = %v, want ErrOrderNotFound", err)
		}
	})

	t.Run("cancel twice: second time not found", func(t *testing.T) {
		b := NewBook("TCS", 10000)
		mustPlace(t, b, limit(1, 1, Buy, 10000, 5))
		if _, err := b.Cancel(1); err != nil {
			t.Fatalf("first cancel: %v", err)
		}
		if _, err := b.Cancel(1); !errors.Is(err, ErrOrderNotFound) {
			t.Errorf("err = %v, want ErrOrderNotFound", err)
		}
	})

	t.Run("cancel a fully filled order: not found", func(t *testing.T) {
		b := NewBook("TCS", 10000)
		mustPlace(t, b, limit(1, 1, Sell, 10000, 5))
		mustPlace(t, b, limit(2, 2, Buy, 10000, 5))
		if _, err := b.Cancel(1); !errors.Is(err, ErrOrderNotFound) {
			t.Errorf("err = %v, want ErrOrderNotFound", err)
		}
	})
}

func TestRestore(t *testing.T) {
	b := NewBook("TCS", 10000)
	// Order 1 was for 10 shares and 4 were already filled before the restart.
	if err := b.Restore(limit(1, 1, Buy, 9900, 10), 6); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if err := b.Restore(limit(2, 2, Buy, 9900, 5), 5); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	want := []Level{{9900, 11, 2}}
	if got := b.Snapshot(10).Bids; !slices.Equal(got, want) {
		t.Errorf("bids = %+v, want %+v", got, want)
	}
	if err := b.Restore(limit(3, 3, Buy, 9900, 5), 6); !errors.Is(err, ErrInvalidOrder) {
		t.Errorf("remaining > quantity: err = %v, want ErrInvalidOrder", err)
	}
}

func TestSnapshotDepth(t *testing.T) {
	b := NewBook("TCS", 10000)
	for i := int64(1); i <= 5; i++ {
		mustPlace(t, b, limit(i, 1, Buy, 10000-i*5, 1))
	}
	if got := len(b.Snapshot(3).Bids); got != 3 {
		t.Errorf("levels = %d, want 3", got)
	}
}

func TestProtectionPrice(t *testing.T) {
	tests := []struct {
		name            string
		side            Side
		last, tick, pct int64
		want            int64
	}{
		{"buy +5%", Buy, 10000, 5, 5, 10500},
		{"sell -5%", Sell, 10000, 5, 5, 9500},
		{"buy rounds down to tick", Buy, 10001, 5, 5, 10500}, // 10501.05 → 10500
		{"sell rounds up to tick", Sell, 10001, 5, 5, 9505},  // 9500.95 → 9505
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ProtectionPrice(tc.side, tc.last, tc.tick, tc.pct); got != tc.want {
				t.Errorf("got %d, want %d", got, tc.want)
			}
		})
	}
}

// TestRandomOrdersKeepInvariants places thousands of random orders and checks,
// after every order, that:
//  1. the book is never crossed (best bid < best ask), and
//  2. no quantity is created or lost:
//     placed qty = 2 × traded qty + cancelled qty + resting qty
//     (each trade uses up qty from TWO orders: one buy and one sell).
func TestRandomOrdersKeepInvariants(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2)) // fixed seed: same orders every run
	b := NewBook("TCS", 10000)
	var placed, traded, cancelled int64

	for id := int64(1); id <= 5000; id++ {
		o := randomOrder(rng, id)
		res := mustPlace(t, b, o)
		placed += o.Quantity
		for _, tr := range res.Trades {
			traded += tr.Quantity
		}
		for _, c := range res.Cancels {
			cancelled += c.Remaining
		}
		// Sometimes cancel a random earlier order (it may already be gone).
		if rng.IntN(10) == 0 {
			if c, err := b.Cancel(rng.Int64N(id) + 1); err == nil {
				cancelled += c.Remaining
			}
		}

		assertNotCrossed(t, b)
		if got := 2*traded + cancelled + restingQty(b); got != placed {
			t.Fatalf("after order %d: quantity not conserved: placed=%d, accounted=%d", id, placed, got)
		}
	}
}

// ---- test helpers ----

func mustPlace(t *testing.T, b *Book, o Order) Result {
	t.Helper()
	res, err := b.Place(o)
	if err != nil {
		t.Fatalf("Place(%d): %v", o.ID, err)
	}
	return res
}

func assertNotCrossed(t *testing.T, b *Book) {
	t.Helper()
	if len(b.bids.levels) == 0 || len(b.asks.levels) == 0 {
		return
	}
	bestBid, bestAsk := b.bids.levels[0].price, b.asks.levels[0].price
	if bestBid >= bestAsk {
		t.Fatalf("book is crossed: best bid %d >= best ask %d", bestBid, bestAsk)
	}
}

func restingQty(b *Book) int64 {
	var total int64
	for _, o := range b.orders {
		total += o.Remaining
	}
	return total
}

// randomOrder makes an order near ₹100 with 20 users, mostly limit orders.
func randomOrder(rng *rand.Rand, id int64) Order {
	side := Buy
	if rng.IntN(2) == 0 {
		side = Sell
	}
	o := Order{
		ID:         id,
		UserID:     rng.Int64N(20) + 1,
		Side:       side,
		Type:       Limit,
		PricePaise: 9500 + rng.Int64N(201)*5, // ₹95.00 .. ₹105.00 in 5-paise ticks
		Quantity:   rng.Int64N(100) + 1,
	}
	if rng.IntN(10) == 0 {
		o.Type = Market
		o.PricePaise = ProtectionPrice(side, 10000, 5, 5)
	}
	return o
}
