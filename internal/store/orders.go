package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Order statuses, sides and types as stored in the database.
const (
	StatusOpen            = "OPEN"
	StatusPartiallyFilled = "PARTIALLY_FILLED"
	StatusFilled          = "FILLED"
	StatusCancelled       = "CANCELLED"
	StatusRejected        = "REJECTED"

	SideBuy  = "BUY"
	SideSell = "SELL"

	TypeLimit  = "LIMIT"
	TypeMarket = "MARKET"
)

type Order struct {
	ID           int64     `json:"id"`
	UserID       int64     `json:"user_id"`
	Symbol       string    `json:"symbol"`
	Side         string    `json:"side"`
	Type         string    `json:"type"`
	PricePaise   int64     `json:"price_paise"`
	Quantity     int64     `json:"quantity"`
	FilledQty    int64     `json:"filled_qty"`
	Status       string    `json:"status"`
	BlockedPaise int64     `json:"blocked_paise"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// IsOpen reports whether the order can still trade or be cancelled.
func (o Order) IsOpen() bool {
	return o.Status == StatusOpen || o.Status == StatusPartiallyFilled
}

// One column list + one scan function, so every query reads orders the same way.
const orderColumns = `id, user_id, symbol, side, type, price_paise, quantity,
	filled_qty, status, blocked_paise, created_at, updated_at`

func scanOrder(row pgx.Row) (Order, error) {
	var o Order
	err := row.Scan(&o.ID, &o.UserID, &o.Symbol, &o.Side, &o.Type, &o.PricePaise, &o.Quantity,
		&o.FilledQty, &o.Status, &o.BlockedPaise, &o.CreatedAt, &o.UpdatedAt)
	return o, err
}

// NewOrder is a validated order request from the API.
type NewOrder struct {
	UserID     int64
	Symbol     string
	Side       string // SideBuy or SideSell
	Type       string // TypeLimit or TypeMarket
	PricePaise int64  // limit price, or protection price for MARKET
	Quantity   int64
}

// PlaceOrder blocks the money (BUY) or shares (SELL) and inserts the order
// as OPEN, all in ONE transaction.
//
// "SELECT ... FOR UPDATE" locks the account/holding row until we commit.
// Without it, two orders sent at the same moment could both read
// "₹10,000 available" and both spend it (a classic race condition).
func (s *Store) PlaceOrder(ctx context.Context, n NewOrder) (Order, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Order{}, fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback(ctx)

	var blockedPaise int64
	if n.Side == SideBuy {
		need := n.PricePaise * n.Quantity
		var available int64
		err := tx.QueryRow(ctx,
			`SELECT available_paise FROM accounts WHERE user_id = $1 FOR UPDATE`,
			n.UserID,
		).Scan(&available)
		if err != nil {
			return Order{}, fmt.Errorf("lock account: %w", err)
		}
		if available < need {
			return Order{}, ErrInsufficientFunds
		}
		_, err = tx.Exec(ctx,
			`UPDATE accounts
			 SET available_paise = available_paise - $2,
			     blocked_paise   = blocked_paise + $2,
			     updated_at      = now()
			 WHERE user_id = $1`,
			n.UserID, need,
		)
		if err != nil {
			return Order{}, fmt.Errorf("block funds: %w", err)
		}
		blockedPaise = need
	} else {
		var available int64
		err := tx.QueryRow(ctx,
			`SELECT available_qty FROM holdings WHERE user_id = $1 AND symbol = $2 FOR UPDATE`,
			n.UserID, n.Symbol,
		).Scan(&available)
		if errors.Is(err, pgx.ErrNoRows) {
			return Order{}, ErrInsufficientShares // user owns none of this symbol
		}
		if err != nil {
			return Order{}, fmt.Errorf("lock holding: %w", err)
		}
		if available < n.Quantity {
			return Order{}, ErrInsufficientShares
		}
		_, err = tx.Exec(ctx,
			`UPDATE holdings
			 SET available_qty = available_qty - $3,
			     blocked_qty   = blocked_qty + $3
			 WHERE user_id = $1 AND symbol = $2`,
			n.UserID, n.Symbol, n.Quantity,
		)
		if err != nil {
			return Order{}, fmt.Errorf("block shares: %w", err)
		}
	}

	o, err := scanOrder(tx.QueryRow(ctx,
		`INSERT INTO orders (user_id, symbol, side, type, price_paise, quantity, status, blocked_paise)
		 VALUES ($1, $2, $3, $4, $5, $6, 'OPEN', $7)
		 RETURNING `+orderColumns,
		n.UserID, n.Symbol, n.Side, n.Type, n.PricePaise, n.Quantity, blockedPaise,
	))
	if err != nil {
		return Order{}, fmt.Errorf("insert order: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return Order{}, fmt.Errorf("commit: %w", err)
	}
	return o, nil
}

// CancelOrder marks an order CANCELLED and releases what was still blocked
// for the `remaining` quantity (the engine tells us how much was left).
func (s *Store) CancelOrder(ctx context.Context, orderID, remaining int64) (Order, error) {
	return s.closeOrder(ctx, orderID, remaining, StatusCancelled)
}

// RejectOrder marks an order REJECTED and releases everything it blocked.
// Used when the DB accepted the order but the engine could not take it.
func (s *Store) RejectOrder(ctx context.Context, orderID int64) (Order, error) {
	return s.closeOrder(ctx, orderID, -1, StatusRejected)
}

// closeOrder releases blocked funds/shares for `qty` and sets the final status.
// qty = -1 means "everything not yet filled".
func (s *Store) closeOrder(ctx context.Context, orderID, qty int64, status string) (Order, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Order{}, fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback(ctx)

	o, err := closeOrderTx(ctx, tx, orderID, qty, status)
	if err != nil {
		return Order{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Order{}, fmt.Errorf("commit: %w", err)
	}
	return o, nil
}

// closeOrderTx does the work of closeOrder inside a transaction the caller
// owns (the ledger uses it inside its own transaction).
func closeOrderTx(ctx context.Context, tx pgx.Tx, orderID, qty int64, status string) (Order, error) {
	o, err := scanOrder(tx.QueryRow(ctx,
		`SELECT `+orderColumns+` FROM orders WHERE id = $1 FOR UPDATE`, orderID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Order{}, ErrNotFound
	}
	if err != nil {
		return Order{}, fmt.Errorf("lock order: %w", err)
	}
	if !o.IsOpen() {
		return Order{}, ErrOrderNotOpen
	}
	if qty < 0 {
		qty = o.Quantity - o.FilledQty
	}

	var releasedPaise int64
	if o.Side == SideBuy {
		// Each unfilled share had (order price) blocked, so release exactly that.
		releasedPaise = o.PricePaise * qty
		_, err = tx.Exec(ctx,
			`UPDATE accounts
			 SET available_paise = available_paise + $2,
			     blocked_paise   = blocked_paise - $2,
			     updated_at      = now()
			 WHERE user_id = $1`,
			o.UserID, releasedPaise,
		)
	} else {
		_, err = tx.Exec(ctx,
			`UPDATE holdings
			 SET available_qty = available_qty + $3,
			     blocked_qty   = blocked_qty - $3
			 WHERE user_id = $1 AND symbol = $2`,
			o.UserID, o.Symbol, qty,
		)
	}
	if err != nil {
		return Order{}, fmt.Errorf("release: %w", err)
	}

	o, err = scanOrder(tx.QueryRow(ctx,
		`UPDATE orders
		 SET status = $2, blocked_paise = blocked_paise - $3, updated_at = now()
		 WHERE id = $1
		 RETURNING `+orderColumns,
		orderID, status, releasedPaise,
	))
	if err != nil {
		return Order{}, fmt.Errorf("update order: %w", err)
	}
	return o, nil
}

func (s *Store) OrderByID(ctx context.Context, id int64) (Order, error) {
	o, err := scanOrder(s.pool.QueryRow(ctx, `SELECT `+orderColumns+` FROM orders WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Order{}, ErrNotFound
	}
	if err != nil {
		return Order{}, fmt.Errorf("get order: %w", err)
	}
	return o, nil
}

// ListOrders returns a user's orders, newest first. status "" means all.
func (s *Store) ListOrders(ctx context.Context, userID int64, status string, limit, offset int) ([]Order, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT `+orderColumns+` FROM orders
		 WHERE user_id = $1 AND ($2 = '' OR status = $2)
		 ORDER BY created_at DESC, id DESC
		 LIMIT $3 OFFSET $4`,
		userID, status, limit, offset,
	)
	if err != nil {
		return nil, fmt.Errorf("list orders: %w", err)
	}
	return collectOrders(rows)
}

// OpenLimitOrders returns every LIMIT order still waiting in a book, oldest
// first. Used on startup to rebuild the order books.
func (s *Store) OpenLimitOrders(ctx context.Context) ([]Order, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT `+orderColumns+` FROM orders
		 WHERE type = 'LIMIT' AND status IN ('OPEN', 'PARTIALLY_FILLED')
		 ORDER BY created_at, id`,
	)
	if err != nil {
		return nil, fmt.Errorf("open orders: %w", err)
	}
	return collectOrders(rows)
}

func collectOrders(rows pgx.Rows) ([]Order, error) {
	orders, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Order, error) {
		return scanOrder(row)
	})
	if err != nil {
		return nil, fmt.Errorf("scan orders: %w", err)
	}
	return orders, nil
}
