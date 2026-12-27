// Command ledger settles trades: it reads events from NATS JetStream and
// moves money and shares in PostgreSQL. It runs as its own process, so it can
// be stopped and restarted without losing a single trade.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/Srinithi1509/stock-exchange-sim/internal/config"
	"github.com/Srinithi1509/stock-exchange-sim/internal/events"
	"github.com/Srinithi1509/stock-exchange-sim/internal/ledger"
	"github.com/Srinithi1509/stock-exchange-sim/internal/store"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	if err := run(); err != nil {
		slog.Error("ledger stopped with error", "err", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Migrations are safe to run from both services: golang-migrate takes a
	// database lock, so only one runs them at a time.
	if err := store.Migrate(cfg.DatabaseURL); err != nil {
		return err
	}
	st, err := store.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer st.Close()

	nc, err := nats.Connect(cfg.NATSURL,
		nats.Name("ledger"),
		nats.RetryOnFailedConnect(true), // keep trying if NATS is not up yet
		nats.MaxReconnects(-1),          // never give up reconnecting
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

	slog.Info("ledger started", "stream", events.Default.Stream, "consumer", events.Default.Consumer)
	if err := ledger.New(st).Consume(ctx, js, events.Default); err != nil {
		return err
	}
	slog.Info("ledger stopped")
	return nil
}
