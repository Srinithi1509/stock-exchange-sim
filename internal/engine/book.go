package engine

import (
	"fmt"
	"slices"
	"sort"
)

// priceLevel holds all resting orders at one price, oldest first (FIFO).
type priceLevel struct {
	price  int64
	orders []*Order
}

// bookSide is one side of the book (all bids or all asks).
// levels is sorted best price first:
//   - bids: highest price first
//   - asks: lowest price first
type bookSide struct {
	isBid  bool
	levels []*priceLevel
}

// better reports whether price a is a better price than b on this side.
func (s *bookSide) better(a, b int64) bool {
	if s.isBid {
		return a > b
	}
	return a < b
}

// search returns the index of the level with this price, or the index where
// such a level should be inserted, plus whether it was found.
func (s *bookSide) search(price int64) (int, bool) {
	// First index whose price is NOT better than `price`.
	i := sort.Search(len(s.levels), func(i int) bool {
		return !s.better(s.levels[i].price, price)
	})
	found := i < len(s.levels) && s.levels[i].price == price
	return i, found
}

// add puts an order at the back of the queue for its price.
func (s *bookSide) add(o *Order) {
	i, found := s.search(o.PricePaise)
	if found {
		s.levels[i].orders = append(s.levels[i].orders, o)
		return
	}
	level := &priceLevel{price: o.PricePaise, orders: []*Order{o}}
	s.levels = slices.Insert(s.levels, i, level)
}

// remove takes an order out of its level, and drops the level if it is empty.
func (s *bookSide) remove(o *Order) {
	i, found := s.search(o.PricePaise)
	if !found {
		return
	}
	level := s.levels[i]
	level.orders = slices.DeleteFunc(level.orders, func(x *Order) bool { return x.ID == o.ID })
	if len(level.orders) == 0 {
		s.levels = slices.Delete(s.levels, i, i+1)
	}
}

// Result is everything that happened when one order was placed.
type Result struct {
	Trades  []Trade
	Cancels []Cancel
	Rested  bool // true if the leftover quantity now waits in the book
}

// Book is the order book for one symbol.
//
// A Book is NOT safe for use by many goroutines. In the engine, each Book is
// owned by exactly one goroutine (see worker.go), so no mutex is needed.
type Book struct {
	symbol    string
	bids      bookSide
	asks      bookSide
	orders    map[int64]*Order // every resting order by ID, for fast cancel
	lastPrice int64            // price of the latest trade (starts at reference price)
}

// NewBook creates an empty book. lastPrice is the starting reference price.
func NewBook(symbol string, lastPrice int64) *Book {
	return &Book{
		symbol:    symbol,
		bids:      bookSide{isBid: true},
		asks:      bookSide{isBid: false},
		orders:    make(map[int64]*Order),
		lastPrice: lastPrice,
	}
}

// LastPrice returns the price of the latest trade.
func (b *Book) LastPrice() int64 { return b.lastPrice }

// Place matches an incoming order against the book and returns the trades
// and cancels it caused. A limit order's leftover rests in the book; a market
// order's leftover is cancelled.
func (b *Book) Place(in Order) (Result, error) {
	if err := validate(in); err != nil {
		return Result{}, err
	}
	if _, exists := b.orders[in.ID]; exists {
		return Result{}, fmt.Errorf("order %d: %w", in.ID, ErrDuplicateOrder)
	}

	o := &in // our own copy; the caller's Order is not changed
	o.Remaining = o.Quantity

	var res Result
	opposite := b.oppositeSide(o.Side)

	// Keep matching while the incoming order has quantity and prices cross.
	for o.Remaining > 0 && len(opposite.levels) > 0 {
		best := opposite.levels[0]
		if !crosses(o, best.price) {
			break
		}
		resting := best.orders[0] // oldest order at the best price

		// Self-trade prevention: never trade a user with themselves.
		// Rule: cancel the INCOMING order's remaining quantity.
		if resting.UserID == o.UserID {
			res.Cancels = append(res.Cancels, cancelOf(o, ReasonSelfTrade))
			return res, nil
		}

		qty := min(o.Remaining, resting.Remaining)
		res.Trades = append(res.Trades, b.newTrade(o, resting, best.price, qty))
		o.Remaining -= qty
		resting.Remaining -= qty
		b.lastPrice = best.price

		if resting.Remaining == 0 {
			opposite.remove(resting)
			delete(b.orders, resting.ID)
		}
	}

	if o.Remaining == 0 {
		return res, nil
	}
	if o.Type == Market {
		res.Cancels = append(res.Cancels, cancelOf(o, ReasonMarketLeftover))
		return res, nil
	}

	// Limit order leftover rests in the book.
	b.sameSide(o.Side).add(o)
	b.orders[o.ID] = o
	res.Rested = true
	return res, nil
}

// Cancel removes a resting order and reports how much was cancelled.
func (b *Book) Cancel(orderID int64) (Cancel, error) {
	o, ok := b.orders[orderID]
	if !ok {
		return Cancel{}, fmt.Errorf("order %d: %w", orderID, ErrOrderNotFound)
	}
	b.sameSide(o.Side).remove(o)
	delete(b.orders, orderID)
	return cancelOf(o, ReasonUser), nil
}

// Restore puts an order back into the book WITHOUT matching. It is used on
// restart to rebuild the book from the database (oldest order first).
// remaining is the quantity still unfilled.
func (b *Book) Restore(o Order, remaining int64) error {
	if err := validate(o); err != nil {
		return err
	}
	if o.Type != Limit || remaining <= 0 || remaining > o.Quantity {
		return fmt.Errorf("restore order %d: %w", o.ID, ErrInvalidOrder)
	}
	if _, exists := b.orders[o.ID]; exists {
		return fmt.Errorf("order %d: %w", o.ID, ErrDuplicateOrder)
	}
	o.Remaining = remaining
	b.sameSide(o.Side).add(&o)
	b.orders[o.ID] = &o
	return nil
}

// Level is one aggregated price level, as shown to users.
type Level struct {
	PricePaise int64 `json:"price_paise"`
	Quantity   int64 `json:"quantity"` // total remaining quantity at this price
	Orders     int   `json:"orders"`   // number of orders at this price
}

// Snapshot is a read-only copy of the top of the book.
type Snapshot struct {
	Symbol         string  `json:"symbol"`
	LastPricePaise int64   `json:"last_price_paise"`
	Bids           []Level `json:"bids"`
	Asks           []Level `json:"asks"`
}

// Snapshot returns the best `depth` levels on each side.
// It returns copies, so the caller can never change the book.
func (b *Book) Snapshot(depth int) Snapshot {
	return Snapshot{
		Symbol:         b.symbol,
		LastPricePaise: b.lastPrice,
		Bids:           topLevels(b.bids, depth),
		Asks:           topLevels(b.asks, depth),
	}
}

func topLevels(s bookSide, depth int) []Level {
	n := min(depth, len(s.levels))
	out := make([]Level, 0, n)
	for _, lvl := range s.levels[:n] {
		var qty int64
		for _, o := range lvl.orders {
			qty += o.Remaining
		}
		out = append(out, Level{PricePaise: lvl.price, Quantity: qty, Orders: len(lvl.orders)})
	}
	return out
}

// ---- small helpers ----

func validate(o Order) error {
	switch {
	case o.Side != Buy && o.Side != Sell:
		return fmt.Errorf("order %d: bad side: %w", o.ID, ErrInvalidOrder)
	case o.Type != Limit && o.Type != Market:
		return fmt.Errorf("order %d: bad type: %w", o.ID, ErrInvalidOrder)
	case o.Quantity <= 0:
		return fmt.Errorf("order %d: quantity must be > 0: %w", o.ID, ErrInvalidOrder)
	case o.PricePaise <= 0:
		return fmt.Errorf("order %d: price must be > 0: %w", o.ID, ErrInvalidOrder)
	}
	return nil
}

// crosses reports whether the incoming order can trade at the resting price.
func crosses(in *Order, restingPrice int64) bool {
	if in.Side == Buy {
		return in.PricePaise >= restingPrice
	}
	return in.PricePaise <= restingPrice
}

func (b *Book) sameSide(s Side) *bookSide {
	if s == Buy {
		return &b.bids
	}
	return &b.asks
}

func (b *Book) oppositeSide(s Side) *bookSide {
	if s == Buy {
		return &b.asks
	}
	return &b.bids
}

func (b *Book) newTrade(in, resting *Order, price, qty int64) Trade {
	buy, sell := in, resting
	if in.Side == Sell {
		buy, sell = resting, in
	}
	return Trade{
		Symbol:      b.symbol,
		PricePaise:  price,
		Quantity:    qty,
		BuyOrderID:  buy.ID,
		SellOrderID: sell.ID,
		BuyerID:     buy.UserID,
		SellerID:    sell.UserID,
	}
}

func cancelOf(o *Order, reason CancelReason) Cancel {
	return Cancel{OrderID: o.ID, UserID: o.UserID, Side: o.Side, Remaining: o.Remaining, Reason: reason}
}

// ProtectionPrice turns a market order into a limit price: lastPrice ± pct%,
// rounded to the tick size so it is a valid price.
//   - BUY:  lastPrice + pct%, rounded DOWN (never pay more than +pct%)
//   - SELL: lastPrice - pct%, rounded UP   (never sell below -pct%)
//
// Example: last ₹100.00 (10000 paise), 5%, tick 5 paise → BUY 10500, SELL 9500.
func ProtectionPrice(side Side, lastPrice, tick, pct int64) int64 {
	if side == Buy {
		p := lastPrice * (100 + pct) / 100
		return p - p%tick
	}
	p := (lastPrice*(100-pct) + 99) / 100 // "+ 99" rounds the division up
	if r := p % tick; r != 0 {
		p += tick - r
	}
	return p
}
