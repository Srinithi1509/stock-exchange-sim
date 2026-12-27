package engine

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// SymbolConfig describes one tradable symbol.
type SymbolConfig struct {
	Symbol         string
	LastPricePaise int64 // starting reference price
}

// Config tunes the engine. Zero values mean "use the default".
type Config struct {
	BufferSize  int           // commands queued per symbol (default 1024)
	SendTimeout time.Duration // how long to wait when a queue is full (default 100ms)
}

// Engine runs one goroutine per symbol and routes commands to them.
//
// onEvent is called from the symbol goroutines, possibly from many at the
// same time, so it must be safe for concurrent use.
type Engine struct {
	workers     map[string]*worker // fixed after New: safe to read from many goroutines
	sendTimeout time.Duration
	wg          sync.WaitGroup
}

// New creates the engine. Call Start to run it.
func New(symbols []SymbolConfig, cfg Config, onEvent func(Event)) *Engine {
	if cfg.BufferSize <= 0 {
		cfg.BufferSize = 1024
	}
	if cfg.SendTimeout <= 0 {
		cfg.SendTimeout = 100 * time.Millisecond
	}
	e := &Engine{
		workers:     make(map[string]*worker, len(symbols)),
		sendTimeout: cfg.SendTimeout,
	}
	for _, s := range symbols {
		e.workers[s.Symbol] = &worker{
			symbol:  s.Symbol,
			book:    NewBook(s.Symbol, s.LastPricePaise),
			cmds:    make(chan command, cfg.BufferSize),
			onEvent: onEvent,
		}
	}
	return e
}

// Restore puts a resting order back into a book without matching.
// Call it only BEFORE Start (no goroutines are running yet, so it is safe).
func (e *Engine) Restore(symbol string, o Order, remaining int64) error {
	w, ok := e.workers[symbol]
	if !ok {
		return fmt.Errorf("%q: %w", symbol, ErrUnknownSymbol)
	}
	return w.book.Restore(o, remaining)
}

// Start launches one goroutine per symbol. They stop when ctx is cancelled.
func (e *Engine) Start(ctx context.Context) {
	for _, w := range e.workers {
		e.wg.Add(1)
		go func() {
			defer e.wg.Done()
			w.run(ctx)
		}()
	}
}

// Wait blocks until every symbol goroutine has stopped.
func (e *Engine) Wait() {
	e.wg.Wait()
}

// Place sends an order to its symbol's goroutine and returns at once.
// It does NOT wait for matching; results arrive later as events.
func (e *Engine) Place(ctx context.Context, symbol string, o Order) error {
	if err := validate(o); err != nil {
		return err
	}
	return e.send(ctx, symbol, placeCmd{order: o})
}

// Cancel removes a resting order and waits for the answer. The returned
// Cancel says how much quantity was still unfilled (so funds can be released).
// It returns ErrOrderNotFound if the order is not in the book
// (for example, it was already filled).
func (e *Engine) Cancel(ctx context.Context, symbol string, orderID int64) (Cancel, error) {
	reply := make(chan cancelReply, 1)
	if err := e.send(ctx, symbol, cancelCmd{orderID: orderID, reply: reply}); err != nil {
		return Cancel{}, err
	}
	select {
	case r := <-reply:
		return r.cancel, r.err
	case <-ctx.Done():
		return Cancel{}, ctx.Err()
	}
}

// Snapshot asks the symbol goroutine for a copy of the top `depth` levels.
// This is the only safe way for another goroutine to read a book.
func (e *Engine) Snapshot(ctx context.Context, symbol string, depth int) (Snapshot, error) {
	reply := make(chan Snapshot, 1)
	if err := e.send(ctx, symbol, snapshotCmd{depth: depth, reply: reply}); err != nil {
		return Snapshot{}, err
	}
	select {
	case snap := <-reply:
		return snap, nil
	case <-ctx.Done():
		return Snapshot{}, ctx.Err()
	}
}

// send puts a command on the symbol's channel.
// Back-pressure policy: if the channel is full, wait up to sendTimeout,
// then give up with ErrEngineBusy (the API turns this into HTTP 503).
func (e *Engine) send(ctx context.Context, symbol string, cmd command) error {
	w, ok := e.workers[symbol]
	if !ok {
		return fmt.Errorf("%q: %w", symbol, ErrUnknownSymbol)
	}
	timer := time.NewTimer(e.sendTimeout)
	defer timer.Stop()

	select {
	case w.cmds <- cmd:
		return nil
	case <-timer.C:
		return fmt.Errorf("%s: %w", symbol, ErrEngineBusy)
	case <-ctx.Done():
		return ctx.Err()
	}
}
