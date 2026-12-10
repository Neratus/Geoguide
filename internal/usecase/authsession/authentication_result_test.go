package authsession

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Neratus/geoguide/internal/domain/interfaces"
)

type changeRepoStub struct {
	interfaces.PasswordChangeRepository
	state   *accountStub
	issued  int
	binding interfaces.PasswordChangeBinding
}

func (r *changeRepoStub) CreatePasswordChange(_ context.Context, _ [32]byte, binding interfaces.PasswordChangeBinding, validate func(interfaces.AuthAccountState, time.Time) error) (time.Time, error) {
	now := time.Now()
	if err := validate(r.state.state, now); err != nil {
		return time.Time{}, err
	}
	r.issued++
	r.binding = binding
	return now.Add(5 * time.Minute), nil
}

func TestAuthenticationContinuation(t *testing.T) {
	ctx := context.Background()
	s, a := testService(t)
	policy, err := ParsePasswordPolicy("24h")
	if err != nil {
		t.Fatal(err)
	}
	s.passwordPolicy = policy
	r := &changeRepoStub{state: a}
	s.passwordChanges = r
	a.state.PasswordChangedAt = time.Now()
	res, err := s.CompleteAuthentication(ctx, a.state.UserID, 1, false)
	if err != nil || res.Tokens.AccessToken == "" || res.PasswordChange != nil || r.issued != 0 {
		t.Fatal("normal authentication did not return only tokens")
	}
	a.state.PasswordChangedAt = time.Now().Add(-25 * time.Hour)
	a.state.TwoFactorEnabled = true
	if _, err := s.CompleteAuthentication(ctx, a.state.UserID, 1, false); !errors.Is(err, ErrUnauthorized) {
		t.Fatal("missing factor accepted", err)
	}
	if _, err := s.CompleteAuthentication(ctx, a.state.UserID, 2, true); !errors.Is(err, ErrUnauthorized) {
		t.Fatal("stale version accepted", err)
	}
	if r.issued != 0 {
		t.Fatal("proof issued for invalid credentials")
	}
	res, err = s.CompleteAuthentication(ctx, a.state.UserID, 1, true)
	if err != nil || res.PasswordChange == nil || len(res.PasswordChange.Secret) != 43 || res.Tokens.AccessToken != "" || res.Tokens.RefreshToken != "" {
		t.Fatal("due authentication did not return only proof")
	}
	if r.issued != 1 || r.binding.Intent != interfaces.PasswordChangeDue || r.binding.SessionID != "" {
		t.Fatal("invalid proof binding")
	}
}
