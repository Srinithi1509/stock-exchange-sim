package engine

// EventType names what happened in the engine.
type EventType string

const (
	EventTrade          EventType = "TRADE"
	EventOrderCancelled EventType = "ORDER_CANCELLED"
)

// Event is what the engine reports to the outside world (later: NATS).
//
// Sequence is a per-symbol counter (1, 2, 3, ...) set by the symbol's
// goroutine. Consumers use it to see the order of events and spot gaps.
// Exactly one of Trade or Cancel is set, depending on Type.
type Event struct {
	Type     EventType
	Symbol   string
	Sequence int64
	Trade    *Trade
	Cancel   *Cancel
}
