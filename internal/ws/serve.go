package ws

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/coder/websocket"
)

// ServeHTTP handles GET /ws?symbols=TCS,INFY. It turns the request into a
// WebSocket and streams messages to the browser until the browser
// disconnects, falls behind, or the server shuts down.
func (h *Hub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.conns.Add(1)
	defer h.conns.Done()

	symbols, err := h.parseSymbols(r.URL.Query().Get("symbols"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_SYMBOLS", err.Error())
		return
	}

	// Accept answers the browser's "Upgrade: websocket" request. From now
	// on this TCP connection speaks WebSocket instead of HTTP. By default
	// Accept also refuses pages from other websites (it checks the Origin
	// header), so a random site cannot open our feed in your browser.
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return // Accept has already sent an HTTP error
	}
	defer conn.CloseNow() // safety net; does nothing if we closed properly below

	c := &client{symbols: symbols, send: make(chan []byte, h.queueSize)}
	if !h.join(c) {
		conn.Close(websocket.StatusGoingAway, "server shutting down")
		return
	}
	defer h.leave(c)

	// The browser never sends us messages. CloseRead reads in the
	// background anyway: it answers pings and cancels ctx when the browser
	// goes away (tab closed, network lost).
	ctx := conn.CloseRead(r.Context())

	for {
		select {
		case data, ok := <-c.send:
			if !ok { // the hub dropped us: too slow, or shutting down
				conn.Close(c.closeCode, c.closeReason)
				return
			}
			if err := h.write(ctx, conn, data); err != nil {
				return // browser gone, or its network is stuck
			}
		case <-ctx.Done():
			return // browser disconnected
		}
	}
}

// write sends one message, giving up after writeTimeout, so a browser whose
// network is stuck cannot hold this goroutine forever.
func (h *Hub) write(ctx context.Context, conn *websocket.Conn, data []byte) error {
	ctx, cancel := context.WithTimeout(ctx, h.writeTimeout)
	defer cancel()
	return conn.Write(ctx, websocket.MessageText, data)
}

// parseSymbols reads "TCS,INFY" and checks that every symbol exists.
func (h *Hub) parseSymbols(raw string) ([]string, error) {
	var out []string
	seen := make(map[string]bool)
	for _, s := range strings.Split(raw, ",") {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		if !h.symbols[s] {
			return nil, fmt.Errorf("unknown symbol %q", s)
		}
		seen[s] = true
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil, errors.New("choose symbols, e.g. /ws?symbols=TCS,INFY")
	}
	return out, nil
}

// writeError sends the same JSON error format as the REST API.
func writeError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]string{"code": code, "message": message},
	})
}
