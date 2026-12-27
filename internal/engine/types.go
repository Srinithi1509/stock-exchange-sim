// Package engine is the matching engine: an order book per symbol that matches
// buy and sell orders by price-time priority.
//
// It has no HTTP or database code. Callers send orders in, and the engine
// reports what happened (trades, cancels) as events.
//
// All money is int64 paise (₹1 = 100 paise). Never float64: floats cannot hold
// values like 0.1 exactly, so sums of money slowly drift and go wrong.
package engine

import "errors"

// Side says whether an order buys or sells.
type Side int8

const (
	Buy Side = iota + 1 // start at 1 so the zero value (0) is "not set"
	Sell
)

func (s Side) String() string {
	switch s {
	case Buy:
		return "BUY"
	case Sell:
		return "SELL"
	}
	return "UNKNOWN"
}

// OrderType is LIMIT or MARKET.
type OrderType int8

const (
	Limit OrderType = iota + 1
	// Market orders carry a protection price in PricePaise (see ProtectionPrice).
	// They match like a limit order at that price, and any quantity left over
	// is cancelled instead of resting in the book.
	Market
)

func (t OrderType) String() string {
	switch t {
	case Limit:
		return "LIMIT"
	case Market:
		return "MARKET"
	}
	return "UNKNOWN"
}

// Order is one buy or sell instruction.
type Order struct {
	ID         int64
	UserID     int64
	Side       Side
	Type       OrderType
	PricePaise int64 // limit price, or protection price for market orders
	Quantity   int64 // original quantity
	Remaining  int64 // quantity not yet filled; the engine sets this
}

// Trade is one match between a buy order and a sell order.
type Trade struct {
	Symbol      string
	PricePaise  int64 // always the resting order's price
	Quantity    int64
	BuyOrderID  int64
	SellOrderID int64
	BuyerID     int64
	SellerID    int64
}

// CancelReason says why an order's remaining quantity was cancelled.
type CancelReason string

const (
	ReasonUser           CancelReason = "USER"
	ReasonMarketLeftover CancelReason = "MARKET_LEFTOVER"
	ReasonSelfTrade      CancelReason = "SELF_TRADE"
)

// Cancel reports that an order's remaining quantity left the book.
type Cancel struct {
	OrderID   int64
	UserID    int64
	Side      Side
	Remaining int64 // quantity that was cancelled
	Reason    CancelReason
}

// Errors returned by the engine. Callers compare with errors.Is.
var (
	ErrInvalidOrder   = errors.New("invalid order")
	ErrDuplicateOrder = errors.New("duplicate order id")
	ErrOrderNotFound  = errors.New("order not found")
	ErrUnknownSymbol  = errors.New("unknown symbol")
	ErrEngineBusy     = errors.New("engine busy")
)
