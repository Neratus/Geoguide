package ratelimiter

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"time"

	"github.com/go-redis/redis/v8"
)

// A reservation counts until it is released after a correct password, or the window expires.
// A unique field prevents one request from removing another request's reservation.
var reserveLoginScript = redis.NewScript(`
local count = redis.call('HLEN', KEYS[1])
if count > 0 and redis.call('PTTL', KEYS[1]) < 0 then
    redis.call('PEXPIRE', KEYS[1], ARGV[2])
end
if count >= tonumber(ARGV[1]) then
    return 0
end
redis.call('HSET', KEYS[1], ARGV[3], 1)
if count == 0 then
    redis.call('PEXPIRE', KEYS[1], ARGV[2])
end
return 1
`)

func (rl *RateLimiter) ReserveLoginAttempt(ctx context.Context, key string, limit int, window time.Duration) (string, bool, error) {
	if key == "" || limit <= 0 || window.Milliseconds() <= 0 {
		return "", false, errors.New("invalid login attempt limit")
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", false, err
	}
	token := hex.EncodeToString(random[:])
	allowed, err := reserveLoginScript.Run(ctx, rl.client, []string{key}, limit, window.Milliseconds(), token).Int()
	if err != nil {
		return "", false, err
	}
	if allowed != 1 {
		return "", false, nil
	}
	return token, true, nil
}

func (rl *RateLimiter) ReleaseLoginAttempt(ctx context.Context, key, token string) error {
	if key == "" || token == "" {
		return errors.New("invalid login attempt reservation")
	}
	return rl.client.HDel(ctx, key, token).Err()
}
