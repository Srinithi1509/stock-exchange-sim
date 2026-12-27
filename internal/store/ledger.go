package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// ---- Settlement (used by the ledger service) ----
//
// Every function here:
//  1. runs in ONE transaction: either every row changes, or none does;
//  2. is idempotent: it first inserts the event ID into processed_events.
//     If that ID is already there, the event was handled before (JetStream
//     re-delivered it), so we change nothing and report applied=false;
//  3. locks rows in a fixed order (orders by id, then accounts by user_id,
//     then holdings by user_id) so two transactions can never wait for each
//     other forever (a deadlock).

// Fill is one trade to settle.
type Fill struct {
	EventID     string
	Symbol      string
	PricePaise  int64 // trade price (the resting order's price)
	Quantity    int64
	BuyOrderID  int64
	SellOrderID int64
	BuyerID     int64
	SellerID    int64
	ExecutedAt  time.Time
}

// SettleTrade moves money and shares for one trade.
//
//	buyer:  blocked money −(order price × qty), refund (order price − trade price) × qty
//	        shares +qty (average price updated)
//	seller: money +(trade price × qty), blocked shares −qty
//	orders: filled_qty +qty, status PARTIALLY_FILLED or FILLED
func (s *Store) SettleTrade(ctx context.Context, f Fill) (applied bool, err error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback(ctx)

	if first, err := markProcessed(ctx, tx, f.EventID); err != nil || !first {
		if err != nil {
			return false, err
		}
		return false, tx.Commit(ctx) // duplicate: nothing to do
	}

	// Lock both orders, lower id first.
	rows, err := tx.Query(ctx,
		`SELECT `+orderColumns+` FROM orders WHERE id IN ($1, $2) ORDER BY id FOR UPDATE`,
		f.BuyOrderID, f.SellOrderID)
	if err != nil {
		return false, fmt.Errorf("lock orders: %w", err)
	}
	locked, err := collectOrders(rows)
	if err != nil {
		return false, err
	}
	var buy Order
	for _, o := range locked {
		if o.ID == f.BuyOrderID {
			buy = o
		}
	}
	if len(locked) != 2 || buy.ID == 0 {
		return false, fmt.Errorf("trade %s: orders %d/%d not found", f.EventID, f.BuyOrderID, f.SellOrderID)
	}

	// Lock both accounts, lower user_id first.
	if _, err := tx.Exec(ctx,
		`SELECT 1 FROM accounts WHERE user_id IN ($1, $2) ORDER BY user_id FOR UPDATE`,
		f.BuyerID, f.SellerID); err != nil {
		return false, fmt.Errorf("lock accounts: %w", err)
	}

	blockedUsed := buy.PricePaise * f.Quantity             // what was blocked for these shares
	refund := (buy.PricePaise - f.PricePaise) * f.Quantity // price improvement goes back
	cost := f.PricePaise * f.Quantity                      // what the seller receives

	if _, err := tx.Exec(ctx,
		`UPDATE accounts
		 SET blocked_paise = blocked_paise - $2, available_paise = available_paise + $3, updated_at = now()
		 WHERE user_id = $1`,
		f.BuyerID, blockedUsed, refund); err != nil {
		return false, fmt.Errorf("debit buyer: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`UPDATE accounts SET available_paise = available_paise + $2, updated_at = now() WHERE user_id = $1`,
		f.SellerID, cost); err != nil {
		return false, fmt.Errorf("credit seller: %w", err)
	}

	// Holdings, in user_id order (same lock-order rule as above).
	creditBuyer := func() error {
		// Upsert: create the holding row if the buyer never owned this symbol.
		// On the right side of SET, holdings.x means the OLD value.
		_, err := tx.Exec(ctx,
			`INSERT INTO holdings (user_id, symbol, available_qty, avg_price_paise)
			 VALUES ($1, $2, $3, $4)
			 ON CONFLICT (user_id, symbol) DO UPDATE SET
			   avg_price_paise = (holdings.avg_price_paise * (holdings.available_qty + holdings.blocked_qty)
			                      + EXCLUDED.avg_price_paise * EXCLUDED.available_qty)
			                     / (holdings.available_qty + holdings.blocked_qty + EXCLUDED.available_qty),
			   available_qty = holdings.available_qty + EXCLUDED.available_qty`,
			f.BuyerID, f.Symbol, f.Quantity, f.PricePaise)
		return err
	}
	debitSeller := func() error {
		_, err := tx.Exec(ctx,
			`UPDATE holdings SET blocked_qty = blocked_qty - $3 WHERE user_id = $1 AND symbol = $2`,
			f.SellerID, f.Symbol, f.Quantity)
		return err
	}
	first, second := creditBuyer, debitSeller
	if f.SellerID < f.BuyerID {
		first, second = debitSeller, creditBuyer
	}
	if err := first(); err != nil {
		return false, fmt.Errorf("update holdings: %w", err)
	}
	if err := second(); err != nil {
		return false, fmt.Errorf("update holdings: %w", err)
	}

	if err := addFill(ctx, tx, f.BuyOrderID, f.Quantity, blockedUsed); err != nil {
		return false, err
	}
	if err := addFill(ctx, tx, f.SellOrderID, f.Quantity, 0); err != nil {
		return false, err
	}

	if _, err := tx.Exec(ctx,
		`INSERT INTO trades (symbol, price_paise, quantity, buy_order_id, sell_order_id, buyer_id, seller_id, executed_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		f.Symbol, f.PricePaise, f.Quantity, f.BuyOrderID, f.SellOrderID, f.BuyerID, f.SellerID, f.ExecutedAt); err != nil {
		return false, fmt.Errorf("insert trade: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("commit: %w", err)
	}
	return true, nil
}

// addFill adds filled quantity to an order and sets its status.
// A CANCELLED order stays CANCELLED: the user may have cancelled the rest
// before the ledger got to this (earlier) fill.
func addFill(ctx context.Context, tx pgx.Tx, orderID, qty, releasedPaise int64) error {
	_, err := tx.Exec(ctx,
		`UPDATE orders SET
		   filled_qty    = filled_qty + $2,
		   blocked_paise = blocked_paise - $3,
		   status = CASE
		              WHEN status = 'CANCELLED'       THEN status
		              WHEN filled_qty + $2 = quantity THEN 'FILLED'
		              ELSE 'PARTIALLY_FILLED'
		            END,
		   updated_at = now()
		 WHERE id = $1`,
		orderID, qty, releasedPaise)
	if err != nil {
		return fmt.Errorf("fill order %d: %w", orderID, err)
	}
	return nil
}

// SettleCancel releases what an engine-side cancel left blocked
// (market-order leftovers and self-trade cancels).
func (s *Store) SettleCancel(ctx context.Context, eventID string, orderID, remaining int64) (applied bool, err error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback(ctx)

	if first, err := markProcessed(ctx, tx, eventID); err != nil || !first {
		if err != nil {
			return false, err
		}
		return false, tx.Commit(ctx)
	}

	_, err = closeOrderTx(ctx, tx, orderID, remaining, StatusCancelled)
	if err != nil && !errors.Is(err, ErrOrderNotOpen) {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("commit: %w", err)
	}
	return true, nil
}

// markProcessed records the event ID. It returns false if it was already there.
func markProcessed(ctx context.Context, tx pgx.Tx, eventID string) (bool, error) {
	tag, err := tx.Exec(ctx,
		`INSERT INTO processed_events (event_id) VALUES ($1) ON CONFLICT (event_id) DO NOTHING`, eventID)
	if err != nil {
		return false, fmt.Errorf("mark processed: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// ---- Trades (read side) ----

// UserTrade is one trade from a user's point of view.
type UserTrade struct {
	ID         int64     `json:"id"`
	Symbol     string    `json:"symbol"`
	Side       string    `json:"side"` // BUY if the user bought, SELL if they sold
	OrderID    int64     `json:"order_id"`
	PricePaise int64     `json:"price_paise"`
	Quantity   int64     `json:"quantity"`
	ExecutedAt time.Time `json:"executed_at"`
}

func (s *Store) ListTrades(ctx context.Context, userID int64, limit, offset int) ([]UserTrade, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, symbol,
		        CASE WHEN buyer_id = $1 THEN 'BUY' ELSE 'SELL' END,
		        CASE WHEN buyer_id = $1 THEN buy_order_id ELSE sell_order_id END,
		        price_paise, quantity, executed_at
		 FROM trades
		 WHERE buyer_id = $1 OR seller_id = $1
		 ORDER BY executed_at DESC, id DESC
		 LIMIT $2 OFFSET $3`,
		userID, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("list trades: %w", err)
	}
	trades, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (UserTrade, error) {
		var t UserTrade
		err := row.Scan(&t.ID, &t.Symbol, &t.Side, &t.OrderID, &t.PricePaise, &t.Quantity, &t.ExecutedAt)
		return t, err
	})
	if err != nil {
		return nil, fmt.Errorf("scan trades: %w", err)
	}
	return trades, nil
}

// MarketTrade is a trade as anyone may see it: no user or order IDs.
type MarketTrade struct {
	ID         int64     `json:"id"`
	PricePaise int64     `json:"price_paise"`
	Quantity   int64     `json:"quantity"`
	ExecutedAt time.Time `json:"executed_at"`
}

// RecentTrades returns the latest trades of one symbol, newest first
// (uses the trades_symbol_idx index).
func (s *Store) RecentTrades(ctx context.Context, symbol string, limit int) ([]MarketTrade, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, price_paise, quantity, executed_at
		 FROM trades
		 WHERE symbol = $1
		 ORDER BY executed_at DESC, id DESC
		 LIMIT $2`,
		symbol, limit)
	if err != nil {
		return nil, fmt.Errorf("recent trades: %w", err)
	}
	trades, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (MarketTrade, error) {
		var t MarketTrade
		err := row.Scan(&t.ID, &t.PricePaise, &t.Quantity, &t.ExecutedAt)
		return t, err
	})
	if err != nil {
		return nil, fmt.Errorf("scan recent trades: %w", err)
	}
	return trades, nil
}

// LastTradePrices returns the latest trade price per symbol, so the engine
// starts from the real last price after a restart.
func (s *Store) LastTradePrices(ctx context.Context) (map[string]int64, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT DISTINCT ON (symbol) symbol, price_paise
		 FROM trades ORDER BY symbol, executed_at DESC, id DESC`)
	if err != nil {
		return nil, fmt.Errorf("last prices: %w", err)
	}
	defer rows.Close()
	prices := map[string]int64{}
	for rows.Next() {
		var sym string
		var price int64
		if err := rows.Scan(&sym, &price); err != nil {
			return nil, fmt.Errorf("scan last price: %w", err)
		}
		prices[sym] = price
	}
	return prices, rows.Err()
}
