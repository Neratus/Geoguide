package ratelimiter

import (
	"context"
	"fmt"
	"time"

	config "github.com/Neratus/geoguide/internal/repository/config"
	"github.com/go-redis/redis/v8"
)

type RateLimiter struct {
	client *redis.Client
}

var allowScript = redis.NewScript(`
	local count = redis.call("INCR", KEYS[1])

	if count == 1 or redis.call("PTTL", KEYS[1]) < 0 then
		redis.call("PEXPIRE", KEYS[1], ARGV[1])
	end

	return count
`)

func NewRateLimiter(
	cfg *config.Config,
) (*RateLimiter, error) {
	addr := fmt.Sprintf("%s:%d", cfg.Database.Redis.Host, cfg.Database.Redis.Port)

	client := redis.NewClient(&redis.Options{
		Addr:     addr,
		Password: cfg.Database.Redis.Password,
		DB:       cfg.Database.Redis.DB,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := client.Ping(ctx).Err(); err != nil {
		_ = client.Close()

		return nil, fmt.Errorf("connect rate limiter to redis: %w", err)
	}

	return &RateLimiter{
		client: client,
	}, nil
}

func (rl *RateLimiter) Allow(
	ctx context.Context,
	key string,
	limit int,
	window time.Duration,
) (bool, error) {
	if key == "" {
		return false, fmt.Errorf("rate limiter key is empty")
	}

	if limit <= 0 {
		return false, fmt.Errorf("rate limiter limit must be positive")
	}

	if window.Milliseconds() <= 0 {
		return false, fmt.Errorf("rate limiter window must be positive")
	}

	count, err := allowScript.Run(
		ctx,
		rl.client,
		[]string{key},
		window.Milliseconds(),
	).Int64()

	if err != nil {
		return false, fmt.Errorf("execute rate limiter: %w", err)
	}

	return count <= int64(limit), nil
}
