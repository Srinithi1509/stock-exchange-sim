package events

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/nats-io/nats.go/jetstream"

	"github.com/Srinithi1509/stock-exchange-sim/internal/engine"
)

// Publisher sends engine events to JetStream from its own goroutine.
//
//	engine goroutine --Handle()--> [queue channel] --Run()--> NATS
//
// The engine only drops the event into a channel, so a slow network never
// slows matching. If the queue is full, Handle blocks (back-pressure):
// we would rather slow down than lose a trade.
type Publisher struct {
	js      jetstream.JetStream
	names   Names
	queue   chan engine.Event
	pending atomic.Int64 // queued + being published
	done    chan struct{}
}

func NewPublisher(js jetstream.JetStream, names Names, bufferSize int) *Publisher {
	return &Publisher{
		js:    js,
		names: names,
		queue: make(chan engine.Event, bufferSize),
		done:  make(chan struct{}),
	}
}

// Handle is passed to the engine as its onEvent callback.
func (p *Publisher) Handle(e engine.Event) {
	p.pending.Add(1)
	p.queue <- e
}

// Run publishes queued events until Close is called and the queue is empty.
// ctx is the "give up" signal: once it is cancelled, failed publishes are
// no longer retried.
func (p *Publisher) Run(ctx context.Context) {
	defer close(p.done)
	for e := range p.queue { // ends when the channel is closed and empty
		p.publish(ctx, FromEngine(e))
		p.pending.Add(-1)
	}
}

// Close stops accepting events. Call it only AFTER the engine has stopped,
// because sending on a closed channel panics.
func (p *Publisher) Close() { close(p.queue) }

// Done is closed when Run has published everything and returned.
func (p *Publisher) Done() <-chan struct{} { return p.done }

// Pending returns how many events are not yet published (used by tests).
func (p *Publisher) Pending() int64 { return p.pending.Load() }

// publish retries until NATS accepts the event (or ctx is cancelled).
// WithMsgID lets JetStream drop a duplicate if a retry re-sends a message
// that actually arrived the first time.
func (p *Publisher) publish(ctx context.Context, ev Event) {
	data, err := json.Marshal(ev)
	if err != nil {
		slog.Error("marshal event", "event_id", ev.EventID, "err", err)
		return
	}
	subject := p.names.subject(ev)

	for attempt := 1; ; attempt++ {
		_, err := p.js.Publish(ctx, subject, data, jetstream.WithMsgID(ev.EventID))
		if err == nil {
			return
		}
		if ctx.Err() != nil {
			slog.Error("event NOT published (shutting down)", "event_id", ev.EventID, "type", ev.Type, "err", err)
			return
		}
		wait := min(time.Duration(attempt)*100*time.Millisecond, 2*time.Second)
		slog.Warn("publish failed, retrying", "event_id", ev.EventID, "attempt", attempt, "err", err)
		select {
		case <-time.After(wait):
		case <-ctx.Done():
		}
	}
}
