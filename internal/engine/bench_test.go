package engine

import (
	"context"
	"math/rand/v2"
	"testing"
)

// Run with:  go test -bench . -benchmem ./internal/engine/
//
// b.N is chosen by Go: it grows until the benchmark runs long enough to
// measure. We only time the loop, not the setup (b.ResetTimer).

// randomOrders pre-builds n orders so building them is not part of the timing.
func randomOrders(n int) []Order {
	rng := rand.New(rand.NewPCG(7, 7))
	orders := make([]Order, n)
	for i := range orders {
		orders[i] = randomOrder(rng, 0) // IDs are set in the loop
	}
	return orders
}

// BenchmarkBookPlaceRandom: a realistic mix of limit and market orders,
// buys and sells, on one book (no goroutines, no channels).
func BenchmarkBookPlaceRandom(b *testing.B) {
	orders := randomOrders(100_000)
	book := NewBook("TCS", 10000)
	b.ReportAllocs()
	b.ResetTimer()

	for i := range b.N {
		o := orders[i%len(orders)]
		o.ID = int64(i + 1)
		if _, err := book.Place(o); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "orders/s")
}

// BenchmarkBookMatch: each iteration rests one sell, then a buy matches it
// fully. Measures the cost of one complete match.
func BenchmarkBookMatch(b *testing.B) {
	book := NewBook("TCS", 10000)
	// Some depth on both sides so the book is not trivially empty.
	for i := int64(1); i <= 100; i++ {
		_, _ = book.Place(limit(-i, 1, Buy, 9000-i*5, 10))
		_, _ = book.Place(limit(-1000-i, 1, Sell, 11000+i*5, 10))
	}
	b.ReportAllocs()
	b.ResetTimer()

	for i := range b.N {
		id := int64(i+1) * 2
		_, _ = book.Place(limit(id, 2, Sell, 10000, 10))
		res, _ := book.Place(limit(id+1, 3, Buy, 10000, 10))
		if len(res.Trades) != 1 {
			b.Fatalf("expected 1 trade, got %d", len(res.Trades))
		}
	}
}

// BenchmarkEngineThroughput: orders go through the full path
// Place -> channel -> symbol goroutine -> book -> event callback.
func BenchmarkEngineThroughput(b *testing.B) {
	orders := randomOrders(100_000)
	e := New([]SymbolConfig{{Symbol: "TCS", LastPricePaise: 10000}}, Config{}, func(Event) {})
	ctx, cancel := context.WithCancel(context.Background())
	e.Start(ctx)
	defer func() { cancel(); e.Wait() }()
	b.ReportAllocs()
	b.ResetTimer()

	for i := range b.N {
		o := orders[i%len(orders)]
		o.ID = int64(i + 1)
		if err := e.Place(ctx, "TCS", o); err != nil {
			b.Fatal(err)
		}
	}
	// Wait until the goroutine has processed everything we sent.
	if _, err := e.Snapshot(ctx, "TCS", 1); err != nil {
		b.Fatal(err)
	}
	b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "orders/s")
}
