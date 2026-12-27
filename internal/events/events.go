// Package events sends engine events to NATS JetStream and defines their
// JSON format. The ledger and the WebSocket feed read them.
//
// JetStream stores every message on disk in a "stream". A reader (consumer)
// must ACK each message; if it crashes before acking, JetStream delivers the
// message again. That is "at-least-once delivery": nothing is lost, but a
// message CAN arrive twice, so readers must be idempotent.
package events

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"time"

	"github.com/nats-io/nats.go/jetstream"

	"github.com/Srinithi1509/stock-exchange-sim/internal/engine"
)

// Names groups the stream, subject prefix and consumer names, so tests can
// use their own names without touching the real stream.
type Names struct {
	Stream        string // e.g. "EXCHANGE"
	SubjectPrefix string // e.g. "exchange" → subjects "exchange.trades.TCS"
	Consumer      string // durable consumer name used by the ledger
}

var Default = Names{Stream: "EXCHANGE", SubjectPrefix: "exchange", Consumer: "ledger"}

// Subjects (NATS "addresses"), e.g. "exchange.trades.TCS".
// Pass "*" as the symbol to get a pattern that matches every symbol.
func (n Names) TradeSubject(symbol string) string { return n.SubjectPrefix + ".trades." + symbol }
func (n Names) OrderSubject(symbol string) string { return n.SubjectPrefix + ".orders." + symbol }
func (n Names) BookSubject(symbol string) string  { return n.SubjectPrefix + ".book." + symbol }

func (n Names) subject(e Event) string {
	if e.Type == string(engine.EventTrade) {
		return n.TradeSubject(e.Symbol)
	}
	return n.OrderSubject(e.Symbol)
}

// SetupStream creates the stream if it does not exist (safe to call every start).
//
// The stream stores ONLY trades and order events. Book updates
// ("exchange.book.TCS") are left out on purpose: an old book picture is
// useless, so storing them would only fill the disk (and the ledger would
// receive them).
func SetupStream(ctx context.Context, js jetstream.JetStream, n Names) (jetstream.Stream, error) {
	return js.CreateOrUpdateStream(ctx, jetstream.StreamConfig{
		Name:       n.Stream,
		Subjects:   []string{n.TradeSubject(">"), n.OrderSubject(">")}, // ">" = any symbol
		Storage:    jetstream.FileStorage,                              // survives NATS restarts
		MaxAge:     7 * 24 * time.Hour,                                 // keep a week of history
		Duplicates: 2 * time.Minute,                                    // drop re-sent messages with the same ID
	})
}

// Event is the JSON sent on the wire. Trade fields are set for TRADE,
// cancel fields for ORDER_CANCELLED ("omitempty" leaves the others out).
type Event struct {
	EventID   string    `json:"event_id"`
	Type      string    `json:"type"`
	Sequence  int64     `json:"sequence"`
	Symbol    string    `json:"symbol"`
	Timestamp time.Time `json:"timestamp"`

	// TRADE
	PricePaise  int64 `json:"price_paise,omitempty"`
	Quantity    int64 `json:"quantity,omitempty"`
	BuyOrderID  int64 `json:"buy_order_id,omitempty"`
	SellOrderID int64 `json:"sell_order_id,omitempty"`
	BuyerID     int64 `json:"buyer_id,omitempty"`
	SellerID    int64 `json:"seller_id,omitempty"`

	// ORDER_CANCELLED
	OrderID   int64  `json:"order_id,omitempty"`
	UserID    int64  `json:"user_id,omitempty"`
	Side      string `json:"side,omitempty"`
	Remaining int64  `json:"remaining,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

// FromEngine converts an engine event and gives it a new random event ID.
//
// Why random and not "TCS-1201"? The engine's sequence restarts at 1 when the
// exchange restarts, so "TCS-1" would be reused and the ledger would wrongly
// skip a brand-new trade as a "duplicate".
func FromEngine(e engine.Event) Event {
	ev := Event{
		EventID:   newEventID(),
		Type:      string(e.Type),
		Sequence:  e.Sequence,
		Symbol:    e.Symbol,
		Timestamp: time.Now().UTC(),
	}
	if t := e.Trade; t != nil {
		ev.PricePaise, ev.Quantity = t.PricePaise, t.Quantity
		ev.BuyOrderID, ev.SellOrderID = t.BuyOrderID, t.SellOrderID
		ev.BuyerID, ev.SellerID = t.BuyerID, t.SellerID
	}
	if c := e.Cancel; c != nil {
		ev.OrderID, ev.UserID, ev.Side = c.OrderID, c.UserID, c.Side.String()
		ev.Remaining, ev.Reason = c.Remaining, string(c.Reason)
	}
	return ev
}

func newEventID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return "evt_" + hex.EncodeToString(b)
}
