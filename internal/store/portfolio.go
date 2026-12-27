package store

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

type Symbol struct {
	Symbol              string `json:"symbol"`
	Name                string `json:"name"`
	TickSizePaise       int64  `json:"tick_size_paise"`
	ReferencePricePaise int64  `json:"reference_price_paise"`
	IsActive            bool   `json:"is_active"`
}

func (s *Store) Symbols(ctx context.Context) ([]Symbol, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT symbol, name, tick_size_paise, reference_price_paise, is_active
		 FROM symbols ORDER BY symbol`)
	if err != nil {
		return nil, fmt.Errorf("list symbols: %w", err)
	}
	symbols, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Symbol, error) {
		var sym Symbol
		err := row.Scan(&sym.Symbol, &sym.Name, &sym.TickSizePaise, &sym.ReferencePricePaise, &sym.IsActive)
		return sym, err
	})
	if err != nil {
		return nil, fmt.Errorf("scan symbols: %w", err)
	}
	return symbols, nil
}

type Holding struct {
	Symbol        string `json:"symbol"`
	AvailableQty  int64  `json:"available_qty"`
	BlockedQty    int64  `json:"blocked_qty"`
	AvgPricePaise int64  `json:"avg_price_paise"`
}

type Portfolio struct {
	AvailablePaise int64     `json:"available_paise"`
	BlockedPaise   int64     `json:"blocked_paise"`
	Holdings       []Holding `json:"holdings"`
}

func (s *Store) Portfolio(ctx context.Context, userID int64) (Portfolio, error) {
	var p Portfolio
	err := s.pool.QueryRow(ctx,
		`SELECT available_paise, blocked_paise FROM accounts WHERE user_id = $1`, userID,
	).Scan(&p.AvailablePaise, &p.BlockedPaise)
	if err != nil {
		return Portfolio{}, fmt.Errorf("get account: %w", err)
	}

	rows, err := s.pool.Query(ctx,
		`SELECT symbol, available_qty, blocked_qty, avg_price_paise
		 FROM holdings
		 WHERE user_id = $1 AND (available_qty > 0 OR blocked_qty > 0)
		 ORDER BY symbol`, userID)
	if err != nil {
		return Portfolio{}, fmt.Errorf("list holdings: %w", err)
	}
	p.Holdings, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (Holding, error) {
		var h Holding
		err := row.Scan(&h.Symbol, &h.AvailableQty, &h.BlockedQty, &h.AvgPricePaise)
		return h, err
	})
	if err != nil {
		return Portfolio{}, fmt.Errorf("scan holdings: %w", err)
	}
	if p.Holdings == nil {
		p.Holdings = []Holding{} // JSON [] instead of null
	}
	return p, nil
}
