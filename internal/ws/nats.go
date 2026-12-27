package ws

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/nats-io/nats.go"

	"github.com/Srinithi1509/stock-exchange-sim/internal/events"
)

// publicTrade is a trade as every browser sees it.
//
// The buyer and seller user IDs are NOT here: other people must not see
// who traded. The order IDs stay: they do not say who you are, but they let
// your own browser notice "that was MY order" and refresh your portfolio.
type publicTrade struct {
	Type        string    `json:"type"` // always "TRADE"
	Symbol      string    `json:"symbol"`
	PricePaise  int64     `json:"price_paise"`
	Quantity    int64     `json:"quantity"`
	BuyOrderID  int64     `json:"buy_order_id"`
	SellOrderID int64     `json:"sell_order_id"`
	Timestamp   time.Time `json:"timestamp"`
}

// SubscribeNATS forwards book updates and trades from NATS to the hub.
// NATS runs each callback on its own goroutine; publish passes the message
// on to the hub goroutine through the broadcast channel.
func (h *Hub) SubscribeNATS(nc *nats.Conn, names events.Names) error {
	_, err := nc.Subscribe(names.BookSubject("*"), func(m *nats.Msg) {
		symbol := m.Subject[strings.LastIndexByte(m.Subject, '.')+1:] // "exchange.book.TCS" → "TCS"
		h.publish(message{symbol: symbol, data: m.Data, isBook: true})
	})
	if err != nil {
		return fmt.Errorf("subscribe to books: %w", err)
	}

	_, err = nc.Subscribe(names.TradeSubject("*"), func(m *nats.Msg) {
		var ev events.Event
		if err := json.Unmarshal(m.Data, &ev); err != nil {
			slog.Warn("bad trade message", "subject", m.Subject, "err", err)
			return
		}
		// Marshal cannot fail here: the struct has only strings, ints and a time.
		data, _ := json.Marshal(publicTrade{
			Type: ev.Type, Symbol: ev.Symbol, PricePaise: ev.PricePaise, Quantity: ev.Quantity,
			BuyOrderID: ev.BuyOrderID, SellOrderID: ev.SellOrderID, Timestamp: ev.Timestamp,
		})
		h.publish(message{symbol: ev.Symbol, data: data})
	})
	if err != nil {
		return fmt.Errorf("subscribe to trades: %w", err)
	}
	return nil
}
