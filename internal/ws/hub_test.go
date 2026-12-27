package ws

// These tests talk to the hub through its channels, without any network,
// so they are fast and give the same result every time.

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// runHub starts h and stops it when the test ends.
func runHub(t *testing.T, h *Hub) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	go h.Run(ctx)
	t.Cleanup(func() { cancel(); h.Wait() })
}

// newClient joins the hub like a browser would, but without a WebSocket.
func newClient(t *testing.T, h *Hub, symbols ...string) *client {
	t.Helper()
	c := &client{symbols: symbols, send: make(chan []byte, h.queueSize)}
	if !h.join(c) {
		t.Fatal("hub refused the client")
	}
	return c
}

// next returns the next message queued for c.
func next(t *testing.T, c *client) string {
	t.Helper()
	select {
	case data, ok := <-c.send:
		if !ok {
			t.Fatal("client was dropped")
		}
		return string(data)
	case <-time.After(2 * time.Second):
		t.Fatal("no message")
	}
	return ""
}

// waitDropped reads c's queue until the hub closes it, then returns the close code.
func waitDropped(t *testing.T, c *client) websocket.StatusCode {
	t.Helper()
	timeout := time.After(2 * time.Second)
	for {
		select {
		case _, ok := <-c.send:
			if !ok {
				return c.closeCode
			}
		case <-timeout:
			t.Fatal("client was not dropped")
		}
	}
}

func publish(h *Hub, symbol, data string) {
	h.publish(message{symbol: symbol, data: []byte(data)})
}

func publishBook(h *Hub, symbol, data string) {
	h.publish(message{symbol: symbol, data: []byte(data), isBook: true})
}

func TestHubSendsEachSymbolOnlyToItsFollowers(t *testing.T) {
	h := NewHub([]string{"TCS", "INFY"})
	runHub(t, h)
	tcs := newClient(t, h, "TCS")
	infy := newClient(t, h, "INFY")
	both := newClient(t, h, "TCS", "INFY")

	publish(h, "TCS", "t1")
	publish(h, "INFY", "i1")
	publish(h, "TCS", "t2")
	publish(h, "INFY", "i2")

	// The hub keeps the order, so an unwanted message would show up in between.
	if got := next(t, tcs) + next(t, tcs); got != "t1t2" {
		t.Errorf("TCS follower got %q, want t1t2", got)
	}
	if got := next(t, infy) + next(t, infy); got != "i1i2" {
		t.Errorf("INFY follower got %q, want i1i2", got)
	}
	if got := next(t, both) + next(t, both) + next(t, both) + next(t, both); got != "t1i1t2i2" {
		t.Errorf("follower of both got %q, want t1i1t2i2", got)
	}
}

func TestHubSendsLatestBookToNewFollower(t *testing.T) {
	h := NewHub([]string{"TCS"})
	runHub(t, h)
	watcher := newClient(t, h, "TCS")

	publishBook(h, "TCS", "book1")
	publish(h, "TCS", "trade1")
	publishBook(h, "TCS", "book2")
	for range 3 {
		next(t, watcher) // once the watcher has all three, the hub has handled them
	}

	late := newClient(t, h, "TCS")
	if got := next(t, late); got != "book2" {
		t.Errorf("new follower first got %q, want the latest book", got)
	}
	publish(h, "TCS", "trade2")
	if got := next(t, late); got != "trade2" {
		t.Errorf("then got %q, want trade2 (old trades are not replayed)", got)
	}
}

func TestHubDropsSlowClientAndKeepsFastOne(t *testing.T) {
	h := NewHub([]string{"TCS"})
	h.queueSize = 4
	runHub(t, h)
	slow := newClient(t, h, "TCS") // never reads
	fast := newClient(t, h, "TCS")

	for i := range 10 {
		want := fmt.Sprint(i)
		publish(h, "TCS", want)
		if got := next(t, fast); got != want { // the fast client reads every message
			t.Fatalf("fast client got %q, want %q", got, want)
		}
	}

	// The slow client's queue held 4 messages; the 5th did not fit.
	if code := waitDropped(t, slow); code != websocket.StatusPolicyViolation {
		t.Errorf("close code = %v, want %v", code, websocket.StatusPolicyViolation)
	}
}

func TestHubShutdownClosesEveryClient(t *testing.T) {
	h := NewHub([]string{"TCS"})
	ctx, cancel := context.WithCancel(context.Background())
	go h.Run(ctx)
	c := newClient(t, h, "TCS")

	cancel()
	if code := waitDropped(t, c); code != websocket.StatusGoingAway {
		t.Errorf("close code = %v, want %v", code, websocket.StatusGoingAway)
	}
	h.Wait()

	if h.join(&client{symbols: []string{"TCS"}, send: make(chan []byte, 1)}) {
		t.Error("join after shutdown returned true")
	}
	publish(h, "TCS", "late") // must return, not block forever
}
