//go:build postgres

package auth_test

import (
	"context"
	"testing"
	"time"

	"github.com/Neratus/geoguide/internal/domain"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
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
	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/require"
)

// The existing postgres TestMain creates a disposable schema and Redis DB.
// This fixture deliberately uses the same constructors as the production flow.
func lifecycleUseCases(t *testing.T, s *authsession.Service) (*auth.FactorEnrollmentUseCase, *auth.PhoneVerificationUseCase, *security.VerificationCrypto) {
	t.Helper()
	t.Setenv("GEOGUIDE_LOGIN_IP_RATE_LIMIT", "30")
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
	accounts.ConfigureSMSFactors(limiter, key)
	factor, err := authsession.NewSecondFactor(accounts, s)
	require.NoError(t, err)
	password, err := auth.NewPasswordChangeUseCase(s, factor, limiter, key)
	require.NoError(t, err)
	repo := &user_repo.PostgresUserRepo{Pool: testPool, Queries: postgreSQL.New(testPool)}
	verification, err := auth.NewVerificationService(repo, crypto)
	require.NoError(t, err)
	contacts := auth.NewPhoneVerificationUseCase(verification, s, limiter, key, true)
	contacts.ConfigureSecureChange(accounts, password)
	return auth.NewFactorEnrollmentUseCase(accounts, s, password), contacts, crypto
}

// Issue a trusted fixture session, not a test of login itself.
func lifecycleSession(t *testing.T, s *authsession.Service, id uuid.UUID, expected string) authsession.Tokens {
	t.Helper()
	state, err := s.Account(context.Background(), id)
	require.NoError(t, err)
	require.Equal(t, expected, state.FactorMethod())
	tokens, err := s.Issue(context.Background(), id, state.AuthVersion, expected != "none")
	require.NoError(t, err)
	return tokens
}

// Read only the exact pending outbox entry for this challenge in the isolated
// database. No delivery worker or external SMS/SMTP service is involved.
func lifecycleOTP(t *testing.T, crypto *security.VerificationCrypto, id uuid.UUID, purpose, channel, contact string) string {
	t.Helper()
	b := security.OTPBinding{ChallengeID: id}
	var outbox uuid.UUID
	var payload []byte
	err := testPool.QueryRow(context.Background(), `SELECT o.id,c.user_id,c.channel,c.contact,c.purpose,o.encrypted_payload
 FROM verification_challenges c JOIN notification_outbox o ON o.challenge_id=c.id
 WHERE c.id=$1 AND c.status='active' AND o.status='pending'`, id).Scan(&outbox, &b.UserID, &b.Channel, &b.Contact, &b.Purpose, &payload)
	require.NoError(t, err)
	require.Equal(t, purpose, b.Purpose)
	require.Equal(t, channel, b.Channel)
	if contact != "" {
		require.Equal(t, contact, b.Contact)
	}
	code, err := crypto.DecryptOTP(outbox, b, payload)
	require.NoError(t, err)
	return code
}

func lifecycleRejectSession(t *testing.T, s *authsession.Service, tokens authsession.Tokens) {
	t.Helper()
	_, err := s.Authenticate(context.Background(), tokens.AccessToken)
	require.ErrorIs(t, err, authsession.ErrUnauthorized)
	_, err = s.Refresh(context.Background(), tokens.RefreshToken)
	require.ErrorIs(t, err, authsession.ErrUnauthorized)
}

func TestFactorLifecycleEmailToTOTP_Integration(t *testing.T) {
	ctx := context.Background()
	s, id, password := passwordChangeFixture(t)
	factors, _, crypto := lifecycleUseCases(t, s)
	first := lifecycleSession(t, s, id, "none")
	_, err := factors.Start(ctx, first.AccessToken, uuid.NewString(), "email")
	require.ErrorIs(t, err, usecase_errors.ErrInvalidCredentials)
	enrollment, err := factors.Start(ctx, first.AccessToken, password, "email")
	require.NoError(t, err)
	code := lifecycleOTP(t, crypto, enrollment.ID, "email_factor_enrollment", "email", "")
	other := lifecycleSession(t, s, id, "none")
	_, err = factors.Complete(ctx, other.AccessToken, enrollment.ID, code)
	require.Error(t, err, "enrollment must belong to originating session")
	_, err = factors.Complete(ctx, first.AccessToken, enrollment.ID, code)
	require.NoError(t, err)
	lifecycleRejectSession(t, s, first)
	lifecycleRejectSession(t, s, other)
	current := lifecycleSession(t, s, id, "email")
	start, err := factors.Start(ctx, current.AccessToken, password, "totp")
	require.NoError(t, err)
	require.Equal(t, "email", start.CurrentFactorMethod)
	require.Empty(t, start.SetupURI)
	code = lifecycleOTP(t, crypto, start.ID, "email_factor_management", "email", "")
	_, err = factors.VerifyCurrent(ctx, current.AccessToken, start.ID, "none", code)
	require.Error(t, err, "changing target must not authorize disable")
	next, err := factors.VerifyCurrent(ctx, current.AccessToken, start.ID, "totp", code)
	require.NoError(t, err)
	require.NotEmpty(t, next.SetupURI)
	state, err := s.Account(ctx, id)
	require.NoError(t, err)
	require.Equal(t, "email", state.FactorMethod(), "old factor must remain until completion")
	_, err = factors.VerifyCurrent(ctx, current.AccessToken, start.ID, "totp", code)
	require.Error(t, err, "management challenge is single use")
	k, err := otp.NewKeyFromURL(next.SetupURI)
	require.NoError(t, err)
	newCode, err := totp.GenerateCode(k.Secret(), time.Now())
	require.NoError(t, err)
	codes, err := factors.Complete(ctx, current.AccessToken, next.ID, newCode)
	require.NoError(t, err)
	require.Len(t, codes, 10)
	lifecycleRejectSession(t, s, current)
	_ = lifecycleSession(t, s, id, "totp")
	var ciphertext string
	var step int64
	var emailFactor, wiped bool
	require.NoError(t, testPool.QueryRow(ctx, `SELECT two_factor_secret,last_totp_step, EXISTS(SELECT 1 FROM auth_email_second_factor WHERE user_id=$1) FROM "User" WHERE id=$1`, id).Scan(&ciphertext, &step, &emailFactor))
	require.False(t, emailFactor)
	require.GreaterOrEqual(t, step, int64(0))
	secret, err := integrationTOTPKeyring(t).Decrypt(id, ciphertext)
	require.NoError(t, err)
	require.True(t, secret == k.Secret() && ciphertext != secret, "permanent secret must be encrypted")
	require.NoError(t, testPool.QueryRow(ctx, `SELECT consumed AND encrypted_secret IS NULL FROM auth_factor_enrollments WHERE id=$1`, next.ID).Scan(&wiped))
	require.True(t, wiped)
}

func TestFactorLifecycleSMSContactChange_Integration(t *testing.T) {
	ctx := context.Background()
	s, id, password := passwordChangeFixture(t)
	factors, contacts, crypto := lifecycleUseCases(t, s)
	current := lifecycleSession(t, s, id, "none")
	oldPhone, newPhone := "+12025550101", "+12025550102" // reserved fictional numbers; never delivered
	_, err := factors.Start(ctx, current.AccessToken, password, "sms")
	require.ErrorIs(t, err, interfaces.ErrFactorEnrollmentIneligible)
	_, err = contacts.Start(ctx, current.AccessToken, oldPhone)
	require.ErrorIs(t, err, auth.ErrSecureContactRequired)
	start, err := contacts.StartContact(ctx, current.AccessToken, "phone", oldPhone, password)
	require.NoError(t, err)
	require.NotNil(t, start.Issue)
	code := lifecycleOTP(t, crypto, start.Issue.VerificationID, "sms_contact_change", "sms", oldPhone)
	require.NoError(t, contacts.CompleteContact(ctx, current.AccessToken, start.Issue.VerificationID, code))
	lifecycleRejectSession(t, s, current)
	// Age only the consumed fixture to model the elapsed resend cooldown.
	// Keep it in the aggregate issuance window; do not reset Redis budgets.
	_, err = testPool.Exec(ctx, `UPDATE verification_challenges SET created_at=$2 WHERE id=$1 AND status='consumed'`, start.Issue.VerificationID, time.Now().UTC().Add(-domain.VerificationResendCooldown-time.Second))
	require.NoError(t, err)
	current = lifecycleSession(t, s, id, "none")
	enrollment, err := factors.Start(ctx, current.AccessToken, password, "sms")
	require.NoError(t, err)
	code = lifecycleOTP(t, crypto, enrollment.ID, "sms_factor_enrollment", "sms", oldPhone)
	_, err = factors.Complete(ctx, current.AccessToken, enrollment.ID, code)
	require.NoError(t, err)
	lifecycleRejectSession(t, s, current)
	current = lifecycleSession(t, s, id, "sms")
	start, err = contacts.StartContact(ctx, current.AccessToken, "phone", newPhone, password)
	require.NoError(t, err)
	require.Equal(t, "sms", start.CurrentFactorMethod)
	require.Nil(t, start.Issue)
	code = lifecycleOTP(t, crypto, start.ChallengeID, "sms_factor_management", "sms", oldPhone)
	_, err = contacts.VerifyContactCurrent(ctx, current.AccessToken, "phone", "+12025550103", start.ChallengeID, code)
	require.Error(t, err, "must reject substituted destination")
	issue, err := contacts.VerifyContactCurrent(ctx, current.AccessToken, "phone", newPhone, start.ChallengeID, code)
	require.NoError(t, err)
	require.NotNil(t, issue)
	var phone string
	var verified bool
	require.NoError(t, testPool.QueryRow(ctx, `SELECT phone,phone_verified FROM "User" WHERE id=$1`, id).Scan(&phone, &verified))
	require.Equal(t, oldPhone, phone)
	require.True(t, verified)
	code = lifecycleOTP(t, crypto, issue.VerificationID, "sms_contact_change", "sms", newPhone)
	other := lifecycleSession(t, s, id, "sms")
	require.Error(t, contacts.CompleteContact(ctx, other.AccessToken, issue.VerificationID, code))
	require.NoError(t, contacts.CompleteContact(ctx, current.AccessToken, issue.VerificationID, code))
	lifecycleRejectSession(t, s, current)
	lifecycleRejectSession(t, s, other)
	_ = lifecycleSession(t, s, id, "sms")
	require.NoError(t, testPool.QueryRow(ctx, `SELECT phone,phone_verified FROM "User" WHERE id=$1`, id).Scan(&phone, &verified))
	require.Equal(t, newPhone, phone)
	require.True(t, verified)
}
