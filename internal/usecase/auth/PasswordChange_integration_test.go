//go:build postgres

package auth_test

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Neratus/geoguide/internal/domain"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
	"github.com/Neratus/geoguide/internal/mocks/builders"
	"github.com/Neratus/geoguide/internal/pkg/jwt"
	user_repo "github.com/Neratus/geoguide/internal/repository/user"
	"github.com/Neratus/geoguide/internal/usecase/authsession"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/require"
)

func passwordChangeFixture(t *testing.T) (*authsession.Service, uuid.UUID, string) {
	t.Helper()
	ctx := context.Background()
	repo := setupTest(t)
	user := builders.NewUserBuilder().Build()
	require.NoError(t, repo.Save(ctx, user))
	require.NoError(t, repo.UpdateEmailVerified(ctx, user.GetId(), true))
	password := uuid.NewString()
	hash, err := domain.HashNewPassword(password)
	require.NoError(t, err)
	_, err = testPool.Exec(ctx, `UPDATE "User" SET password_hash=$2 WHERE id=$1`, user.GetId(), hash)
	require.NoError(t, err)
	db := stdlib.OpenDB(*testPool.Config().ConnConfig)
	t.Cleanup(func() { _ = db.Close() })
	accounts, err := user_repo.NewPostgresAuthAccountReader(db)
	require.NoError(t, err)
	signer, err := jwt.NewAccessSigner(bytes.Repeat([]byte{7}, 32))
	require.NoError(t, err)
	policy, err := authsession.ParsePasswordPolicy("24h")
	require.NoError(t, err)
	sessions, err := authsession.NewWithPasswordPolicy(testSession, accounts, signer, accounts, policy)
	require.NoError(t, err)
	return sessions, user.GetId(), password
}

func TestPasswordChangeDue_Integration(t *testing.T) {
	ctx := context.Background()
	s, id, old := passwordChangeFixture(t)
	state, err := s.Account(ctx, id)
	require.NoError(t, err)
	require.False(t, state.PasswordChangedAt.IsZero())
	tokens, err := s.Issue(ctx, id, state.AuthVersion, false)
	require.NoError(t, err)
	_, err = testPool.Exec(ctx, `UPDATE "User" SET password_changed_at=clock_timestamp()-interval '2 days' WHERE id=$1`, id)
	require.NoError(t, err)
	_, err = s.Authenticate(ctx, tokens.AccessToken)
	require.ErrorIs(t, err, authsession.ErrPasswordChangeRequired)
	_, err = s.Refresh(ctx, tokens.RefreshToken)
	require.ErrorIs(t, err, authsession.ErrPasswordChangeRequired)
	proof, err := s.IssuePasswordChange(ctx, id, state.AuthVersion, false, "")
	require.NoError(t, err)
	require.ErrorIs(t, s.CompletePasswordChange(ctx, proof.Secret, "short", ""), authsession.ErrPasswordChangeInput)
	require.ErrorIs(t, s.CompletePasswordChange(ctx, proof.Secret, old, ""), authsession.ErrPasswordReuse)
	next := uuid.NewString()
	require.NoError(t, s.CompletePasswordChange(ctx, proof.Secret, next, ""))
	require.ErrorIs(t, s.CompletePasswordChange(ctx, proof.Secret, uuid.NewString(), ""), interfaces.ErrPasswordChangeProof)
	current, err := s.Account(ctx, id)
	require.NoError(t, err)
	require.Greater(t, current.AuthVersion, state.AuthVersion)
	require.True(t, current.PasswordChangedAt.After(time.Now().Add(-time.Minute)))
	require.True(t, domain.ComparePassword(current.PasswordHash, next) == nil, "new password must match")
	require.True(t, domain.ComparePassword(current.PasswordHash, old) != nil, "old password must not match")
	_, err = s.Authenticate(ctx, tokens.AccessToken)
	require.ErrorIs(t, err, authsession.ErrUnauthorized)
	_, err = s.Issue(ctx, id, current.AuthVersion, false)
	require.NoError(t, err)
}

func TestVoluntaryPasswordChangeBinding_Integration(t *testing.T) {
	ctx := context.Background()
	s, id, _ := passwordChangeFixture(t)
	state, err := s.Account(ctx, id)
	require.NoError(t, err)
	first, err := s.Issue(ctx, id, state.AuthVersion, false)
	require.NoError(t, err)
	second, err := s.Issue(ctx, id, state.AuthVersion, false)
	require.NoError(t, err)
	proof, err := s.IssuePasswordChange(ctx, id, state.AuthVersion, false, first.AccessToken)
	require.NoError(t, err)
	next := uuid.NewString()
	require.ErrorIs(t, s.CompletePasswordChange(ctx, proof.Secret, next, ""), interfaces.ErrPasswordChangeProof)
	require.ErrorIs(t, s.CompletePasswordChange(ctx, proof.Secret, next, second.AccessToken), interfaces.ErrPasswordChangeProof)
	require.NoError(t, s.CompletePasswordChange(ctx, proof.Secret, next, first.AccessToken))
	for _, token := range []authsession.Tokens{first, second} {
		_, err = s.Authenticate(ctx, token.AccessToken)
		require.ErrorIs(t, err, authsession.ErrUnauthorized)
		_, err = s.Refresh(ctx, token.RefreshToken)
		require.ErrorIs(t, err, authsession.ErrUnauthorized)
	}
}

func TestPasswordChangeConcurrentAndStale_Integration(t *testing.T) {
	ctx := context.Background()
	s, id, _ := passwordChangeFixture(t)
	_, err := testPool.Exec(ctx, `UPDATE "User" SET password_changed_at=clock_timestamp()-interval '2 days' WHERE id=$1`, id)
	require.NoError(t, err)
	state, err := s.Account(ctx, id)
	require.NoError(t, err)
	old, err := s.IssuePasswordChange(ctx, id, state.AuthVersion, false, "")
	require.NoError(t, err)
	proof, err := s.IssuePasswordChange(ctx, id, state.AuthVersion, false, "")
	require.NoError(t, err)
	require.ErrorIs(t, s.CompletePasswordChange(ctx, old.Secret, uuid.NewString(), ""), interfaces.ErrPasswordChangeProof)
	next := uuid.NewString()
	results := make(chan error, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); results <- s.CompletePasswordChange(ctx, proof.Secret, next, "") }()
	}
	wg.Wait()
	close(results)
	success, rejected := 0, 0
	for err := range results {
		if err == nil {
			success++
		} else if errors.Is(err, interfaces.ErrPasswordChangeProof) {
			rejected++
		} else {
			t.Fatal("unexpected concurrent result", err)
		}
	}
	require.Equal(t, 1, success)
	require.Equal(t, 1, rejected)
	current, err := s.Account(ctx, id)
	require.NoError(t, err)
	require.Equal(t, state.AuthVersion+1, current.AuthVersion)
	_, err = testPool.Exec(ctx, `UPDATE "User" SET password_changed_at=clock_timestamp()-interval '2 days' WHERE id=$1`, id)
	require.NoError(t, err)
	proof, err = s.IssuePasswordChange(ctx, id, current.AuthVersion, false, "")
	require.NoError(t, err)
	hash, err := domain.HashNewPassword(uuid.NewString())
	require.NoError(t, err)
	_, err = testPool.Exec(ctx, `UPDATE "User" SET password_hash=$2 WHERE id=$1`, id, hash)
	require.NoError(t, err)
	require.ErrorIs(t, s.CompletePasswordChange(ctx, proof.Secret, uuid.NewString(), ""), interfaces.ErrPasswordChangeProof)
}

func TestPasswordChangeExpiryAndFactor_Integration(t *testing.T) {
	ctx := context.Background()
	s, id, _ := passwordChangeFixture(t)
	// Use a valid encrypted TOTP secret, as required by the database constraints.
	enablePasswordFlowTOTP(t, id)
	_, err := testPool.Exec(ctx, `UPDATE "User" SET password_changed_at=clock_timestamp()-interval '2 days' WHERE id=$1`, id)
	require.NoError(t, err)
	state, err := s.Account(ctx, id)
	require.NoError(t, err)
	_, err = s.IssuePasswordChange(ctx, id, state.AuthVersion, false, "")
	require.ErrorIs(t, err, authsession.ErrUnauthorized)
	// The true flag here represents an already verified factor, not a public input.
	proof, err := s.IssuePasswordChange(ctx, id, state.AuthVersion, true, "")
	require.NoError(t, err)
	_, err = testPool.Exec(ctx, `UPDATE auth_password_change_proofs SET created_at=clock_timestamp()-interval '10 minutes',expires_at=clock_timestamp()-interval '5 minutes' WHERE user_id=$1`, id)
	require.NoError(t, err)
	require.ErrorIs(t, s.CompletePasswordChange(ctx, proof.Secret, uuid.NewString(), ""), interfaces.ErrPasswordChangeProof)
	after, err := s.Account(ctx, id)
	require.NoError(t, err)
	require.Equal(t, state.AuthVersion, after.AuthVersion)
}
