package engine

import (
	"context"
	"errors"
	"math/rand/v2"
	"sync"
	"testing"
	"time"
)

// eventLog collects events. onEvent is called from many symbol goroutines,
// so the slice is protected by a mutex.
type eventLog struct {
	mu     sync.Mutex
	events []Event
}

func (l *eventLog) add(e Event) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, e)
}

func (l *eventLog) all() []Event {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]Event(nil), l.events...) // return a copy
}

var testSymbols = []SymbolConfig{
	{Symbol: "TCS", LastPricePaise: 10000},
	{Symbol: "INFY", LastPricePaise: 20000},
}

// startEngine starts an engine and stops it when the test ends.
func startEngine(t *testing.T, log *eventLog) *Engine {
	t.Helper()
	e := New(testSymbols, Config{}, log.add)
	ctx, cancel := context.WithCancel(context.Background())
	e.Start(ctx)
	t.Cleanup(func() {
		cancel()
		e.Wait()
	})
	return e
}

func TestEnginePlaceProducesTradeEvent(t *testing.T) {
	log := &eventLog{}
	e := startEngine(t, log)
	ctx := context.Background()

	if err := e.Place(ctx, "TCS", limit(1, 1, Sell, 10000, 10)); err != nil {
		t.Fatal(err)
	}
	if err := e.Place(ctx, "TCS", limit(2, 2, Buy, 10000, 10)); err != nil {
		t.Fatal(err)
	}
	// The channel is FIFO, so when the snapshot answers, both places are done.
	snap, err := e.Snapshot(ctx, "TCS", 5)
	if err != nil {
		t.Fatal(err)
	}
	if snap.LastPricePaise != 10000 || len(snap.Bids) != 0 || len(snap.Asks) != 0 {
		t.Errorf("unexpected snapshot: %+v", snap)
	}

	events := log.all()
	if len(events) != 1 {
		t.Fatalf("got %d events, want 1: %+v", len(events), events)
	}
	ev := events[0]
	if ev.Type != EventTrade || ev.Symbol != "TCS" || ev.Sequence != 1 {
		t.Errorf("unexpected event: %+v", ev)
	}
	if want := trade(10000, 10, 2, 1, 2, 1); *ev.Trade != want {
		t.Errorf("trade = %+v, want %+v", *ev.Trade, want)
	}
}

func TestEngineCancel(t *testing.T) {
	log := &eventLog{}
	e := startEngine(t, log)
	ctx := context.Background()

	if err := e.Place(ctx, "INFY", limit(1, 1, Buy, 19900, 5)); err != nil {
		t.Fatal(err)
	}
	c, err := e.Cancel(ctx, "INFY", 1)
	if err != nil {
		t.Fatalf("first cancel: %v", err)
	}
	if c.OrderID != 1 || c.Remaining != 5 {
		t.Errorf("cancel = %+v, want order 1 with 5 remaining", c)
	}
	if _, err := e.Cancel(ctx, "INFY", 1); !errors.Is(err, ErrOrderNotFound) {
		t.Errorf("second cancel: err = %v, want ErrOrderNotFound", err)
	}

	events := log.all()
	if len(events) != 1 || events[0].Type != EventOrderCancelled || events[0].Cancel.Reason != ReasonUser {
		t.Errorf("unexpected events: %+v", events)
	}
}

func TestEngineErrors(t *testing.T) {
	e := startEngine(t, &eventLog{})
	ctx := context.Background()

	if err := e.Place(ctx, "NOPE", limit(1, 1, Buy, 100, 1)); !errors.Is(err, ErrUnknownSymbol) {
		t.Errorf("unknown symbol: err = %v", err)
	}
	if err := e.Place(ctx, "TCS", limit(1, 1, Buy, 100, 0)); !errors.Is(err, ErrInvalidOrder) {
		t.Errorf("zero qty: err = %v", err)
	}
	if _, err := e.Snapshot(ctx, "NOPE", 5); !errors.Is(err, ErrUnknownSymbol) {
		t.Errorf("snapshot unknown symbol: err = %v", err)
	}
}

// TestEngineBusy: with the goroutines NOT started, nobody reads the channel.
// After the buffer fills up, Place must give up with ErrEngineBusy.
func TestEngineBusy(t *testing.T) {
	e := New(testSymbols, Config{BufferSize: 1, SendTimeout: 10 * time.Millisecond}, func(Event) {})
	ctx := context.Background()

	if err := e.Place(ctx, "TCS", limit(1, 1, Buy, 9900, 1)); err != nil {
		t.Fatalf("first place should fit in the buffer: %v", err)
	}
	if err := e.Place(ctx, "TCS", limit(2, 1, Buy, 9900, 1)); !errors.Is(err, ErrEngineBusy) {
		t.Errorf("err = %v, want ErrEngineBusy", err)
	}
}

// TestEngineShutdownDrainsQueue: orders already queued are handled before
// the goroutine stops.
func TestEngineShutdownDrainsQueue(t *testing.T) {
	e := New(testSymbols, Config{}, func(Event) {})
	ctx, cancel := context.WithCancel(context.Background())

	// Queue orders BEFORE starting, then start and stop right away.
	for id := int64(1); id <= 100; id++ {
		if err := e.Place(ctx, "TCS", limit(id, 1, Buy, 9900, 1)); err != nil {
			t.Fatal(err)
		}
	}
	e.Start(ctx)
	cancel()
	e.Wait()

	// Safe to read the book now: Wait() means the goroutine has finished.
	if got := len(e.workers["TCS"].book.orders); got != 100 {
		t.Errorf("resting orders = %d, want 100", got)
	}
}

// TestEngineConcurrentClients: many goroutines place orders on two symbols at
// once. Run with -race. Afterwards we check, per symbol:
//   - sequence numbers are exactly 1, 2, 3, ... with no gaps
//   - placed qty = 2 × traded + cancelled + resting (nothing lost)
func TestEngineConcurrentClients(t *testing.T) {
	log := &eventLog{}
	e := startEngine(t, log)
	ctx := context.Background()

	const clients, perClient = 8, 500
	var mu sync.Mutex
	placed := map[string]int64{}

	var wg sync.WaitGroup
	for c := range clients {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rng := rand.New(rand.NewPCG(uint64(c), 99))
			for i := range perClient {
				symbol := testSymbols[rng.IntN(len(testSymbols))].Symbol
				o := randomOrder(rng, int64(c*perClient+i+1)) // unique IDs
				if err := e.Place(ctx, symbol, o); err != nil {
					t.Errorf("Place: %v", err)
					return
				}
				mu.Lock()
				placed[symbol] += o.Quantity
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	for _, s := range testSymbols {
		// A snapshot queues behind every earlier order for this symbol, so
		// once it answers, all events for this symbol have been emitted.
		snap, err := e.Snapshot(ctx, s.Symbol, 1_000_000)
		if err != nil {
			t.Fatal(err)
		}
		var resting int64
		for _, lvl := range append(snap.Bids, snap.Asks...) {
			resting += lvl.Quantity
		}

		var traded, cancelled, wantSeq int64
		for _, ev := range log.all() {
			if ev.Symbol != s.Symbol {
				continue
			}
			wantSeq++
			if ev.Sequence != wantSeq {
				t.Fatalf("%s: sequence %d, want %d", s.Symbol, ev.Sequence, wantSeq)
			}
			if ev.Trade != nil {
				traded += ev.Trade.Quantity
			}
			if ev.Cancel != nil {
				cancelled += ev.Cancel.Remaining
			}
		}

		if got := 2*traded + cancelled + resting; got != placed[s.Symbol] {
			t.Errorf("%s: placed %d, accounted %d", s.Symbol, placed[s.Symbol], got)
		}
	}
}
