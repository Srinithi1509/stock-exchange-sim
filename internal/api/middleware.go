package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

// Middleware is a function that wraps a handler to run code before/after it,
// like a security guard at a building entrance: every request passes it first.

// Context keys. Using our own unexported types means no other package can
// accidentally use the same key.
type requestIDKey struct{}
type userIDKey struct{}

func requestIDFrom(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey{}).(string)
	return id
}

// userIDFrom returns the logged-in user's ID, set by requireAuth.
func userIDFrom(ctx context.Context) int64 {
	id, _ := ctx.Value(userIDKey{}).(int64)
	return id
}

// statusRecorder remembers the status code a handler wrote, for logging.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

// Unwrap gives access to the real ResponseWriter. The WebSocket library
// (and http.ResponseController) use it to find Hijack, which lets them take
// over the TCP connection. Without it, GET /ws fails with 501.
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// logRequests gives every request an ID and logs one line when it finishes.
func logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		reqID := newRequestID()
		w.Header().Set("X-Request-ID", reqID)
		ctx := context.WithValue(r.Context(), requestIDKey{}, reqID)

		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r.WithContext(ctx))

		slog.Info("http request",
			"request_id", reqID,
			"method", r.Method,
			"path", r.URL.Path,
			"status", rec.status,
			"duration_ms", time.Since(start).Milliseconds(),
		)
	})
}

func newRequestID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// requireAuth checks "Authorization: Bearer <token>". If the token is valid,
// it puts the user ID into the request context and calls the handler.
// Otherwise it answers 401 and the handler never runs.
func (s *Server) requireAuth(next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || token == "" {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "missing bearer token")
			return
		}
		userID, err := s.tokens.Verify(token)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "invalid or expired token")
			return
		}
		ctx := context.WithValue(r.Context(), userIDKey{}, userID)
		next(w, r.WithContext(ctx))
	})
}

// rateLimit refuses an order with 429 when the user sends too many per second.
// If Redis is down we let the request through ("fail open"): a broken
// limiter should not stop all trading.
func (s *Server) rateLimit(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.opts.Limiter == nil {
			next(w, r)
			return
		}
		allowed, err := s.opts.Limiter.Allow(r.Context(), userIDFrom(r.Context()))
		if err != nil {
			slog.Warn("rate limiter unavailable, allowing request", "request_id", requestIDFrom(r.Context()), "err", err)
			next(w, r)
			return
		}
		if !allowed {
			w.Header().Set("Retry-After", "1")
			writeError(w, http.StatusTooManyRequests, "RATE_LIMITED",
				fmt.Sprintf("too many orders: max %d per second", s.opts.RateLimitPerSec))
			return
		}
		next(w, r)
	}
}
