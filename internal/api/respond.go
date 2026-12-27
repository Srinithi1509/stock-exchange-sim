package api

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
)

// writeJSON sends v as a JSON response with the given status code.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Error("write response", "err", err)
	}
}

// errorBody is our one error format:
// { "error": { "code": "INSUFFICIENT_FUNDS", "message": "..." } }
type errorBody struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	var body errorBody
	body.Error.Code = code
	body.Error.Message = message
	writeJSON(w, status, body)
}

// serverError logs the real error but tells the client nothing internal.
func serverError(w http.ResponseWriter, r *http.Request, err error) {
	slog.Error("internal error", "request_id", requestIDFrom(r.Context()), "path", r.URL.Path, "err", err)
	writeError(w, http.StatusInternalServerError, "INTERNAL", "something went wrong")
}

// decodeJSON reads the request body into dst.
// It limits the body to 1 MB and rejects unknown fields (catches typos like "qty").
func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	return nil
}

// rupees formats paise for messages: 3500050 → "₹35000.50".
func rupees(paise int64) string {
	return fmt.Sprintf("₹%d.%02d", paise/100, paise%100)
}
