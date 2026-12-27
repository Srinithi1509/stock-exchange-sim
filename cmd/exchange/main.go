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

	"github.com/Srinithi1509/stock-exchange-sim/internal/api"
	"github.com/Srinithi1509/stock-exchange-sim/internal/auth"
	"github.com/Srinithi1509/stock-exchange-sim/internal/config"
	"github.com/Srinithi1509/stock-exchange-sim/internal/engine"
	"github.com/Srinithi1509/stock-exchange-sim/internal/store"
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

	// 2. Engine: one book per symbol. For now, events are only logged.
	// Phase 3 will publish them to NATS for the ledger.
	symbolConfigs := make([]engine.SymbolConfig, 0, len(symbols))
	for _, s := range symbols {
		symbolConfigs = append(symbolConfigs, engine.SymbolConfig{Symbol: s.Symbol, LastPricePaise: s.ReferencePricePaise})
	}
	eng := engine.New(symbolConfigs, engine.Config{}, logEvent)

	// 3. Recovery: put orders that were waiting before a restart back in the books.
	restored, err := restoreBooks(ctx, st, eng)
	if err != nil {
		return err
	}
	slog.Info("order books restored", "orders", restored)

	// The engine gets its own context: we stop it only AFTER the HTTP server
	// has stopped, so no request can send to a stopped engine.
	engineCtx, stopEngine := context.WithCancel(context.Background())
	eng.Start(engineCtx)

	// 4. HTTP server.
	server := api.New(st, eng, auth.NewTokens(cfg.JWTSecret, time.Hour), symbols, api.Options{
		StartingBalancePaise: cfg.StartingBalancePaise,
		MarketProtectionPct:  cfg.MarketProtectionPct,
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

	// 5. Wait until the server fails or we get a stop signal.
	select {
	case err := <-serverErr:
		if !errors.Is(err, http.ErrServerClosed) {
			stopEngine()
			eng.Wait()
			return fmt.Errorf("http server: %w", err)
		}
	case <-ctx.Done():
		slog.Info("shutdown signal received")
	}

	// 6. Graceful shutdown, in order:
	//    stop taking new requests and finish running ones → stop engine
	//    (it drains queued commands) → close DB pool (deferred above).
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		slog.Error("http shutdown", "err", err)
	}
	stopEngine()
	eng.Wait()
	slog.Info("shutdown complete")
	return nil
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

func logEvent(e engine.Event) {
	switch e.Type {
	case engine.EventTrade:
		slog.Info("trade", "symbol", e.Symbol, "seq", e.Sequence,
			"price_paise", e.Trade.PricePaise, "qty", e.Trade.Quantity,
			"buy_order_id", e.Trade.BuyOrderID, "sell_order_id", e.Trade.SellOrderID)
	case engine.EventOrderCancelled:
		slog.Info("order cancelled", "symbol", e.Symbol, "seq", e.Sequence,
			"order_id", e.Cancel.OrderID, "remaining", e.Cancel.Remaining, "reason", e.Cancel.Reason)
	}
}
