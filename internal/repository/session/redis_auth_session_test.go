package session_repo

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Neratus/geoguide/internal/domain/interfaces"
	"github.com/Neratus/geoguide/internal/pkg/security"
	"github.com/go-redis/redis/v8"
	"github.com/google/uuid"
)

func testAuthSessionRepo(t *testing.T) (*RedisSessionRepo, context.Context) {
	t.Helper()
	addr := os.Getenv("GEOGUIDE_TEST_REDIS_ADDR")
	if addr == "" {
		t.Skip("set GEOGUIDE_TEST_REDIS_ADDR to an isolated test Redis")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	client := redis.NewClient(&redis.Options{Addr: addr})
	t.Cleanup(func() { _ = client.Close() })
	if err := client.Ping(ctx).Err(); err != nil {
		t.Fatal(err)
	}
	return NewSessionRepoWithClient(client), ctx
}

func newRedisAuthSession(t *testing.T, r *RedisSessionRepo, ctx context.Context) interfaces.AuthSession {
	t.Helper()
	sid, err := security.NewSessionID()
	if err != nil {
		t.Fatal(err)
	}
	session := interfaces.AuthSession{ID: sid, UserID: uuid.New(), Role: "USER", AuthVersion: 1, ExpiresAt: time.Now().UTC().Add(time.Minute)}
	if err := r.CreateAuthSession(ctx, session, strings.Repeat("a", 64)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.RevokeAuthSession(context.Background(), sid) })
	return session
}

func TestRedisAuthSessionRotateAndReplay(t *testing.T) {
	r, ctx := testAuthSessionRepo(t)
	session := newRedisAuthSession(t, r, ctx)
	a, b, c := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)
	before, err := r.client.PTTL(ctx, authSessionKey(session.ID)).Result()
	if err != nil || before <= 0 {
		t.Fatal("missing session TTL", err)
	}
	if err := r.RotateAuthSession(ctx, session.ID, c, b); !errors.Is(err, interfaces.ErrRefreshRejected) {
		t.Fatalf("unknown token: %v", err)
	}
	if err := r.RotateAuthSession(ctx, session.ID, a, b); err != nil {
		t.Fatal(err)
	}
	after, err := r.client.PTTL(ctx, authSessionKey(session.ID)).Result()
	if err != nil || after <= 0 || after > before {
		t.Fatal("rotation extended the session TTL", err)
	}
	if err := r.RotateAuthSession(ctx, session.ID, a, c); !errors.Is(err, interfaces.ErrRefreshReused) {
		t.Fatalf("replay: %v", err)
	}
	if _, err := r.GetAuthSession(ctx, session.ID); !errors.Is(err, interfaces.ErrAuthSessionMissing) {
		t.Fatalf("session not revoked: %v", err)
	}
}

func TestRedisAuthSessionConcurrentReplay(t *testing.T) {
	r, ctx := testAuthSessionRepo(t)
	session := newRedisAuthSession(t, r, ctx)
	old := strings.Repeat("a", 64)
	results := make(chan error, 2)
	var wg sync.WaitGroup
	for _, next := range []string{strings.Repeat("b", 64), strings.Repeat("c", 64)} {
		wg.Add(1)
		go func(next string) { defer wg.Done(); results <- r.RotateAuthSession(ctx, session.ID, old, next) }(next)
	}
	wg.Wait()
	close(results)
	success, reuse := 0, 0
	for err := range results {
		switch {
		case err == nil:
			success++
		case errors.Is(err, interfaces.ErrRefreshReused):
			reuse++
		default:
			t.Fatal(err)
		}
	}
	if success != 1 || reuse != 1 {
		t.Fatalf("success=%d replay=%d", success, reuse)
	}
	if _, err := r.GetAuthSession(ctx, session.ID); !errors.Is(err, interfaces.ErrAuthSessionMissing) {
		t.Fatal("session was not revoked", err)
	}
}

func TestRedisAuthSessionLogoutWithRefresh(t *testing.T) {
	r, ctx := testAuthSessionRepo(t)
	session := newRedisAuthSession(t, r, ctx)
	if err := r.RevokeByRefreshDigest(ctx, session.ID, strings.Repeat("b", 64)); !errors.Is(err, interfaces.ErrRefreshRejected) {
		t.Fatal("unknown token revoked session", err)
	}
	if _, err := r.GetAuthSession(ctx, session.ID); err != nil {
		t.Fatal(err)
	}
	if err := r.RevokeByRefreshDigest(ctx, session.ID, strings.Repeat("a", 64)); err != nil {
		t.Fatal(err)
	}
	if _, err := r.GetAuthSession(ctx, session.ID); !errors.Is(err, interfaces.ErrAuthSessionMissing) {
		t.Fatal("session still valid", err)
	}
}
