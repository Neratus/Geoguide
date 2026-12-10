//go:build postgres

package auth_test

import (
	"context"
	"testing"
	"time"

	"github.com/Neratus/geoguide/internal/delivery/dto"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
	"github.com/Neratus/geoguide/internal/mocks"
	ratelimiter "github.com/Neratus/geoguide/internal/pkg/ratelimit"
	configPkg "github.com/Neratus/geoguide/internal/repository/config"
	postgreSQL "github.com/Neratus/geoguide/internal/repository/postgres/sqlc"
	user_repo "github.com/Neratus/geoguide/internal/repository/user"
	usecase_errors "github.com/Neratus/geoguide/internal/usecase"
	"github.com/Neratus/geoguide/internal/usecase/auth"
	"github.com/Neratus/geoguide/internal/usecase/authsession"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/require"
)

func passwordFlowUseCases(t *testing.T, s *authsession.Service) (*auth.LoginUseCase, *auth.VerifyTwoFactorLoginUseCase, *auth.PasswordChangeUseCase) {
	t.Helper()
	t.Setenv("GEOGUIDE_LOGIN_IP_RATE_LIMIT", "30")
	db := stdlib.OpenDB(*testPool.Config().ConnConfig)
	t.Cleanup(func() { _ = db.Close() })
	accounts, err := user_repo.NewPostgresAuthAccountReader(db)
	require.NoError(t, err)
	accounts.ConfigureTOTPKeys(integrationTOTPKeyring(t))
	factor, err := authsession.NewSecondFactor(accounts, s)
	require.NoError(t, err)
	cfg, err := configPkg.LoadIsolatedTest()
	require.NoError(t, err)
	cfg.Database.Redis.DB = testRedisClient.Options().DB
	limiter, err := ratelimiter.NewRateLimiter(cfg)
	require.NoError(t, err)
	crypto, key := testVerificationCrypto(t)
	repo := &user_repo.PostgresUserRepo{Pool: testPool, Queries: postgreSQL.New(testPool)}
	verification, err := auth.NewVerificationService(repo, crypto)
	require.NoError(t, err)
	login, err := auth.NewLoginUseCase(repo, s, factor, mocks.NewMockTaskQueue(), newTestLogger(), limiter, key, verification)
	require.NoError(t, err)
	change, err := auth.NewPasswordChangeUseCase(s, factor, limiter, key)
	require.NoError(t, err)
	return login, auth.NewVerifyTwoFactorLoginUseCase(factor, limiter, key, newTestLogger()), change
}

func passwordFlowIdentifier(t *testing.T, id uuid.UUID) string {
	t.Helper()
	var username string
	require.NoError(t, testPool.QueryRow(context.Background(), `SELECT username FROM "User" WHERE id=$1`, id).Scan(&username))
	return username
}

func enablePasswordFlowTOTP(t *testing.T, id uuid.UUID) string {
	t.Helper()
	key, err := totp.Generate(totp.GenerateOpts{Issuer: "GeoGuide-test", AccountName: id.String()})
	require.NoError(t, err)
	encrypted, err := integrationTOTPKeyring(t).Encrypt(id, key.Secret())
	require.NoError(t, err)
	_, err = testPool.Exec(context.Background(), `UPDATE "User" SET two_factor_enabled=true,two_factor_secret=$2 WHERE id=$1`, id, encrypted)
	require.NoError(t, err)
	return key.Secret()
}

func TestPasswordChangeLoginContinuation_Integration(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		name := "password_only"
		if enabled {
			name = "totp"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s, id, old := passwordChangeFixture(t)
			login, verify, change := passwordFlowUseCases(t, s)
			_, err := testPool.Exec(ctx, `UPDATE "User" SET password_changed_at=clock_timestamp()-interval '2 days' WHERE id=$1`, id)
			require.NoError(t, err)
			var secret string
			if enabled {
				secret = enablePasswordFlowTOTP(t, id)
			}
			res, err := login.ExecuteResult(ctx, dto.LoginUserRequest{Identifier: passwordFlowIdentifier(t, id), Password: old}, "", "")
			require.NoError(t, err)
			require.True(t, res.Token == "" && res.RefreshToken == "", "due login must not issue session")
			proof := res.PasswordChangeProof
			if enabled {
				require.True(t, res.RequiresTwoFactor && !res.RequiresPasswordChange && proof == "", "proof must follow second factor")
				code, err := totp.GenerateCode(secret, time.Now())
				require.NoError(t, err)
				result, err := verify.ExecuteResult(ctx, dto.VerifyTwoFactorRequest{ChallengeID: res.ChallengeID, Code: code})
				require.NoError(t, err)
				require.True(t, result.PasswordChange != nil && result.Tokens.AccessToken == "" && result.Tokens.RefreshToken == "", "2FA due flow must not issue session")
				proof = result.PasswordChange.Secret
			} else {
				require.True(t, res.RequiresPasswordChange && !res.RequiresTwoFactor, "missing due continuation")
			}
			require.True(t, len(proof) == 43, "missing proof")
			require.NoError(t, change.Complete(ctx, "", proof, uuid.NewString()))
			require.ErrorIs(t, change.Complete(ctx, "", proof, uuid.NewString()), interfaces.ErrPasswordChangeProof)
		})
	}
}

func TestPasswordChangeFactorScope_Integration(t *testing.T) {
	ctx := context.Background()
	s, id, password := passwordChangeFixture(t)
	secret := enablePasswordFlowTOTP(t, id)
	login, verify, change := passwordFlowUseCases(t, s)
	state, err := s.Account(ctx, id)
	require.NoError(t, err)
	first, err := s.Issue(ctx, id, state.AuthVersion, true)
	require.NoError(t, err)
	second, err := s.Issue(ctx, id, state.AuthVersion, true)
	require.NoError(t, err)
	start, err := change.Start(ctx, first.AccessToken, password)
	require.NoError(t, err)
	require.True(t, start.ChallengeID != "" && start.Proof == nil, "fresh second factor required")
	code, err := totp.GenerateCode(secret, time.Now())
	require.NoError(t, err)
	loginResult, err := login.ExecuteResult(ctx, dto.LoginUserRequest{Identifier: passwordFlowIdentifier(t, id), Password: password}, "", "")
	require.NoError(t, err)
	require.True(t, loginResult.RequiresTwoFactor, "login challenge required")
	_, err = change.VerifyFactor(ctx, first.AccessToken, loginResult.ChallengeID, code)
	require.ErrorIs(t, err, usecase_errors.ErrInvalidTwoFactorCode)
	_, err = verify.ExecuteResult(ctx, dto.VerifyTwoFactorRequest{ChallengeID: start.ChallengeID, Code: code})
	require.ErrorIs(t, err, usecase_errors.ErrInvalidTwoFactorCode)
	_, err = change.VerifyFactor(ctx, second.AccessToken, start.ChallengeID, code)
	require.ErrorIs(t, err, usecase_errors.ErrInvalidTwoFactorCode)
	proof, err := change.VerifyFactor(ctx, first.AccessToken, start.ChallengeID, code)
	require.NoError(t, err)
	require.ErrorIs(t, change.Complete(ctx, second.AccessToken, proof.Secret, uuid.NewString()), interfaces.ErrPasswordChangeProof)
	require.NoError(t, change.Complete(ctx, first.AccessToken, proof.Secret, uuid.NewString()))
	_, err = s.Authenticate(ctx, second.AccessToken)
	require.ErrorIs(t, err, authsession.ErrUnauthorized)
}

func TestPasswordChangeSharesPasswordBudget_Integration(t *testing.T) {
	t.Setenv("GEOGUIDE_LOGIN_RATE_LIMIT", "2")
	ctx := context.Background()
	s, id, password := passwordChangeFixture(t)
	login, _, change := passwordFlowUseCases(t, s)
	state, err := s.Account(ctx, id)
	require.NoError(t, err)
	tokens, err := s.Issue(ctx, id, state.AuthVersion, false)
	require.NoError(t, err)
	_, err = change.Start(ctx, tokens.AccessToken, uuid.NewString())
	require.ErrorIs(t, err, usecase_errors.ErrInvalidCredentials)
	req := dto.LoginUserRequest{Identifier: passwordFlowIdentifier(t, id), Password: uuid.NewString()}
	_, err = login.ExecuteResult(ctx, req, "", "")
	require.ErrorIs(t, err, usecase_errors.ErrInvalidCredentials)
	_, err = change.Start(ctx, tokens.AccessToken, password)
	require.ErrorIs(t, err, usecase_errors.ErrTooManyAttempts)
	req.Password = password
	_, err = login.ExecuteResult(ctx, req, "", "")
	require.ErrorIs(t, err, usecase_errors.ErrTooManyAttempts)
}

func TestPasswordChangeVoluntaryAndIssueLimit_Integration(t *testing.T) {
	ctx := context.Background()
	s, id, password := passwordChangeFixture(t)
	_, _, change := passwordFlowUseCases(t, s)
	state, err := s.Account(ctx, id)
	require.NoError(t, err)
	tokens, err := s.Issue(ctx, id, state.AuthVersion, false)
	require.NoError(t, err)
	var proof, firstProof string
	for i := 0; i < 5; i++ {
		start, err := change.Start(ctx, tokens.AccessToken, password)
		require.NoError(t, err)
		require.True(t, start.Proof != nil && start.ChallengeID == "", "voluntary proof expected")
		proof = start.Proof.Secret
		if i == 0 {
			firstProof = proof
		}
	}
	_, err = change.Start(ctx, tokens.AccessToken, password)
	require.ErrorIs(t, err, usecase_errors.ErrTooManyAttempts)
	require.ErrorIs(t, change.Complete(ctx, tokens.AccessToken, firstProof, uuid.NewString()), interfaces.ErrPasswordChangeProof)
	require.ErrorIs(t, change.Complete(ctx, "", proof, uuid.NewString()), interfaces.ErrPasswordChangeProof)
	require.ErrorIs(t, change.Complete(ctx, tokens.AccessToken, proof, password), authsession.ErrPasswordReuse)
	require.NoError(t, change.Complete(ctx, tokens.AccessToken, proof, uuid.NewString()))
}
