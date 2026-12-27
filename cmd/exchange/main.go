// Command exchange runs the HTTP API and the matching engine in one process.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/redis/go-redis/v9"

	"github.com/Srinithi1509/stock-exchange-sim/internal/api"
	"github.com/Srinithi1509/stock-exchange-sim/internal/auth"
	"github.com/Srinithi1509/stock-exchange-sim/internal/config"
	"github.com/Srinithi1509/stock-exchange-sim/internal/engine"
	"github.com/Srinithi1509/stock-exchange-sim/internal/events"
	"github.com/Srinithi1509/stock-exchange-sim/internal/ratelimit"
	"github.com/Srinithi1509/stock-exchange-sim/internal/store"
	"github.com/Srinithi1509/stock-exchange-sim/internal/ws"
)

func main() {
	// Structured JSON logs: one JSON object per line, easy to search later.
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))

	if err := run(); err != nil {
		slog.Error("exchange stopped with error", "err", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	if err := cfg.RequireJWTSecret(); err != nil {
		return fmt.Errorf("config: %w", err)
	}

	// ctx is cancelled when you press Ctrl+C (SIGINT) or Docker stops us (SIGTERM).
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// 1. Database: create/upgrade tables, then open a connection pool.
	if err := store.Migrate(cfg.DatabaseURL); err != nil {
		return err
	}
	st, err := store.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer st.Close()

	symbols, err := st.Symbols(ctx)
	if err != nil {
		return err
	}
	lastPrices, err := st.LastTradePrices(ctx)
	if err != nil {
		return err
	}

	// 2. NATS JetStream: where trade/cancel events go (the ledger reads them).
	nc, err := nats.Connect(cfg.NATSURL,
		nats.Name("exchange"),
		nats.RetryOnFailedConnect(true), // keep trying if NATS is not up yet
		nats.MaxReconnects(-1),
	)
	if err != nil {
		return fmt.Errorf("connect nats: %w", err)
	}
	defer nc.Close()
	js, err := jetstream.New(nc)
	if err != nil {
		return fmt.Errorf("jetstream: %w", err)
	}
	if _, err := events.SetupStream(ctx, js, events.Default); err != nil {
		return fmt.Errorf("setup stream: %w", err)
	}
	publisher := events.NewPublisher(js, events.Default, 10_000)
	publishCtx, stopPublishing := context.WithCancel(context.Background())
	defer stopPublishing()
	go publisher.Run(publishCtx)

	// 3. Redis: per-user rate limiting.
	rdb := redis.NewClient(&redis.Options{Addr: cfg.RedisAddr})
	defer rdb.Close()

	// 4. Engine: one book per symbol. Every event goes to the publisher.
	symbolConfigs := make([]engine.SymbolConfig, 0, len(symbols))
	symbolNames := make([]string, 0, len(symbols))
	for _, s := range symbols {
		last := s.ReferencePricePaise
		if p, ok := lastPrices[s.Symbol]; ok {
			last = p // continue from the real last trade price
		}
		symbolConfigs = append(symbolConfigs, engine.SymbolConfig{Symbol: s.Symbol, LastPricePaise: last})
		symbolNames = append(symbolNames, s.Symbol)
	}
	eng := engine.New(symbolConfigs, engine.Config{}, publisher.Handle)

	// Recovery: put orders that were waiting before a restart back in the books.
	restored, err := restoreBooks(ctx, st, eng)
	if err != nil {
		return err
	}
	slog.Info("order books restored", "orders", restored)

	// 5. Live feed for browsers, in two parts:
	//    - the WebSocket hub: NATS → browsers (GET /ws)
	//    - the book publisher: engine → NATS ("exchange.book.TCS")
	//    The hub subscribes first, so it already hears the very first books.
	hub := ws.NewHub(symbolNames)
	hubCtx, stopHub := context.WithCancel(context.Background())
	defer stopHub()
	go hub.Run(hubCtx)
	if err := hub.SubscribeNATS(nc, events.Default); err != nil {
		return err
	}

	// The engine gets its own context: we stop it only AFTER the HTTP server
	// has stopped, so no request can send to a stopped engine.
	engineCtx, stopEngine := context.WithCancel(context.Background())
	eng.Start(engineCtx)

	booksCtx, stopBooks := context.WithCancel(context.Background())
	defer stopBooks()
	booksDone := make(chan struct{})
	go func() {
		defer close(booksDone)
		events.RunBookPublisher(booksCtx, nc, events.Default, eng, symbolNames, 200*time.Millisecond)
	}()

	// 6. HTTP server.
	server := api.New(st, eng, auth.NewTokens(cfg.JWTSecret, time.Hour), symbols, api.Options{
		StartingBalancePaise: cfg.StartingBalancePaise,
		MarketProtectionPct:  cfg.MarketProtectionPct,
		RateLimitPerSec:      cfg.RateLimitPerSec,
		LiveFeed:             hub,
		Limiter:              ratelimit.New(rdb, cfg.RateLimitPerSec),
		ReadyChecks: map[string]func(context.Context) error{
			"redis": func(ctx context.Context) error { return rdb.Ping(ctx).Err() },
			"nats": func(context.Context) error {
				if !nc.IsConnected() {
					return errors.New("not connected")
				}
				return nil
			},
		},
	})
	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           server.Handler(),
		ReadHeaderTimeout: 5 * time.Second, // protects against very slow clients
	}

	serverErr := make(chan error, 1)
	go func() {
		slog.Info("http server listening", "addr", cfg.HTTPAddr)
		serverErr <- srv.ListenAndServe()
	}()

	// 7. Wait until the server fails or we get a stop signal.
	var runErr error
	select {
	case err := <-serverErr:
		if !errors.Is(err, http.ErrServerClosed) {
			runErr = fmt.Errorf("http server: %w", err)
		}
	case <-ctx.Done():
		slog.Info("shutdown signal received")
	}

	// 8. Graceful shutdown, in this order:
	//    a. stop taking new requests, finish running ones
	//    b. stop the book publisher, then close every browser's WebSocket
	//       ("going away"). srv.Shutdown does not wait for WebSockets, so
	//       the hub does this itself.
	//    c. stop the engine (it handles commands already queued)
	//    d. publish the remaining events to NATS (wait up to 10s)
	//    e. close NATS, Redis and the DB pool (deferred above)
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		slog.Error("http shutdown", "err", err)
	}
	stopBooks()
	<-booksDone
	stopHub()
	hub.Wait()
	stopEngine()
	eng.Wait()
	publisher.Close() // safe now: the engine can no longer send events
	select {
	case <-publisher.Done():
	case <-time.After(10 * time.Second):
		slog.Error("timed out publishing remaining events", "pending", publisher.Pending())
		stopPublishing()
	}
	if err := nc.Drain(); err != nil {
		slog.Error("nats drain", "err", err)
	}
	slog.Info("shutdown complete")
	return runErr
}

// restoreBooks loads every LIMIT order still OPEN/PARTIALLY_FILLED (oldest
// first) and puts it back in its book without matching.
func restoreBooks(ctx context.Context, st *store.Store, eng *engine.Engine) (int, error) {
	orders, err := st.OpenLimitOrders(ctx)
	if err != nil {
		return 0, err
	}
	for _, o := range orders {
		side := engine.Buy
		if o.Side == store.SideSell {
			side = engine.Sell
		}
		eo := engine.Order{ID: o.ID, UserID: o.UserID, Side: side, Type: engine.Limit,
			PricePaise: o.PricePaise, Quantity: o.Quantity}
		if err := eng.Restore(o.Symbol, eo, o.Quantity-o.FilledQty); err != nil {
			return 0, fmt.Errorf("restore order %d: %w", o.ID, err)
		}
	}
	return len(orders), nil
}
