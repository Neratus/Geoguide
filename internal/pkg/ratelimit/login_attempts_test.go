package ratelimiter

import (
	"context"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-redis/redis/v8"
)

func TestLoginAttemptReservationIntegration(t *testing.T) {
	addr := os.Getenv("GEOGUIDE_TEST_REDIS_ADDR")
	if addr == "" {
		t.Skip("set GEOGUIDE_TEST_REDIS_ADDR to a dedicated test Redis")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client := redis.NewClient(&redis.Options{Addr: addr})
	defer client.Close()
	if err := client.Ping(ctx).Err(); err != nil {
		t.Fatal(err)
	}
	rl := &RateLimiter{client: client}
	key := fmt.Sprintf("test:geoguide:login:%d", time.Now().UnixNano())
	defer client.Del(context.Background(), key)
	const limit = 5
	var accepted int32
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, allowed, err := rl.ReserveLoginAttempt(ctx, key, limit, time.Minute)
			if err != nil {
				t.Error(err)
				return
			}
			if allowed {
				atomic.AddInt32(&accepted, 1)
			}
		}()
	}
	wg.Wait()
	if accepted != limit {
		t.Fatalf("accepted %d; want %d", accepted, limit)
	}
	if err := rl.ReleaseLoginAttempt(ctx, key, "nonexistent"); err != nil {
		t.Fatal(err)
	}
	if _, allowed, err := rl.ReserveLoginAttempt(ctx, key, limit, time.Minute); err != nil || allowed {
		t.Fatalf("foreign token released a reservation: %v %v", allowed, err)
	}
	if err := client.Del(ctx, key).Err(); err != nil {
		t.Fatal(err)
	}
	token, allowed, err := rl.ReserveLoginAttempt(ctx, key, 1, time.Minute)
	if err != nil || !allowed {
		t.Fatalf("reserve: %v %v", allowed, err)
	}
	if err := rl.ReleaseLoginAttempt(ctx, key, token); err != nil {
		t.Fatal(err)
	}
	if _, allowed, err := rl.ReserveLoginAttempt(ctx, key, 1, time.Minute); err != nil || !allowed {
		t.Fatalf("success did not release its own reservation: %v %v", allowed, err)
	}
}
