package session_repo

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/Neratus/geoguide/internal/domain/interfaces"
	"github.com/Neratus/geoguide/internal/pkg/security"
	"github.com/go-redis/redis/v8"
)

const maxSessionRotations = 2048

var _ interfaces.AuthSessionRepository = (*RedisSessionRepo)(nil)

func authSessionKey(id string) string { return "auth:session:v1:" + id }

var createAuthSessionScript = redis.NewScript(`
if redis.call('EXISTS', KEYS[1]) == 1 then return 0 end
local now = redis.call('TIME')
local ms = tonumber(now[1]) * 1000 + math.floor(tonumber(now[2])/1000)
if tonumber(ARGV[3]) <= ms then return 0 end
redis.call('HSET', KEYS[1], 'session', ARGV[1], 'current', ARGV[2], 'rotations', 0)
redis.call('PEXPIREAT', KEYS[1], ARGV[3])
return 1
`)

var rotateAuthSessionScript = redis.NewScript(`
local current = redis.call('HGET', KEYS[1], 'current')
if not current then return 0 end
if current ~= ARGV[1] then
    if redis.call('HEXISTS', KEYS[1], 'used:' .. ARGV[1]) == 1 then
        redis.call('DEL', KEYS[1])
        return -1
    end
    return -2
end
local rotations = tonumber(redis.call('HGET', KEYS[1], 'rotations'))
if rotations >= tonumber(ARGV[3]) then
    redis.call('DEL', KEYS[1])
    return -3
end
redis.call('HSET', KEYS[1], 'used:' .. current, '1', 'current', ARGV[2], 'rotations', rotations + 1)
return 1
`)

func (r *RedisSessionRepo) CreateAuthSession(ctx context.Context, session interfaces.AuthSession, refreshDigest string) error {
	if !security.ValidSessionID(session.ID) || len(refreshDigest) != 64 || !session.ExpiresAt.After(time.Now()) {
		return interfaces.ErrRefreshRejected
	}
	data, err := json.Marshal(session)
	if err != nil {
		return err
	}
	result, err := createAuthSessionScript.Run(ctx, r.client, []string{authSessionKey(session.ID)}, data, refreshDigest, session.ExpiresAt.UnixMilli()).Int64()
	if err != nil {
		return err
	}
	if result != 1 {
		return errors.New("cannot create auth session")
	}
	return nil
}

func (r *RedisSessionRepo) GetAuthSession(ctx context.Context, id string) (interfaces.AuthSession, error) {
	if !security.ValidSessionID(id) {
		return interfaces.AuthSession{}, interfaces.ErrAuthSessionMissing
	}
	data, err := r.client.HGet(ctx, authSessionKey(id), "session").Bytes()
	if errors.Is(err, redis.Nil) {
		return interfaces.AuthSession{}, interfaces.ErrAuthSessionMissing
	}
	if err != nil {
		return interfaces.AuthSession{}, err
	}
	var session interfaces.AuthSession
	if err := json.Unmarshal(data, &session); err != nil {
		return interfaces.AuthSession{}, err
	}
	if session.ID != id || !session.ExpiresAt.After(time.Now()) {
		return interfaces.AuthSession{}, interfaces.ErrAuthSessionMissing
	}
	return session, nil
}

func (r *RedisSessionRepo) RotateAuthSession(ctx context.Context, id, oldDigest, newDigest string) error {
	if !security.ValidSessionID(id) || len(oldDigest) != 64 || len(newDigest) != 64 || oldDigest == newDigest {
		return interfaces.ErrRefreshRejected
	}
	result, err := rotateAuthSessionScript.Run(ctx, r.client, []string{authSessionKey(id)}, oldDigest, newDigest, maxSessionRotations).Int64()
	if err != nil {
		return err
	}
	switch result {
	case 1:
		return nil
	case 0:
		return interfaces.ErrAuthSessionMissing
	case -1:
		return interfaces.ErrRefreshReused
	case -2:
		return interfaces.ErrRefreshRejected
	case -3:
		return interfaces.ErrAuthSessionRotationLimit
	default:
		return errors.New("unexpected session rotation result")
	}
}

func (r *RedisSessionRepo) RevokeAuthSession(ctx context.Context, id string) error {
	if !security.ValidSessionID(id) {
		return interfaces.ErrAuthSessionMissing
	}
	return r.client.Del(ctx, authSessionKey(id)).Err()
}

var revokeByRefreshScript = redis.NewScript(`
local current = redis.call('HGET', KEYS[1], 'current')
if not current then return 0 end
if current ~= ARGV[1] and redis.call('HEXISTS', KEYS[1], 'used:' .. ARGV[1]) == 0 then return -1 end
redis.call('DEL', KEYS[1])
return 1
`)

func (r *RedisSessionRepo) RevokeByRefreshDigest(ctx context.Context, id, digest string) error {
	if !security.ValidSessionID(id) || len(digest) != 64 {
		return interfaces.ErrRefreshRejected
	}
	result, err := revokeByRefreshScript.Run(ctx, r.client, []string{authSessionKey(id)}, digest).Int64()
	if err != nil {
		return err
	}
	if result == -1 {
		return interfaces.ErrRefreshRejected
	}
	if result != 0 && result != 1 {
		return errors.New("unexpected session revocation result")
	}
	return nil
}
