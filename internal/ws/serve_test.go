package ws

// These tests use real WebSocket connections over a real HTTP test server.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/nats-io/nats.go"

	"github.com/Srinithi1509/stock-exchange-sim/internal/events"
)

// startServer runs h behind a test HTTP server and returns the server.
func startServer(t *testing.T, h *Hub) *httptest.Server {
	t.Helper()
	runHub(t, h)
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv
}

// dial connects to the feed like a browser does.
func dial(t *testing.T, srv *httptest.Server, query string) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	url := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws" + query
	conn, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.CloseNow() })
	return conn
}

// read returns the next message, failing the test after 5 seconds.
func read(t *testing.T, conn *websocket.Conn) []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	return data
}

// The Phase 4 acceptance test, in Go: two browser tabs see the same trade.
func TestTwoBrowsersSeeTheSameTrade(t *testing.T) {
	nc, err := nats.Connect(nats.DefaultURL, nats.Timeout(time.Second))
	if err != nil {
		t.Skipf("NATS not available (start it with: docker compose up -d): %v", err)
	}
	t.Cleanup(nc.Close)
	names := events.Names{SubjectPrefix: fmt.Sprint("test", time.Now().UnixNano())}

	h := NewHub([]string{"TCS"})
	if err := h.SubscribeNATS(nc, names); err != nil {
		t.Fatal(err)
	}
	srv := startServer(t, h)

	// First a book update. Each tab's first message is this book, which also
	// proves the hub has registered the tab before we send the trade.
	book := `{"type":"BOOK_UPDATE","symbol":"TCS","last_price_paise":350000,"bids":[],"asks":[]}`
	if err := nc.Publish(names.BookSubject("TCS"), []byte(book)); err != nil {
		t.Fatal(err)
	}
	tabs := []*websocket.Conn{dial(t, srv, "?symbols=TCS"), dial(t, srv, "?symbols=TCS")}
	for i, tab := range tabs {
		if got := string(read(t, tab)); got != book {
			t.Fatalf("tab %d: first message %s, want the book", i+1, got)
		}
	}

	// A trade, exactly as the exchange publishes it (with private user IDs).
	trade, _ := json.Marshal(events.Event{
		EventID: "evt_1", Type: "TRADE", Sequence: 1, Symbol: "TCS", Timestamp: time.Now().UTC(),
		PricePaise: 350000, Quantity: 10, BuyOrderID: 2, SellOrderID: 1, BuyerID: 42, SellerID: 17,
	})
	if err := nc.Publish(names.TradeSubject("TCS"), trade); err != nil {
		t.Fatal(err)
	}
	for i, tab := range tabs {
		raw := read(t, tab)
		var got publicTrade
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		if got.Type != "TRADE" || got.Symbol != "TCS" || got.PricePaise != 350000 || got.Quantity != 10 ||
			got.BuyOrderID != 2 || got.SellOrderID != 1 || got.Timestamp.IsZero() {
			t.Errorf("tab %d: trade = %+v", i+1, got)
		}
		if bytes.Contains(raw, []byte("buyer_id")) || bytes.Contains(raw, []byte("seller_id")) {
			t.Errorf("tab %d: trade shows user IDs: %s", i+1, raw)
		}
	}
}

func TestBadSymbolsAreRejected(t *testing.T) {
	srv := startServer(t, NewHub([]string{"TCS"}))
	for _, query := range []string{"", "?symbols=", "?symbols=NOPE", "?symbols=TCS,NOPE"} {
		resp, err := http.Get(srv.URL + "/ws" + query)
		if err != nil {
			t.Fatal(err)
		}
		var body struct{ Error struct{ Code string } }
		_ = json.NewDecoder(resp.Body).Decode(&body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest || body.Error.Code != "INVALID_SYMBOLS" {
			t.Errorf("%q: status %d code %q, want 400 INVALID_SYMBOLS", query, resp.StatusCode, body.Error.Code)
		}
	}
}

// A browser that stops reading must be cut off, and must never slow down
// the other browsers.
func TestSlowBrowserIsDroppedAndOthersKeepUp(t *testing.T) {
	h := NewHub([]string{"TCS"})
	h.queueSize = 16
	h.writeTimeout = time.Minute // so here only a full queue can drop the slow browser
	srv := startServer(t, h)

	publishBook(h, "TCS", "book") // each browser's first message: proves it has joined
	slow := dial(t, srv, "?symbols=TCS")
	fast := dial(t, srv, "?symbols=TCS")
	for _, conn := range []*websocket.Conn{slow, fast} {
		conn.SetReadLimit(1 << 20) // our test messages are bigger than the 32 KB default
		read(t, conn)
	}

	// 200 messages of 256 KB (50 MB in total): far more than the operating
	// system's network buffers can hold for the slow browser, which reads nothing.
	big := bytes.Repeat([]byte("x"), 256<<10)
	const n = 200
	for i := range n {
		h.publish(message{symbol: "TCS", data: big})
		if got := read(t, fast); len(got) != len(big) { // the fast browser gets every message
			t.Fatalf("message %d: fast browser got %d bytes", i, len(got))
		}
	}

	// Now the slow browser reads: what was buffered, then the hub's
	// "too slow" close, and never all n messages.
	received := 0
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_, _, err := slow.Read(ctx)
		cancel()
		if err != nil {
			if code := websocket.CloseStatus(err); code != websocket.StatusPolicyViolation {
				t.Errorf("slow browser closed with %v (%v), want %v", code, err, websocket.StatusPolicyViolation)
			}
			break
		}
		received++
	}
	if received >= n {
		t.Errorf("slow browser received all %d messages; it should have been dropped", n)
	}
	t.Logf("slow browser received %d of %d messages before it was dropped", received, n)
}

func TestShutdownTellsBrowsersGoingAway(t *testing.T) {
	h := NewHub([]string{"TCS"})
	ctx, cancel := context.WithCancel(context.Background())
	go h.Run(ctx)
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	publishBook(h, "TCS", "book")
	conn := dial(t, srv, "?symbols=TCS")
	read(t, conn) // joined

	cancel()
	readCtx, cancelRead := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelRead()
	if _, _, err := conn.Read(readCtx); websocket.CloseStatus(err) != websocket.StatusGoingAway {
		t.Errorf("read error %v, want close status %v", err, websocket.StatusGoingAway)
	}

	waited := make(chan struct{})
	go func() { h.Wait(); close(waited) }()
	select {
	case <-waited:
	case <-time.After(5 * time.Second):
		t.Fatal("hub.Wait did not return after shutdown")
	}
}
