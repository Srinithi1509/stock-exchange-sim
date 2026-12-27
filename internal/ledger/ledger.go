// Package ledger reads trade/cancel events from JetStream and settles them
// in PostgreSQL (moves money and shares).
//
// Rule: ACK a message only AFTER its database transaction has committed.
// If we crash before the ack, JetStream delivers the message again, and the
// store's processed_events check makes the second delivery a no-op.
package ledger

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/nats-io/nats.go/jetstream"

	"github.com/Srinithi1509/stock-exchange-sim/internal/engine"
	"github.com/Srinithi1509/stock-exchange-sim/internal/events"
	"github.com/Srinithi1509/stock-exchange-sim/internal/store"
)

// Settler is what the ledger needs from the database. *store.Store has these
// methods; tests can pass a fake. (Interfaces are defined where they are USED.)
type Settler interface {
	SettleTrade(ctx context.Context, f store.Fill) (bool, error)
	SettleCancel(ctx context.Context, eventID string, orderID, remaining int64) (bool, error)
}

type Ledger struct {
	store Settler
}

func New(st Settler) *Ledger { return &Ledger{store: st} }

// Apply settles one event.
func (l *Ledger) Apply(ctx context.Context, ev events.Event) error {
	switch ev.Type {
	case string(engine.EventTrade):
		_, err := l.store.SettleTrade(ctx, store.Fill{
			EventID: ev.EventID, Symbol: ev.Symbol,
			PricePaise: ev.PricePaise, Quantity: ev.Quantity,
			BuyOrderID: ev.BuyOrderID, SellOrderID: ev.SellOrderID,
			BuyerID: ev.BuyerID, SellerID: ev.SellerID,
			ExecutedAt: ev.Timestamp,
		})
		return err

	case string(engine.EventOrderCancelled):
		// USER cancels were already settled by the API when the user clicked
		// cancel (it needs to answer them right away). Nothing to do here.
		if ev.Reason == string(engine.ReasonUser) {
			return nil
		}
		_, err := l.store.SettleCancel(ctx, ev.EventID, ev.OrderID, ev.Remaining)
		return err
	}

	slog.Warn("ledger: unknown event type, skipping", "type", ev.Type, "event_id", ev.EventID)
	return nil
}

// Consume reads events from the durable consumer until ctx is cancelled.
//
// "Durable" means JetStream remembers this consumer's position by name.
// If the ledger stops and starts again, it continues exactly where it left
// off: events published while it was down are waiting for it.
func (l *Ledger) Consume(ctx context.Context, js jetstream.JetStream, names events.Names) error {
	cons, err := js.CreateOrUpdateConsumer(ctx, names.Stream, jetstream.ConsumerConfig{
		Durable:   names.Consumer,
		AckPolicy: jetstream.AckExplicitPolicy, // we ack each message ourselves
		AckWait:   30 * time.Second,            // no ack within 30s → redeliver
	})
	if err != nil {
		return fmt.Errorf("create consumer: %w", err)
	}
	it, err := cons.Messages()
	if err != nil {
		return fmt.Errorf("subscribe: %w", err)
	}
	go func() {
		<-ctx.Done()
		it.Stop() // makes Next() below return ErrMsgIteratorClosed
	}()

	for {
		msg, err := it.Next()
		if errors.Is(err, jetstream.ErrMsgIteratorClosed) {
			return nil
		}
		if err != nil {
			slog.Warn("ledger: next message", "err", err)
			continue
		}
		l.handle(ctx, msg)
	}
}

// handle applies one message, retrying until it succeeds, then acks it.
// We retry in place (instead of asking NATS to redeliver later) so events
// are always settled in the order they were published.
func (l *Ledger) handle(ctx context.Context, msg jetstream.Msg) {
	var ev events.Event
	if err := json.Unmarshal(msg.Data(), &ev); err != nil {
		slog.Error("ledger: bad message, dropping", "subject", msg.Subject(), "err", err)
		_ = msg.Term() // can never succeed: tell NATS not to redeliver
		return
	}

	for attempt := 1; ; attempt++ {
		err := l.Apply(ctx, ev)
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			return // shutting down, not acked: it will be redelivered after restart
		}
		slog.Error("ledger: settle failed, retrying", "event_id", ev.EventID, "attempt", attempt, "err", err)
		_ = msg.InProgress() // "still working on it", resets the 30s AckWait
		select {
		case <-time.After(min(time.Duration(attempt)*200*time.Millisecond, 5*time.Second)):
		case <-ctx.Done():
			return
		}
	}

	if err := msg.Ack(); err != nil {
		// If the ack is lost, NATS redelivers; processed_events makes that safe.
		slog.Warn("ledger: ack failed", "event_id", ev.EventID, "err", err)
	}
}
