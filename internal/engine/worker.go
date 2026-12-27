package engine

import (
	"context"
	"log/slog"
)

// Commands a symbol goroutine understands. Each one is a small struct;
// the worker uses a type switch to see which one it got.
type command any

type placeCmd struct {
	order Order
}

type cancelCmd struct {
	orderID int64
	reply   chan cancelReply // buffered (size 1) so the worker never blocks on reply
}

type cancelReply struct {
	cancel Cancel
	err    error
}

type snapshotCmd struct {
	depth int
	reply chan Snapshot // buffered (size 1)
}

// worker owns ONE symbol's book. Only its own goroutine (run) ever touches
// the book, so the book needs no mutex. Others talk to it via the cmds channel.
type worker struct {
	symbol  string
	book    *Book
	cmds    chan command
	seq     int64       // last event sequence number for this symbol
	onEvent func(Event) // called for every trade and cancel
}

// run is the goroutine loop: take one command at a time and handle it.
// It stops when ctx is cancelled, after handling commands already queued.
func (w *worker) run(ctx context.Context) {
	for {
		select {
		case cmd := <-w.cmds:
			w.handle(cmd)
		case <-ctx.Done():
			w.drain()
			return
		}
	}
}

// drain handles whatever is still in the channel, then returns.
// The `default` case makes the select non-blocking: when the channel is
// empty we stop instead of waiting.
func (w *worker) drain() {
	for {
		select {
		case cmd := <-w.cmds:
			w.handle(cmd)
		default:
			return
		}
	}
}

func (w *worker) handle(cmd command) {
	switch c := cmd.(type) {
	case placeCmd:
		res, err := w.book.Place(c.order)
		if err != nil {
			// Inputs were checked before sending, so this should not happen
			// (e.g. a duplicate order ID). Log it so it is never silent.
			slog.Error("engine: place failed", "symbol", w.symbol, "order_id", c.order.ID, "err", err)
			return
		}
		for i := range res.Trades {
			w.emit(Event{Type: EventTrade, Trade: &res.Trades[i]})
		}
		for i := range res.Cancels {
			w.emit(Event{Type: EventOrderCancelled, Cancel: &res.Cancels[i]})
		}

	case cancelCmd:
		cancel, err := w.book.Cancel(c.orderID)
		if err == nil {
			w.emit(Event{Type: EventOrderCancelled, Cancel: &cancel})
		}
		c.reply <- cancelReply{cancel: cancel, err: err}

	case snapshotCmd:
		c.reply <- w.book.Snapshot(c.depth)
	}
}

// emit stamps the event with the symbol and the next sequence number.
func (w *worker) emit(e Event) {
	w.seq++
	e.Symbol = w.symbol
	e.Sequence = w.seq
	w.onEvent(e)
}
