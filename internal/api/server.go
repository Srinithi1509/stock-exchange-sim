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

// RateLimiter decides if a user may place another order right now.
// *ratelimit.Limiter implements it.
type RateLimiter interface {
	Allow(ctx context.Context, userID int64) (bool, error)
}

type Options struct {
	StartingBalancePaise int64
	MarketProtectionPct  int64
	RateLimitPerSec      int64
	Limiter              RateLimiter                                // nil = no rate limit (tests)
	ReadyChecks          map[string]func(ctx context.Context) error // extra /readyz checks, e.g. "redis"
	LiveFeed             http.Handler                               // GET /ws WebSocket feed (nil = none)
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
	mux.HandleFunc("GET /api/v1/symbols/{symbol}/trades", s.marketTrades)
	mux.HandleFunc("GET /api/v1/orderbook/{symbol}", s.orderBook)
	if s.opts.LiveFeed != nil {
		mux.Handle("GET /ws", s.opts.LiveFeed)
	}

	// Logged-in users only
	mux.Handle("GET /api/v1/me", s.requireAuth(s.me))
	mux.Handle("POST /api/v1/orders", s.requireAuth(s.rateLimit(s.placeOrder)))
	mux.Handle("GET /api/v1/orders", s.requireAuth(s.listOrders))
	mux.Handle("DELETE /api/v1/orders/{id}", s.requireAuth(s.cancelOrder))
	mux.Handle("GET /api/v1/portfolio", s.requireAuth(s.portfolio))
	mux.Handle("GET /api/v1/trades", s.requireAuth(s.listTrades))

	return logRequests(mux)
}

// healthz: "is the process alive?"
func (s *Server) healthz(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// readyz: "can it do real work?" (database and every extra check reachable)
func (s *Server) readyz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.store.Ping(ctx); err != nil {
		writeError(w, http.StatusServiceUnavailable, "NOT_READY", "database unreachable")
		return
	}
	for name, check := range s.opts.ReadyChecks {
		if err := check(ctx); err != nil {
			writeError(w, http.StatusServiceUnavailable, "NOT_READY", name+" unreachable")
			return
		}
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
