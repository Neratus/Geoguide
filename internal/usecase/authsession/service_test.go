package authsession

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/Neratus/geoguide/internal/domain/interfaces"
	"github.com/Neratus/geoguide/internal/pkg/jwt"
	"github.com/google/uuid"
)

type memorySessions struct {
	session *interfaces.AuthSession
	digest  string
	used    map[string]bool
}

func (m *memorySessions) CreateAuthSession(_ context.Context, session interfaces.AuthSession, digest string) error {
	m.session = &session
	m.digest = digest
	m.used = map[string]bool{}
	return nil
}
func (m *memorySessions) GetAuthSession(_ context.Context, id string) (interfaces.AuthSession, error) {
	if m.session == nil || m.session.ID != id {
		return interfaces.AuthSession{}, interfaces.ErrAuthSessionMissing
	}
	return *m.session, nil
}
func (m *memorySessions) RotateAuthSession(_ context.Context, id, old, next string) error {
	if m.session == nil || m.session.ID != id {
		return interfaces.ErrAuthSessionMissing
	}
	if m.used[old] {
		m.session = nil
		return interfaces.ErrRefreshReused
	}
	if old != m.digest {
		return interfaces.ErrRefreshRejected
	}
	m.used[old] = true
	m.digest = next
	return nil
}
func (m *memorySessions) RevokeAuthSession(_ context.Context, id string) error {
	if m.session != nil && m.session.ID == id {
		m.session = nil
	}
	return nil
}
func (m *memorySessions) RevokeByRefreshDigest(ctx context.Context, id, digest string) error {
	if m.session != nil && m.session.ID == id && digest != m.digest && !m.used[digest] {
		return interfaces.ErrRefreshRejected
	}
	return m.RevokeAuthSession(ctx, id)
}

type accountStub struct {
	state interfaces.AuthAccountState
	err   error
}

func (a *accountStub) GetAuthAccount(_ context.Context, id uuid.UUID) (interfaces.AuthAccountState, error) {
	if a.err != nil {
		return interfaces.AuthAccountState{}, a.err
	}
	if a.state.UserID != id {
		return interfaces.AuthAccountState{}, interfaces.ErrAuthSessionMissing
	}
	return a.state, nil
}

func testService(t *testing.T) (*Service, *accountStub) {
	t.Helper()
	a := &accountStub{state: interfaces.AuthAccountState{UserID: uuid.New(), Role: "USER", AuthVersion: 1, EmailVerified: true}}
	signer, err := jwt.NewAccessSigner(bytes.Repeat([]byte{1}, 32))
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(&memorySessions{}, a, signer)
	if err != nil {
		t.Fatal(err)
	}
	return s, a
}

func TestSessionLifecycle(t *testing.T) {
	ctx := context.Background()
	s, a := testService(t)
	first, err := s.Issue(ctx, a.state.UserID, 1, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Authenticate(ctx, first.AccessToken); err != nil {
		t.Fatal(err)
	}
	second, err := s.Refresh(ctx, first.RefreshToken)
	if err != nil {
		t.Fatal(err)
	}
	if !first.SessionExpiresAt.Equal(second.SessionExpiresAt) || first.RefreshToken == second.RefreshToken {
		t.Fatal("invalid rotation")
	}
	if _, err := s.Refresh(ctx, first.RefreshToken); !errors.Is(err, interfaces.ErrRefreshReused) {
		t.Fatal("replay not rejected", err)
	}
	if _, err := s.Authenticate(ctx, second.AccessToken); !errors.Is(err, interfaces.ErrAuthSessionMissing) {
		t.Fatal("replayed session still accepted", err)
	}
}
func TestSessionRequiresCurrentProof(t *testing.T) {
	ctx := context.Background()
	s, a := testService(t)
	a.state.TwoFactorEnabled = true
	if _, err := s.Issue(ctx, a.state.UserID, 1, false); !errors.Is(err, ErrUnauthorized) {
		t.Fatal("2FA bypass", err)
	}
	if _, err := s.Issue(ctx, a.state.UserID, 2, true); !errors.Is(err, ErrUnauthorized) {
		t.Fatal("invalid version accepted", err)
	}
	tokens, err := s.Issue(ctx, a.state.UserID, 1, true)
	if err != nil {
		t.Fatal(err)
	}
	a.state.AuthVersion++
	if _, err := s.Authenticate(ctx, tokens.AccessToken); !errors.Is(err, ErrUnauthorized) {
		t.Fatal("old access accepted", err)
	}
	if _, err := s.Refresh(ctx, tokens.RefreshToken); !errors.Is(err, ErrUnauthorized) {
		t.Fatal("old refresh accepted", err)
	}
}
func TestSessionFailsClosedAndLogsOut(t *testing.T) {
	ctx := context.Background()
	s, a := testService(t)
	tokens, err := s.Issue(ctx, a.state.UserID, 1, false)
	if err != nil {
		t.Fatal(err)
	}
	a.err = errors.New("database unavailable")
	if _, err := s.Authenticate(ctx, tokens.AccessToken); !errors.Is(err, a.err) {
		t.Fatal("database failure ignored", err)
	}
	if err := s.LogoutWithRefresh(ctx, tokens.RefreshToken); err != nil {
		t.Fatal(err)
	}
	a.err = nil
	if _, err := s.Authenticate(ctx, tokens.AccessToken); !errors.Is(err, interfaces.ErrAuthSessionMissing) {
		t.Fatal("logout failed", err)
	}
}
