package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/Srinithi1509/stock-exchange-sim/internal/engine"
	"github.com/Srinithi1509/stock-exchange-sim/internal/store"
)

// Upper limits keep price × quantity far below the int64 maximum (no overflow).
const (
	maxQuantity   = 1_000_000
	maxPricePaise = 10_000_000_000 // ₹10 crore per share
)

var sides = map[string]engine.Side{store.SideBuy: engine.Buy, store.SideSell: engine.Sell}
var orderTypes = map[string]engine.OrderType{store.TypeLimit: engine.Limit, store.TypeMarket: engine.Market}

type placeOrderRequest struct {
	Symbol     string `json:"symbol"`
	Side       string `json:"side"`
	Type       string `json:"type"`
	PricePaise int64  `json:"price_paise"` // leave out for MARKET orders
	Quantity   int64  `json:"quantity"`
}

// POST /api/v1/orders
//
// Flow: validate → block funds/shares + insert order (one DB transaction)
// → send to the engine → reply 201 straight away (we don't wait for matching).
func (s *Server) placeOrder(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID := userIDFrom(ctx)

	var req placeOrderRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}

	// 1. Validate input.
	sym, ok := s.bySym[req.Symbol]
	if !ok || !sym.IsActive {
		writeError(w, http.StatusBadRequest, "UNKNOWN_SYMBOL", fmt.Sprintf("symbol %q is not tradable", req.Symbol))
		return
	}
	side, ok := sides[req.Side]
	if !ok {
		writeError(w, http.StatusBadRequest, "INVALID_SIDE", "side must be BUY or SELL")
		return
	}
	orderType, ok := orderTypes[req.Type]
	if !ok {
		writeError(w, http.StatusBadRequest, "INVALID_TYPE", "type must be LIMIT or MARKET")
		return
	}
	if req.Quantity <= 0 || req.Quantity > maxQuantity {
		writeError(w, http.StatusBadRequest, "INVALID_QUANTITY", fmt.Sprintf("quantity must be 1 to %d", maxQuantity))
		return
	}

	price := req.PricePaise
	if orderType == engine.Limit {
		if price <= 0 || price > maxPricePaise || price%sym.TickSizePaise != 0 {
			writeError(w, http.StatusBadRequest, "INVALID_PRICE",
				fmt.Sprintf("price_paise must be positive and a multiple of the tick size (%d paise)", sym.TickSizePaise))
			return
		}
	} else {
		if price != 0 {
			writeError(w, http.StatusBadRequest, "INVALID_PRICE", "do not send price_paise for MARKET orders")
			return
		}
		// MARKET → protection price from the last traded price (±pct%).
		snap, err := s.engine.Snapshot(ctx, sym.Symbol, 0)
		if err != nil {
			engineError(w, r, err)
			return
		}
		price = engine.ProtectionPrice(side, snap.LastPricePaise, sym.TickSizePaise, s.opts.MarketProtectionPct)
	}

	// 2. Block funds/shares and save the order (one transaction).
	order, err := s.store.PlaceOrder(ctx, store.NewOrder{
		UserID: userID, Symbol: sym.Symbol, Side: req.Side, Type: req.Type,
		PricePaise: price, Quantity: req.Quantity,
	})
	switch {
	case errors.Is(err, store.ErrInsufficientFunds):
		writeError(w, http.StatusBadRequest, "INSUFFICIENT_FUNDS",
			"Available balance is lower than required "+rupees(price*req.Quantity))
		return
	case errors.Is(err, store.ErrInsufficientShares):
		writeError(w, http.StatusBadRequest, "INSUFFICIENT_SHARES",
			fmt.Sprintf("You do not have %d available shares of %s", req.Quantity, sym.Symbol))
		return
	case err != nil:
		serverError(w, r, err)
		return
	}

	// 3. Hand the order to the engine.
	err = s.engine.Place(ctx, sym.Symbol, engine.Order{
		ID: order.ID, UserID: userID, Side: side, Type: orderType,
		PricePaise: price, Quantity: req.Quantity,
	})
	if err != nil {
		// The DB has the order but the engine does not. Undo it so the
		// user's money is not stuck. WithoutCancel: finish even if the
		// client has disconnected.
		if _, rejErr := s.store.RejectOrder(context.WithoutCancel(ctx), order.ID); rejErr != nil {
			slog.Error("reject order after engine failure", "order_id", order.ID, "err", rejErr)
		}
		engineError(w, r, err)
		return
	}

	slog.Info("order accepted", "request_id", requestIDFrom(ctx), "user_id", userID,
		"order_id", order.ID, "symbol", sym.Symbol, "side", req.Side, "type", req.Type)
	writeJSON(w, http.StatusCreated, map[string]any{"order_id": order.ID, "status": order.Status})
}

// DELETE /api/v1/orders/{id}
func (s *Server) cancelOrder(w http.ResponseWriter, r *http.Request) {
	userID := userIDFrom(r.Context())
	orderID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ID", "order id must be a number")
		return
	}

	order, err := s.store.OrderByID(r.Context(), orderID)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "ORDER_NOT_FOUND", "order not found")
		return
	}
	if err != nil {
		serverError(w, r, err)
		return
	}
	if order.UserID != userID {
		writeError(w, http.StatusForbidden, "FORBIDDEN", "this is not your order")
		return
	}
	if !order.IsOpen() {
		writeError(w, http.StatusConflict, "ORDER_NOT_OPEN", "order is already "+order.Status)
		return
	}

	// Once the engine removes the order, we MUST also update the DB, or the
	// funds stay blocked. So we don't let a client disconnect stop us halfway;
	// a timeout still protects us if the engine never answers.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
	defer cancel()

	c, err := s.engine.Cancel(ctx, order.Symbol, order.ID)
	if errors.Is(err, engine.ErrOrderNotFound) {
		writeError(w, http.StatusConflict, "ORDER_NOT_OPEN", "order is no longer in the book (it may have just filled)")
		return
	}
	if err != nil {
		engineError(w, r, err)
		return
	}

	updated, err := s.store.CancelOrder(ctx, order.ID, c.Remaining)
	if err != nil {
		serverError(w, r, fmt.Errorf("engine cancelled order %d but DB update failed: %w", order.ID, err))
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

var validStatuses = map[string]bool{
	"": true, store.StatusOpen: true, store.StatusPartiallyFilled: true,
	store.StatusFilled: true, store.StatusCancelled: true, store.StatusRejected: true,
}

// GET /api/v1/orders?status=OPEN&limit=50&offset=0
func (s *Server) listOrders(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	status := q.Get("status")
	if !validStatuses[status] {
		writeError(w, http.StatusBadRequest, "INVALID_STATUS", "unknown status filter")
		return
	}
	limit, err1 := intParam(q.Get("limit"), 50)
	offset, err2 := intParam(q.Get("offset"), 0)
	if err1 != nil || err2 != nil || limit < 1 || limit > 200 || offset < 0 {
		writeError(w, http.StatusBadRequest, "INVALID_PAGINATION", "limit must be 1-200 and offset >= 0")
		return
	}

	orders, err := s.store.ListOrders(r.Context(), userIDFrom(r.Context()), status, limit, offset)
	if err != nil {
		serverError(w, r, err)
		return
	}
	if orders == nil {
		orders = []store.Order{} // JSON [] instead of null
	}
	writeJSON(w, http.StatusOK, map[string]any{"orders": orders, "limit": limit, "offset": offset})
}

// GET /api/v1/trades?limit=50&offset=0
func (s *Server) listTrades(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, err1 := intParam(q.Get("limit"), 50)
	offset, err2 := intParam(q.Get("offset"), 0)
	if err1 != nil || err2 != nil || limit < 1 || limit > 200 || offset < 0 {
		writeError(w, http.StatusBadRequest, "INVALID_PAGINATION", "limit must be 1-200 and offset >= 0")
		return
	}
	trades, err := s.store.ListTrades(r.Context(), userIDFrom(r.Context()), limit, offset)
	if err != nil {
		serverError(w, r, err)
		return
	}
	if trades == nil {
		trades = []store.UserTrade{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"trades": trades, "limit": limit, "offset": offset})
}

// intParam parses a query value, returning def when it is empty.
func intParam(v string, def int) (int, error) {
	if v == "" {
		return def, nil
	}
	return strconv.Atoi(v)
}
