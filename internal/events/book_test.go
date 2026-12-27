package events

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/Srinithi1509/stock-exchange-sim/internal/engine"
)

// connectNATS connects to the local NATS, or skips the test if it is not running.
func connectNATS(t *testing.T) *nats.Conn {
	t.Helper()
	nc, err := nats.Connect(nats.DefaultURL, nats.Timeout(time.Second))
	if err != nil {
		t.Skipf("NATS not available (start it with: docker compose up -d): %v", err)
	}
	t.Cleanup(nc.Close)
	return nc
}

// uniqueNames keeps each test away from the real EXCHANGE stream and from other tests.
func uniqueNames() Names {
	suffix := fmt.Sprint(time.Now().UnixNano())
	return Names{Stream: "TEST_" + suffix, SubjectPrefix: "test" + suffix, Consumer: "c"}
}

// fakeBooks is a Snapshotter whose books the test can change.
type fakeBooks struct {
	mu    sync.Mutex
	books map[string]engine.Snapshot
}

func (f *fakeBooks) Snapshot(_ context.Context, symbol string, _ int) (engine.Snapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.books[symbol], nil
}

func (f *fakeBooks) set(symbol string, s engine.Snapshot) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.books[symbol] = s
}

func TestBookPublisherSendsOnlyChanges(t *testing.T) {
	nc := connectNATS(t)
	names := uniqueNames()
	sub, err := nc.SubscribeSync(names.BookSubject("*"))
	if err != nil {
		t.Fatal(err)
	}

	books := &fakeBooks{books: map[string]engine.Snapshot{
		"TCS": {LastPricePaise: 350000, Bids: []engine.Level{{PricePaise: 349995, Quantity: 10, Orders: 1}}},
	}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		RunBookPublisher(ctx, nc, names, books, []string{"TCS"}, 10*time.Millisecond)
	}()
	defer func() { cancel(); <-done }()

	next := func() BookUpdate {
		t.Helper()
		msg, err := sub.NextMsg(2 * time.Second)
		if err != nil {
			t.Fatalf("no book update: %v", err)
		}
		var b BookUpdate
		if err := json.Unmarshal(msg.Data, &b); err != nil {
			t.Fatal(err)
		}
		return b
	}

	first := next()
	if first.Type != "BOOK_UPDATE" || first.Symbol != "TCS" || first.LastPricePaise != 350000 ||
		len(first.Bids) != 1 || first.Bids[0].Quantity != 10 {
		t.Errorf("first update = %+v", first)
	}

	// The book did not change: 10 more ticks pass and nothing is sent.
	if msg, err := sub.NextMsg(100 * time.Millisecond); err == nil {
		t.Errorf("unchanged book was sent again: %s", msg.Data)
	}

	// The book changed: it is sent again.
	books.set("TCS", engine.Snapshot{LastPricePaise: 349995})
	second := next()
	if second.LastPricePaise != 349995 || len(second.Bids) != 0 {
		t.Errorf("second update = %+v", second)
	}
}

// Book updates go to core NATS only. The stream must not store them,
// otherwise the ledger would receive them and the disk would fill up.
func TestStreamStoresTradesButNotBooks(t *testing.T) {
	nc := connectNATS(t)
	js, err := jetstream.New(nc)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	names := uniqueNames()
	stream, err := SetupStream(ctx, js, names)
	if err != nil {
		t.Fatal(err)
	}
	defer js.DeleteStream(ctx, names.Stream)

	if err := nc.Publish(names.BookSubject("TCS"), []byte(`{"type":"BOOK_UPDATE"}`)); err != nil {
		t.Fatal(err)
	}
	// A trade on the same connection, AFTER the book update. When its ack
	// comes back, NATS has already handled the book update too.
	if _, err := js.Publish(ctx, names.TradeSubject("TCS"), []byte(`{"type":"TRADE"}`)); err != nil {
		t.Fatal(err)
	}

	info, err := stream.Info(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if info.State.Msgs != 1 {
		t.Errorf("stream has %d messages, want 1 (the trade only)", info.State.Msgs)
	}
}
