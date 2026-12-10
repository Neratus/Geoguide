package authsession

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestPasswordExpiryRejectsAllSessionPaths(t *testing.T) {
	ctx := context.Background()
	s, a := testService(t)
	policy, err := ParsePasswordPolicy("24h")
	if err != nil {
		t.Fatal(err)
	}
	s.passwordPolicy = policy
	a.state.PasswordChangedAt = time.Now()
	tokens, err := s.Issue(ctx, a.state.UserID, 1, false)
	if err != nil {
		t.Fatal(err)
	}
	a.state.PasswordChangedAt = time.Now().Add(-25 * time.Hour)
	if _, err := s.Issue(ctx, a.state.UserID, 1, false); !errors.Is(err, ErrPasswordChangeRequired) {
		t.Fatal("issue did not reject due password", err)
	}
	if _, err := s.Authenticate(ctx, tokens.AccessToken); !errors.Is(err, ErrPasswordChangeRequired) {
		t.Fatal("access did not reject due password", err)
	}
	if _, err := s.Refresh(ctx, tokens.RefreshToken); !errors.Is(err, ErrPasswordChangeRequired) {
		t.Fatal("refresh did not reject due password", err)
	}
	if err := s.LogoutWithRefresh(ctx, tokens.RefreshToken); err != nil {
		t.Fatal("logout failed", err)
	}
}
