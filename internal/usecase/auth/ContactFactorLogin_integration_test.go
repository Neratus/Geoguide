//go:build postgres

package auth_test

import (
	"context"
	"testing"

	"github.com/Neratus/geoguide/internal/delivery/dto"
	"github.com/Neratus/geoguide/internal/mocks"
	ratelimiter "github.com/Neratus/geoguide/internal/pkg/ratelimit"
	"github.com/Neratus/geoguide/internal/pkg/security"
	configPkg "github.com/Neratus/geoguide/internal/repository/config"
	postgreSQL "github.com/Neratus/geoguide/internal/repository/postgres/sqlc"
	user_repo "github.com/Neratus/geoguide/internal/repository/user"
	usecase_errors "github.com/Neratus/geoguide/internal/usecase"
	"github.com/Neratus/geoguide/internal/usecase/auth"
	"github.com/Neratus/geoguide/internal/usecase/authsession"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/require"
)

type contactLoginFixture struct {
	sessions *authsession.Service
	login    *auth.LoginUseCase
	verify   *auth.VerifyTwoFactorLoginUseCase
	change   *auth.PasswordChangeUseCase
	crypto   *security.VerificationCrypto
	id       uuid.UUID
	request  dto.LoginUserRequest
	method   string
}

// Enrollment itself is covered by TEST.05. Seed only the already-verified
// enrollment here so the login and delivery budgets start unused.
func newContactLoginFixture(t *testing.T, method string, smsEnabled bool) contactLoginFixture {
	t.Helper()
	ctx := context.Background()
	s, id, password := passwordChangeFixture(t)
	t.Setenv("GEOGUIDE_LOGIN_IP_RATE_LIMIT", "30")
	t.Setenv("GEOGUIDE_LOGIN_RATE_LIMIT", "5")
	switch method {
	case "email":
		_, err := testPool.Exec(ctx, `INSERT INTO auth_email_second_factor(user_id) VALUES($1)`, id)
		require.NoError(t, err)
	case "sms":
		_, err := testPool.Exec(ctx, `UPDATE "User" SET phone='+12025550104',phone_verified=true WHERE id=$1`, id)
		require.NoError(t, err)
		_, err = testPool.Exec(ctx, `INSERT INTO auth_sms_second_factor(user_id) VALUES($1)`, id)
		require.NoError(t, err)
	default:
		t.Fatalf("unsupported test factor %q", method)
	}
	crypto, key := testVerificationCrypto(t)
	db := stdlib.OpenDB(*testPool.Config().ConnConfig)
	t.Cleanup(func() { _ = db.Close() })
	accounts, err := user_repo.NewPostgresAuthAccountReaderWithEmailFactor(db, crypto)
	require.NoError(t, err)
	accounts.ConfigureTOTPKeys(integrationTOTPKeyring(t))
	cfg, err := configPkg.LoadIsolatedTest()
	require.NoError(t, err)
	cfg.Database.Redis.DB = testRedisClient.Options().DB
	limiter, err := ratelimiter.NewRateLimiter(cfg)
	require.NoError(t, err)
	if smsEnabled {
		accounts.ConfigureSMSFactors(limiter, key)
	}
	factor, err := authsession.NewSecondFactor(accounts, s)
	require.NoError(t, err)
	repo := &user_repo.PostgresUserRepo{Pool: testPool, Queries: postgreSQL.New(testPool)}
	verification, err := auth.NewVerificationService(repo, crypto)
	require.NoError(t, err)
	login, err := auth.NewLoginUseCase(repo, s, factor, mocks.NewMockTaskQueue(), newTestLogger(), limiter, key, verification)
	require.NoError(t, err)
	change, err := auth.NewPasswordChangeUseCase(s, factor, limiter, key)
	require.NoError(t, err)
	return contactLoginFixture{sessions: s, login: login, verify: auth.NewVerifyTwoFactorLoginUseCase(factor, limiter, key, newTestLogger()), change: change, crypto: crypto, id: id, request: dto.LoginUserRequest{Identifier: passwordFlowIdentifier(t, id), Password: password}, method: method}
}

func (f contactLoginFixture) begin(t *testing.T) (string, string) {
	t.Helper()
	res, err := f.login.ExecuteResult(context.Background(), f.request, "", "")
	require.NoError(t, err)
	require.True(t, res.RequiresTwoFactor && !res.RequiresPasswordChange && res.Token == "" && res.RefreshToken == "" && res.PasswordChangeProof == "", "first factor must issue only a challenge")
	require.Equal(t, f.method, res.SecondFactorMethod)
	id, err := uuid.Parse(res.ChallengeID)
	require.NoError(t, err)
	code := lifecycleOTP(t, f.crypto, id, f.method+"_login_second_factor", f.method, "")
	return res.ChallengeID, code
}

func (f contactLoginFixture) submit(t *testing.T, id, code string, want error) authsession.AuthenticationResult {
	t.Helper()
	result, err := f.verify.ExecuteResult(context.Background(), dto.VerifyTwoFactorRequest{ChallengeID: id, Code: code})
	if want != nil {
		require.ErrorIs(t, err, want)
		require.True(t, result.Tokens.AccessToken == "" && result.Tokens.RefreshToken == "" && result.PasswordChange == nil, "rejected factor must not issue credentials")
	} else {
		require.NoError(t, err)
	}
	return result
}

func (f contactLoginFixture) expectIssueLimited(t *testing.T) {
	t.Helper()
	res, err := f.login.ExecuteResult(context.Background(), f.request, "", "")
	require.ErrorIs(t, err, usecase_errors.ErrTooManyAttempts)
	require.Nil(t, res)
}

// Move only the challenge creation time back 61s to model elapsed contact
// cooldown. Keep the 15-minute aggregate window and Redis budgets intact.
func ageContactLogin(t *testing.T, id string) {
	t.Helper()
	_, err := testPool.Exec(context.Background(), `UPDATE auth_second_factor_challenges SET created_at=clock_timestamp()-interval '61 seconds' WHERE id=$1`, id)
	require.NoError(t, err)
}

func wrongContactCode(code string) string {
	if code[0] == '0' {
		return "1" + code[1:]
	}
	return "0" + code[1:]
}

func assertContactAttemptState(t *testing.T, id string, attempts int, status string, wiped bool) {
	t.Helper()
	var parent, child int
	var actual string
	var cleared bool
	err := testPool.QueryRow(context.Background(), `SELECT a.attempts,c.attempt_count,c.status,o.encrypted_payload IS NULL AND o.status='cancelled' FROM auth_second_factor_challenges a JOIN verification_challenges c ON c.id=a.id JOIN notification_outbox o ON o.challenge_id=c.id WHERE a.id=$1`, id).Scan(&parent, &child, &actual, &cleared)
	require.NoError(t, err)
	require.Equal(t, attempts, parent)
	require.Equal(t, attempts, child)
	require.Equal(t, status, actual)
	require.Equal(t, wiped, cleared)
}

func TestContactFactorLoginSuccessAndScope_Integration(t *testing.T) {
	for _, method := range []string{"email", "sms"} {
		t.Run(method, func(t *testing.T) {
			ctx := context.Background()
			f := newContactLoginFixture(t, method, true)
			id, code := f.begin(t)
			f.expectIssueLimited(t) // cooldown must not invalidate original challenge
			f.submit(t, id, wrongContactCode(code), usecase_errors.ErrInvalidTwoFactorCode)
			assertContactAttemptState(t, id, 1, "active", false)
			result := f.submit(t, id, code, nil)
			require.True(t, result.Tokens.AccessToken != "" && result.Tokens.RefreshToken != "" && result.PasswordChange == nil, "successful factor must issue session")
			session, err := f.sessions.Authenticate(ctx, result.Tokens.AccessToken)
			require.NoError(t, err)
			require.Equal(t, f.id, session.UserID)
			assertContactAttemptState(t, id, 1, "consumed", true)
			f.submit(t, id, code, usecase_errors.ErrInvalidTwoFactorCode)
			ageContactLogin(t, id)
			start, err := f.change.Start(ctx, result.Tokens.AccessToken, f.request.Password)
			require.NoError(t, err)
			require.Equal(t, method, start.SecondFactorMethod)
			require.Nil(t, start.Proof)
			changeID, err := uuid.Parse(start.ChallengeID)
			require.NoError(t, err)
			changeCode := lifecycleOTP(t, f.crypto, changeID, method+"_password_change_second_factor", method, "")
			f.submit(t, start.ChallengeID, changeCode, usecase_errors.ErrInvalidTwoFactorCode)
			_, err = f.change.VerifyFactor(ctx, result.Tokens.AccessToken, id, code)
			require.ErrorIs(t, err, usecase_errors.ErrInvalidTwoFactorCode)
			other := lifecycleSession(t, f.sessions, f.id, method)
			_, err = f.change.VerifyFactor(ctx, other.AccessToken, start.ChallengeID, changeCode)
			require.ErrorIs(t, err, usecase_errors.ErrInvalidTwoFactorCode)
			proof, err := f.change.VerifyFactor(ctx, result.Tokens.AccessToken, start.ChallengeID, changeCode)
			require.NoError(t, err)
			require.True(t, len(proof.Secret) == 43, "password-change proof required")
			require.NoError(t, f.change.Complete(ctx, result.Tokens.AccessToken, proof.Secret, uuid.NewString()))
			lifecycleRejectSession(t, f.sessions, result.Tokens)
			lifecycleRejectSession(t, f.sessions, other)
		})
	}
}

func TestContactFactorLoginFailureBudget_Integration(t *testing.T) {
	f := newContactLoginFixture(t, "email", true)
	for i := 0; i < 2; i++ {
		id, code := f.begin(t)
		for j := 0; j < 5; j++ {
			want := usecase_errors.ErrInvalidTwoFactorCode
			if j == 4 {
				want = usecase_errors.ErrTooManyAttempts
			}
			f.submit(t, id, wrongContactCode(code), want)
		}
		assertContactAttemptState(t, id, 5, "locked", true)
		f.submit(t, id, code, usecase_errors.ErrTooManyAttempts)
		ageContactLogin(t, id)
	}
	// Two exhausted challenges reach the shared account-wide 10-failure limit.
	f.expectIssueLimited(t)
}

func TestContactFactorLoginIssueBudget_Integration(t *testing.T) {
	for _, method := range []string{"email", "sms"} {
		t.Run(method, func(t *testing.T) {
			f := newContactLoginFixture(t, method, true)
			max := 5
			if method == "sms" {
				max = 3
			}
			var oldID, oldCode string
			for i := 0; i < max; i++ {
				id, code := f.begin(t)
				if oldID != "" {
					assertContactAttemptState(t, oldID, 0, "superseded", true)
					f.submit(t, oldID, oldCode, usecase_errors.ErrInvalidTwoFactorCode)
				}
				ageContactLogin(t, id)
				oldID, oldCode = id, code
			}
			f.expectIssueLimited(t)
			// Rejected issuance must leave the last committed challenge usable.
			result := f.submit(t, oldID, oldCode, nil)
			require.True(t, result.Tokens.AccessToken != "", "last challenge must still work")
		})
	}
}

func TestContactFactorLoginSMSDisabled_Integration(t *testing.T) {
	f := newContactLoginFixture(t, "sms", false)
	res, err := f.login.ExecuteResult(context.Background(), f.request, "", "")
	require.ErrorIs(t, err, usecase_errors.ErrLoginUnavailable)
	require.Nil(t, res)
	var count int
	require.NoError(t, testPool.QueryRow(context.Background(), `SELECT count(*) FROM auth_second_factor_challenges WHERE user_id=$1`, f.id).Scan(&count))
	require.Zero(t, count, "failed SMS issuance must roll back challenge")
}

func TestContactFactorLoginStaleAndExpired_Integration(t *testing.T) {
	for _, reason := range []string{"version", "expiry"} {
		t.Run(reason, func(t *testing.T) {
			ctx := context.Background()
			f := newContactLoginFixture(t, "email", true)
			id, code := f.begin(t)
			if reason == "version" {
				_, err := testPool.Exec(ctx, `UPDATE "User" SET auth_version=auth_version+1 WHERE id=$1`, f.id)
				require.NoError(t, err)
			} else {
				_, err := testPool.Exec(ctx, `UPDATE auth_second_factor_challenges SET created_at=clock_timestamp()-interval '6 minutes',expires_at=clock_timestamp()-interval '1 minute' WHERE id=$1`, id)
				require.NoError(t, err)
				_, err = testPool.Exec(ctx, `UPDATE verification_challenges SET created_at=clock_timestamp()-interval '6 minutes',expires_at=clock_timestamp()-interval '1 minute' WHERE id=$1`, id)
				require.NoError(t, err)
			}
			f.submit(t, id, code, usecase_errors.ErrInvalidTwoFactorCode)
		})
	}
}
