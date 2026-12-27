package events

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/nats-io/nats.go"

	"github.com/Srinithi1509/stock-exchange-sim/internal/engine"
)

// BookDepth is how many price levels per side the live feed shows.
const BookDepth = 10

// BookUpdate is the top of one symbol's order book, as browsers receive it.
type BookUpdate struct {
	Type           string         `json:"type"` // always "BOOK_UPDATE"
	Symbol         string         `json:"symbol"`
	LastPricePaise int64          `json:"last_price_paise"`
	Bids           []engine.Level `json:"bids"` // best (highest) price first
	Asks           []engine.Level `json:"asks"` // best (lowest) price first
}

// Snapshotter gives a copy of a symbol's book. *engine.Engine implements it.
type Snapshotter interface {
	Snapshot(ctx context.Context, symbol string, depth int) (engine.Snapshot, error)
}

// RunBookPublisher sends the top of every symbol's book to core NATS
// ("exchange.book.TCS") once per interval, until ctx is cancelled.
//
// Why a timer, and not a message after every order? With thousands of
// orders per second, no human can read thousands of books per second.
// Sending the latest picture a few times per second ("conflation", like a
// TV showing the live score) keeps the load the same however busy the
// market is.
//
// Why core NATS and not JetStream? Nobody needs an old book: if a message
// is lost, the next one replaces it. So there is nothing to store or replay.
//
// A book is sent only when it changed, or every 5 seconds anyway, so a
// reader that missed a message (e.g. during a NATS reconnect) catches up.
func RunBookPublisher(ctx context.Context, nc *nats.Conn, names Names, books Snapshotter, symbols []string, interval time.Duration) {
	const resendEvery = 5 * time.Second
	type sent struct {
		data []byte
		at   time.Time
	}
	last := make(map[string]sent, len(symbols)) // what we sent last, per symbol

	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		for _, sym := range symbols {
			snap, err := books.Snapshot(ctx, sym, BookDepth)
			if err != nil {
				if ctx.Err() == nil { // not just shutting down
					slog.Warn("book snapshot failed", "symbol", sym, "err", err)
				}
				continue
			}
			// Marshal cannot fail here: the struct has only strings, ints and slices.
			data, _ := json.Marshal(BookUpdate{
				Type: "BOOK_UPDATE", Symbol: sym, LastPricePaise: snap.LastPricePaise,
				Bids: snap.Bids, Asks: snap.Asks,
			})
			prev := last[sym]
			if bytes.Equal(data, prev.data) && time.Since(prev.at) < resendEvery {
				continue // nothing changed
			}
			if err := nc.Publish(names.BookSubject(sym), data); err != nil {
				slog.Warn("publish book failed", "symbol", sym, "err", err)
				continue
			}
			last[sym] = sent{data: data, at: time.Now()}
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
