// Package ws is the live market feed. A browser opens a WebSocket to
// /ws?symbols=TCS,INFY and then receives, for those symbols:
//
//   - BOOK_UPDATE: the top of the order book (the latest one at once, then every change)
//   - TRADE:       every trade, the moment it happens
//
// How a message travels:
//
//	NATS ──SubscribeNATS──▶ broadcast channel ──▶ hub goroutine ──▶ one queue per browser ──▶ writer goroutine ──▶ browser
//
// Only the hub goroutine touches the list of browsers, so it needs no mutex
// (the same idea as "one goroutine owns one order book" in the engine).
package ws

import (
	"context"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// Hub keeps track of connected browsers and sends each message to the
// browsers that follow its symbol.
type Hub struct {
	symbols    map[string]bool // symbols a browser may ask for
	register   chan *client
	unregister chan *client
	broadcast  chan message
	done       chan struct{}  // closed when Run returns
	conns      sync.WaitGroup // open connections (running ServeHTTP calls)

	// Tests change these before the hub starts.
	queueSize    int           // messages that may wait for one browser
	writeTimeout time.Duration // max time to send one message to a browser
}

// client is one connected browser.
type client struct {
	symbols []string
	send    chan []byte // the hub puts messages in; the browser's writer takes them out

	// Why the hub closed send. The hub sets these just BEFORE close(send),
	// so the writer may safely read them after it sees the channel closed.
	closeCode   websocket.StatusCode
	closeReason string
}

// message is one JSON message for the browsers that follow symbol.
type message struct {
	symbol string
	data   []byte
	isBook bool // book updates are also kept, for browsers that connect later
}

func NewHub(symbols []string) *Hub {
	allowed := make(map[string]bool, len(symbols))
	for _, s := range symbols {
		allowed[s] = true
	}
	return &Hub{
		symbols:      allowed,
		register:     make(chan *client),
		unregister:   make(chan *client),
		broadcast:    make(chan message, 1024),
		done:         make(chan struct{}),
		queueSize:    256,
		writeTimeout: 5 * time.Second,
	}
}

// Run is the hub goroutine. It returns when ctx is cancelled, after telling
// every browser that the server is going away.
func (h *Hub) Run(ctx context.Context) {
	defer close(h.done)

	clients := make(map[*client]bool)
	followers := make(map[string]map[*client]bool) // symbol → browsers that follow it
	books := make(map[string][]byte)               // symbol → latest book update

	// drop forgets a browser and closes its queue. Its writer goroutine
	// sees the closed queue and closes the WebSocket with code/reason.
	drop := func(c *client, code websocket.StatusCode, reason string) {
		delete(clients, c)
		for _, s := range c.symbols {
			delete(followers[s], c)
		}
		c.closeCode, c.closeReason = code, reason
		close(c.send)
	}

	// deliver queues data for c WITHOUT waiting. If c's queue is full, that
	// browser is not keeping up, so we drop it. Waiting for it instead
	// would freeze the feed for everybody else.
	deliver := func(c *client, data []byte) {
		if !clients[c] {
			return // already dropped
		}
		select {
		case c.send <- data:
		default:
			drop(c, websocket.StatusPolicyViolation, "too slow")
		}
	}

	for {
		select {
		case c := <-h.register:
			clients[c] = true
			for _, s := range c.symbols {
				if followers[s] == nil {
					followers[s] = make(map[*client]bool)
				}
				followers[s][c] = true
			}
			for _, s := range c.symbols { // a new browser starts with the current books
				if book, ok := books[s]; ok {
					deliver(c, book)
				}
			}

		case c := <-h.unregister:
			if clients[c] { // the browser left by itself (not dropped by us)
				drop(c, websocket.StatusNormalClosure, "")
			}

		case m := <-h.broadcast:
			if m.isBook {
				books[m.symbol] = m.data
			}
			for c := range followers[m.symbol] {
				deliver(c, m.data)
			}

		case <-ctx.Done():
			for c := range clients {
				drop(c, websocket.StatusGoingAway, "server shutting down")
			}
			return
		}
	}
}

// Wait blocks until Run has returned and every connection has closed.
func (h *Hub) Wait() {
	<-h.done
	h.conns.Wait()
}

// join adds a browser. It returns false if the hub has stopped.
func (h *Hub) join(c *client) bool {
	select {
	case h.register <- c:
		return true
	case <-h.done:
		return false
	}
}

// leave removes a browser (if the hub has not dropped it already).
func (h *Hub) leave(c *client) {
	select {
	case h.unregister <- c:
	case <-h.done:
	}
}

// publish hands a message to the hub. It waits while the hub is busy
// (broadcast buffer full), but never after the hub has stopped.
func (h *Hub) publish(m message) {
	select {
	case h.broadcast <- m:
	case <-h.done:
	}
}
