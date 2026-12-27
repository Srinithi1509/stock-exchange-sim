// Package api is the HTTP layer: it reads JSON requests, checks them,
// calls the store (database) and the engine, and writes JSON responses.
package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/Srinithi1509/stock-exchange-sim/internal/auth"
	"github.com/Srinithi1509/stock-exchange-sim/internal/engine"
	"github.com/Srinithi1509/stock-exchange-sim/internal/store"
)

type Options struct {
	StartingBalancePaise int64
	MarketProtectionPct  int64
}

type Server struct {
	store   *store.Store
	engine  *engine.Engine
	tokens  *auth.Tokens
	symbols []store.Symbol          // in display order
	bySym   map[string]store.Symbol // for fast lookup by name
	opts    Options
}

func New(st *store.Store, eng *engine.Engine, tokens *auth.Tokens, symbols []store.Symbol, opts Options) *Server {
	bySym := make(map[string]store.Symbol, len(symbols))
	for _, s := range symbols {
		bySym[s.Symbol] = s
	}
	return &Server{store: st, engine: eng, tokens: tokens, symbols: symbols, bySym: bySym, opts: opts}
}

// Handler returns all routes. Go 1.22+ patterns include the HTTP method,
// and {id} is read in the handler with r.PathValue("id").
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// Public
	mux.HandleFunc("GET /healthz", s.healthz)
	mux.HandleFunc("GET /readyz", s.readyz)
	mux.HandleFunc("POST /api/v1/auth/signup", s.signup)
	mux.HandleFunc("POST /api/v1/auth/login", s.login)
	mux.HandleFunc("GET /api/v1/symbols", s.listSymbols)
	mux.HandleFunc("GET /api/v1/orderbook/{symbol}", s.orderBook)

	// Logged-in users only
	mux.Handle("GET /api/v1/me", s.requireAuth(s.me))
	mux.Handle("POST /api/v1/orders", s.requireAuth(s.placeOrder))
	mux.Handle("GET /api/v1/orders", s.requireAuth(s.listOrders))
	mux.Handle("DELETE /api/v1/orders/{id}", s.requireAuth(s.cancelOrder))
	mux.Handle("GET /api/v1/portfolio", s.requireAuth(s.portfolio))

	return logRequests(mux)
}

// healthz: "is the process alive?"
func (s *Server) healthz(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// readyz: "can it do real work?" (database reachable)
func (s *Server) readyz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.store.Ping(ctx); err != nil {
		writeError(w, http.StatusServiceUnavailable, "NOT_READY", "database unreachable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

// engineError maps engine errors to HTTP responses.
func engineError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, engine.ErrEngineBusy) {
		writeError(w, http.StatusServiceUnavailable, "ENGINE_BUSY", "engine is overloaded, try again")
		return
	}
	serverError(w, r, err)
}
