package ratelimit

import (
	"context"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

// Needs Redis running (docker compose up -d).
func TestAllow(t *testing.T) {
	rdb := redis.NewClient(&redis.Options{Addr: "localhost:6379"})
	defer rdb.Close()
	ctx := context.Background()
	if err := rdb.Ping(ctx).Err(); err != nil {
		t.Skipf("Redis not available (start it with: docker compose up -d): %v", err)
	}

	l := New(rdb, 3)
	second := time.Unix(1_800_000_000, 0)
	l.now = func() time.Time { return second } // freeze the clock so the window never changes mid-test
	user := rand.Int64N(1 << 40)               // random so old keys from earlier runs don't interfere
	other := user + 1

	for i := 1; i <= 3; i++ {
		if ok, err := l.Allow(ctx, user); err != nil || !ok {
			t.Fatalf("request %d: ok=%v err=%v, want allowed", i, ok, err)
		}
	}
	if ok, _ := l.Allow(ctx, user); ok {
		t.Error("request 4 in the same second was allowed, want refused")
	}
	if ok, _ := l.Allow(ctx, other); !ok {
		t.Error("another user was refused, limits must be per user")
	}

	second = second.Add(time.Second) // next window
	if ok, _ := l.Allow(ctx, user); !ok {
		t.Error("first request in a new second was refused")
	}
}
