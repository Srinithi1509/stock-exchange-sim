package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/Srinithi1509/stock-exchange-sim/internal/ws"
)

func TestMarketTrades(t *testing.T) {
	env := newTestEnv(t)

	var raw map[string]json.RawMessage
	if code := env.call(t, "GET", "/symbols/TCS/trades", "", nil, &raw); code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	if string(raw["trades"]) != "[]" {
		t.Errorf("trades = %s, want [] (not null)", raw["trades"])
	}

	tests := []struct {
		path   string
		status int
		code   string
	}{
		{"/symbols/NOPE/trades", http.StatusNotFound, "UNKNOWN_SYMBOL"},
		{"/symbols/TCS/trades?limit=0", http.StatusBadRequest, "INVALID_PAGINATION"},
		{"/symbols/TCS/trades?limit=201", http.StatusBadRequest, "INVALID_PAGINATION"},
	}
	for _, tc := range tests {
		var e errorResp
		if status := env.call(t, "GET", tc.path, "", nil, &e); status != tc.status || e.Error.Code != tc.code {
			t.Errorf("%s: status %d code %q, want %d %q", tc.path, status, e.Error.Code, tc.status, tc.code)
		}
	}
}

// GET /ws must work through our middleware. The WebSocket library takes
// over ("hijacks") the TCP connection, so it must be able to reach the real
// ResponseWriter behind logRequests' statusRecorder.
func TestLiveFeedWorksThroughMiddleware(t *testing.T) {
	hub := ws.NewHub([]string{"TCS"})
	ctx, cancel := context.WithCancel(context.Background())
	go hub.Run(ctx)
	defer func() { cancel(); hub.Wait() }()

	// The /ws route needs no database or engine, so nil is fine here.
	srv := httptest.NewServer(New(nil, nil, nil, nil, Options{LiveFeed: hub}).Handler())
	defer srv.Close()

	dialCtx, cancelDial := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelDial()
	conn, _, err := websocket.Dial(dialCtx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/ws?symbols=TCS", nil)
	if err != nil {
		t.Fatalf("WebSocket through the API handler: %v", err)
	}
	conn.CloseNow()
}
