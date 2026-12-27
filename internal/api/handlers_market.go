package api

import (
	"net/http"
)

type symbolResponse struct {
	Symbol         string `json:"symbol"`
	Name           string `json:"name"`
	TickSizePaise  int64  `json:"tick_size_paise"`
	LastPricePaise int64  `json:"last_price_paise"`
}

// GET /api/v1/symbols
func (s *Server) listSymbols(w http.ResponseWriter, r *http.Request) {
	out := make([]symbolResponse, 0, len(s.symbols))
	for _, sym := range s.symbols {
		if !sym.IsActive {
			continue
		}
		snap, err := s.engine.Snapshot(r.Context(), sym.Symbol, 0) // depth 0: we only want the last price
		if err != nil {
			engineError(w, r, err)
			return
		}
		out = append(out, symbolResponse{
			Symbol: sym.Symbol, Name: sym.Name,
			TickSizePaise: sym.TickSizePaise, LastPricePaise: snap.LastPricePaise,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"symbols": out})
}

// GET /api/v1/orderbook/{symbol}?depth=10
func (s *Server) orderBook(w http.ResponseWriter, r *http.Request) {
	sym, ok := s.bySym[r.PathValue("symbol")]
	if !ok {
		writeError(w, http.StatusNotFound, "UNKNOWN_SYMBOL", "unknown symbol")
		return
	}
	depth, err := intParam(r.URL.Query().Get("depth"), 10)
	if err != nil || depth < 1 || depth > 50 {
		writeError(w, http.StatusBadRequest, "INVALID_DEPTH", "depth must be 1 to 50")
		return
	}
	snap, err := s.engine.Snapshot(r.Context(), sym.Symbol, depth)
	if err != nil {
		engineError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

// GET /api/v1/symbols/{symbol}/trades?limit=100
// The latest trades of one symbol, newest first, for everyone (no user
// IDs). The UI draws its price chart from these.
func (s *Server) marketTrades(w http.ResponseWriter, r *http.Request) {
	sym, ok := s.bySym[r.PathValue("symbol")]
	if !ok {
		writeError(w, http.StatusNotFound, "UNKNOWN_SYMBOL", "unknown symbol")
		return
	}
	limit, err := intParam(r.URL.Query().Get("limit"), 100)
	if err != nil || limit < 1 || limit > 200 {
		writeError(w, http.StatusBadRequest, "INVALID_PAGINATION", "limit must be 1-200")
		return
	}
	trades, err := s.store.RecentTrades(r.Context(), sym.Symbol, limit)
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"trades": trades})
}

// GET /api/v1/portfolio
func (s *Server) portfolio(w http.ResponseWriter, r *http.Request) {
	p, err := s.store.Portfolio(r.Context(), userIDFrom(r.Context()))
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}
