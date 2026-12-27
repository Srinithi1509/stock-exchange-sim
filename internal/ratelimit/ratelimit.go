// Package ratelimit limits how many orders a user can send per second,
// using Redis so the limit is shared by every copy of the exchange.
package ratelimit

import (
	"context"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

// Limiter is a "fixed window" counter: one Redis key per user per second.
//
//	key "ratelimit:orders:42:1767000000"  →  INCR → 1, 2, 3 ...
//
// If the count goes above the limit within that second, the order is refused.
// The key expires after 2 seconds, so Redis cleans up by itself.
type Limiter struct {
	rdb   *redis.Client
	limit int64
	now   func() time.Time // replaced in tests
}

func New(rdb *redis.Client, perSecond int64) *Limiter {
	return &Limiter{rdb: rdb, limit: perSecond, now: time.Now}
}

// Allow counts one request for the user and reports whether it is within the limit.
func (l *Limiter) Allow(ctx context.Context, userID int64) (bool, error) {
	key := fmt.Sprintf("ratelimit:orders:%d:%d", userID, l.now().Unix())

	// MULTI/EXEC: INCR and EXPIRE run together as one step.
	var count *redis.IntCmd
	_, err := l.rdb.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		count = pipe.Incr(ctx, key)
		pipe.Expire(ctx, key, 2*time.Second)
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("rate limit: %w", err)
	}
	return count.Val() <= l.limit, nil
}
