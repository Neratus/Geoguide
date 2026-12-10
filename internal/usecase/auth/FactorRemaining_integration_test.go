//go:build postgres

package auth_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Neratus/geoguide/internal/delivery/dto"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
	"github.com/Neratus/geoguide/internal/mocks/builders"
	ratelimiter "github.com/Neratus/geoguide/internal/pkg/ratelimit"
	"github.com/Neratus/geoguide/internal/pkg/security"
	configPkg "github.com/Neratus/geoguide/internal/repository/config"
	user_repo "github.com/Neratus/geoguide/internal/repository/user"
	"github.com/Neratus/geoguide/internal/usecase/auth"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
)

func remainingCode(t *testing.T, secret string) string {
	t.Helper()
	code, err := totp.GenerateCode(secret, time.Now())
	require.NoError(t, err)
	return code
}

func remainingSetupSecret(t *testing.T, uri string) string {
	t.Helper()
	k, err := otp.NewKeyFromURL(uri)
	require.NoError(t, err)
	return k.Secret()
}

func remainingSeedFactor(t *testing.T, id uuid.UUID, method string) string {
	t.Helper()
	ctx := context.Background()
	switch method {
	case "email":
		_, err := testPool.Exec(ctx, `INSERT INTO auth_email_second_factor(user_id) VALUES($1)`, id)
		require.NoError(t, err)
	case "sms":
		_, err := testPool.Exec(ctx, `UPDATE "User" SET phone='+12025550105',phone_verified=true WHERE id=$1`, id)
		require.NoError(t, err)
		_, err = testPool.Exec(ctx, `INSERT INTO auth_sms_second_factor(user_id) VALUES($1)`, id)
		require.NoError(t, err)
	case "totp":
		return enablePasswordFlowTOTP(t, id)
	default:
		t.Fatal("unsupported factor fixture")
	}
	return ""
}

func TestFactorRemainingDisable_Integration(t *testing.T) {
	for _, method := range []string{"email", "sms", "totp"} {
		t.Run(method, func(t *testing.T) {
			ctx := context.Background()
			s, id, password := passwordChangeFixture(t)
			secret := remainingSeedFactor(t, id, method)
			factors, _, crypto := lifecycleUseCases(t, s)
			token := lifecycleSession(t, s, id, method)
			other := lifecycleSession(t, s, id, method)
			start, err := factors.Start(ctx, token.AccessToken, password, "none")
			require.NoError(t, err)
			require.Equal(t, method, start.CurrentFactorMethod)
			var code string
			if method == "totp" {
				code = remainingCode(t, secret)
			} else {
				code = lifecycleOTP(t, crypto, start.ID, method+"_factor_management", method, "")
			}
			_, err = factors.VerifyCurrent(ctx, other.AccessToken, start.ID, "none", code)
			require.Error(t, err)
			if method != "totp" {
				_, err = factors.VerifyCurrent(ctx, token.AccessToken, start.ID, "none", wrongContactCode(code))
				require.Error(t, err)
			}
			result, err := factors.VerifyCurrent(ctx, token.AccessToken, start.ID, "none", code)
			require.NoError(t, err)
			require.True(t, result.Completed)
			lifecycleRejectSession(t, s, token)
			lifecycleRejectSession(t, s, other)
			current := lifecycleSession(t, s, id, "none")
			actual, mandatory, _, err := factors.Status(ctx, current.AccessToken)
			require.NoError(t, err)
			require.Equal(t, "none", actual)
			require.False(t, mandatory)
			var cleared bool
			require.NoError(t, testPool.QueryRow(ctx, `SELECT NOT COALESCE(two_factor_enabled,false) AND two_factor_secret IS NULL AND COALESCE(cardinality(backup_codes),0)=0 AND NOT EXISTS(SELECT 1 FROM auth_email_second_factor WHERE user_id=$1) AND NOT EXISTS(SELECT 1 FROM auth_sms_second_factor WHERE user_id=$1) FROM "User" WHERE id=$1`, id).Scan(&cleared))
			require.True(t, cleared)
		})
	}
}

func TestFactorRemainingPrivilegedRotation_Integration(t *testing.T) {
	for _, role := range []string{"MODERATOR", "ANALYST"} {
		t.Run(role, func(t *testing.T) {
			ctx := context.Background()
			s, id, password := passwordChangeFixture(t)
			_, err := testPool.Exec(ctx, `UPDATE "User" SET role=$2 WHERE id=$1`, id, role)
			require.Error(t, err, "promotion without TOTP must fail")
			old := enablePasswordFlowTOTP(t, id)
			_, err = testPool.Exec(ctx, `UPDATE "User" SET role=$2,phone='+12025550106',phone_verified=true WHERE id=$1`, id, role)
			require.NoError(t, err)
			factors, _, _ := lifecycleUseCases(t, s)
			token := lifecycleSession(t, s, id, "totp")
			method, required, _, err := factors.Status(ctx, token.AccessToken)
			require.NoError(t, err)
			require.Equal(t, "totp", method)
			require.True(t, required)
			for _, target := range []string{"none", "email", "sms"} {
				_, err = factors.Start(ctx, token.AccessToken, password, target)
				require.ErrorIs(t, err, interfaces.ErrFactorEnrollmentIneligible)
			}
			_, err = testPool.Exec(ctx, `UPDATE "User" SET two_factor_enabled=false,two_factor_secret=NULL WHERE id=$1`, id)
			require.Error(t, err)
			start, err := factors.Start(ctx, token.AccessToken, password, "totp")
			require.NoError(t, err)
			next, err := factors.VerifyCurrent(ctx, token.AccessToken, start.ID, "totp", remainingCode(t, old))
			require.NoError(t, err)
			secret := remainingSetupSecret(t, next.SetupURI)
			require.True(t, secret != old)
			state, err := s.Account(ctx, id)
			require.NoError(t, err)
			require.True(t, state.RequiresTOTP() && state.TwoFactorEnabled)
			codes, err := factors.Complete(ctx, token.AccessToken, next.ID, remainingCode(t, secret))
			require.NoError(t, err)
			require.Len(t, codes, 10)
			lifecycleRejectSession(t, s, token)
			state, err = s.Account(ctx, id)
			require.NoError(t, err)
			require.Equal(t, role, state.Role)
			require.True(t, state.TwoFactorEnabled)
			var stored string
			var step int64
			require.NoError(t, testPool.QueryRow(ctx, `SELECT two_factor_secret,last_totp_step FROM "User" WHERE id=$1`, id).Scan(&stored, &step))
			actual, err := integrationTOTPKeyring(t).Decrypt(id, stored)
			require.NoError(t, err)
			require.True(t, actual == secret && step >= 0)
			// The code just used to confirm the new authenticator must not be accepted again.
			login, verify, _ := passwordFlowUseCases(t, s)
			res, err := login.ExecuteResult(ctx, dto.LoginUserRequest{Identifier: passwordFlowIdentifier(t, id), Password: password}, "", "")
			require.NoError(t, err)
			require.True(t, res.RequiresTwoFactor)
			used, err := totp.GenerateCode(secret, time.Unix(step*30, 0))
			require.NoError(t, err)
			_, err = verify.ExecuteResult(ctx, dto.VerifyTwoFactorRequest{ChallengeID: res.ChallengeID, Code: used})
			require.Error(t, err)
		})
	}
}

func remainingBootstrap(t *testing.T) *auth.TOTPBootstrap {
	t.Helper()
	db := stdlib.OpenDB(*testPool.Config().ConnConfig)
	t.Cleanup(func() { _ = db.Close() })
	accounts, err := user_repo.NewPostgresAuthAccountReader(db)
	require.NoError(t, err)
	accounts.ConfigureTOTPKeys(integrationTOTPKeyring(t))
	cfg, err := configPkg.LoadIsolatedTest()
	require.NoError(t, err)
	cfg.Database.Redis.DB = testRedisClient.Options().DB
	limiter, err := ratelimiter.NewRateLimiter(cfg)
	require.NoError(t, err)
	_, key := testVerificationCrypto(t)
	boot, err := auth.NewTOTPBootstrap(accounts, limiter, key, security.AuthTiming{})
	require.NoError(t, err)
	return boot
}

func remainingBackupState(t *testing.T, id uuid.UUID) (string, int64, []string) {
	t.Helper()
	var envelope string
	var step int64
	var hashes []string
	require.NoError(t, testPool.QueryRow(context.Background(), `SELECT two_factor_secret,last_totp_step,backup_codes FROM "User" WHERE id=$1`, id).Scan(&envelope, &step, &hashes))
	return envelope, step, hashes
}

func remainingCheckCodes(t *testing.T, codes, hashes []string) {
	t.Helper()
	require.Len(t, codes, 10)
	require.Len(t, hashes, 10)
	for i := range codes {
		require.True(t, len(codes[i]) == 8 && bcrypt.CompareHashAndPassword([]byte(hashes[i]), []byte(codes[i])) == nil, "backup hash mismatch")
	}
}

func TestFactorRemainingBackupRegeneration_Integration(t *testing.T) {
	ctx := context.Background()
	s, id, password := passwordChangeFixture(t)
	secret := enablePasswordFlowTOTP(t, id)
	oldCode := "12345678" // synthetic fixture only
	oldHash, err := bcrypt.GenerateFromPassword([]byte(oldCode), bcrypt.DefaultCost)
	require.NoError(t, err)
	_, err = testPool.Exec(ctx, `UPDATE "User" SET backup_codes=ARRAY[$2::text] WHERE id=$1`, id, string(oldHash))
	require.NoError(t, err)
	before, _, _ := remainingBackupState(t, id)
	factors, _, _ := lifecycleUseCases(t, s)
	token := lifecycleSession(t, s, id, "totp")
	start, err := factors.Start(ctx, token.AccessToken, password, "backup_codes")
	require.NoError(t, err)
	_, err = factors.VerifyCurrent(ctx, token.AccessToken, start.ID, "backup_codes", oldCode)
	require.Error(t, err)
	result, err := factors.VerifyCurrent(ctx, token.AccessToken, start.ID, "backup_codes", remainingCode(t, secret))
	require.NoError(t, err)
	require.True(t, result.Completed)
	after, step, hashes := remainingBackupState(t, id)
	require.True(t, before == after && step >= 0, "regeneration must preserve authenticator and replay counter")
	remainingCheckCodes(t, result.BackupCodes, hashes)
	lifecycleRejectSession(t, s, token)
	login, verify, _ := passwordFlowUseCases(t, s)
	req := dto.LoginUserRequest{Identifier: passwordFlowIdentifier(t, id), Password: password}
	res, err := login.ExecuteResult(ctx, req, "", "")
	require.NoError(t, err)
	// Verify the replaced code cannot authenticate (avoid random fixture collision).
	if !slices.Contains(result.BackupCodes, oldCode) {
		_, err = verify.ExecuteResult(ctx, dto.VerifyTwoFactorRequest{ChallengeID: res.ChallengeID, Code: oldCode})
		require.Error(t, err)
	}
	success, err := verify.ExecuteResult(ctx, dto.VerifyTwoFactorRequest{ChallengeID: res.ChallengeID, Code: result.BackupCodes[0]})
	require.NoError(t, err)
	require.NotEmpty(t, success.Tokens.AccessToken)
	_, _, hashes = remainingBackupState(t, id)
	require.Len(t, hashes, 9)
	res, err = login.ExecuteResult(ctx, req, "", "")
	require.NoError(t, err)
	_, err = verify.ExecuteResult(ctx, dto.VerifyTwoFactorRequest{ChallengeID: res.ChallengeID, Code: result.BackupCodes[0]})
	require.Error(t, err, "backup code must be single use")
}

func TestFactorRemainingRecovery_Integration(t *testing.T) {
	ctx := context.Background()
	s, id, password := passwordChangeFixture(t)
	boot := remainingBootstrap(t)
	first, err := boot.Start(ctx, id, password)
	require.NoError(t, err)
	old := remainingSetupSecret(t, first.SetupURI())
	var oldCodes []string
	saveOld := func(c []string) error { oldCodes = append([]string(nil), c...); return nil }
	require.NoError(t, boot.Complete(ctx, first, remainingCode(t, old), saveOld))
	before, _, hashes := remainingBackupState(t, id)
	remainingCheckCodes(t, oldCodes, hashes)
	_, err = testPool.Exec(ctx, `UPDATE "User" SET role='MODERATOR' WHERE id=$1`, id)
	require.NoError(t, err)
	token := lifecycleSession(t, s, id, "totp")
	bad, err := boot.StartRecovery(ctx, id, password)
	require.NoError(t, err)
	badSecret := remainingSetupSecret(t, bad.SetupURI())
	// An invalid eight-digit code that is definitely not in the old set.
	wrong := "00000000"
	for i := 1; slices.Contains(oldCodes, wrong); i++ {
		wrong = fmt.Sprintf("%08d", i)
	}
	discard := func([]string) error { return nil }
	require.Error(t, boot.CompleteRecovery(ctx, bad, remainingCode(t, badSecret), wrong, discard))
	still, _, _ := remainingBackupState(t, id)
	require.True(t, still == before)
	_, err = s.Authenticate(ctx, token.AccessToken)
	require.NoError(t, err)
	a, err := boot.StartRecovery(ctx, id, password)
	require.NoError(t, err)
	b, err := boot.StartRecovery(ctx, id, password)
	require.NoError(t, err)
	newSecret := remainingSetupSecret(t, a.SetupURI())
	staleSecret := remainingSetupSecret(t, b.SetupURI())
	var newCodes []string
	require.NoError(t, boot.CompleteRecovery(ctx, a, remainingCode(t, newSecret), oldCodes[0], func(c []string) error { newCodes = append([]string(nil), c...); return nil }))
	require.Error(t, boot.CompleteRecovery(ctx, b, remainingCode(t, staleSecret), oldCodes[0], discard))
	envelope, step, hashes := remainingBackupState(t, id)
	actual, err := integrationTOTPKeyring(t).Decrypt(id, envelope)
	require.NoError(t, err)
	require.True(t, actual == newSecret && actual != old && step >= 0)
	remainingCheckCodes(t, newCodes, hashes)
	lifecycleRejectSession(t, s, token)
	state, err := s.Account(ctx, id)
	require.NoError(t, err)
	require.True(t, state.Role == "MODERATOR" && state.TwoFactorEnabled)
}

func TestFactorRemainingRekey_Integration(t *testing.T) {
	ctx := context.Background()
	s, id, _ := passwordChangeFixture(t)
	ring := integrationTOTPKeyring(t)
	secret := enablePasswordFlowTOTP(t, id)
	// Recreate the historical row and apply the exact Up SQL within the isolated
	// schema. This deliberately does not change the Goose version history.
	raw, err := os.ReadFile("../../../migrations/20261207003000_totp_secret_encryption.sql")
	require.NoError(t, err)
	up, _, ok := strings.Cut(string(raw), "-- +goose Down")
	require.True(t, ok)
	tx, err := testPool.Begin(ctx)
	require.NoError(t, err)
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, `ALTER TABLE "User" DROP CONSTRAINT user_totp_secret_envelope_check`)
	require.NoError(t, err)
	_, err = tx.Exec(ctx, `UPDATE "User" SET two_factor_secret=$2 WHERE id=$1`, id, secret)
	require.NoError(t, err)
	const lastStep int64 = 123456
	_, err = tx.Exec(ctx, `UPDATE "User" SET last_totp_step=$2 WHERE id=$1`, id, lastStep)
	require.NoError(t, err)
	_, err = tx.Exec(ctx, up)
	require.NoError(t, err)
	require.NoError(t, tx.Commit(ctx))
	db := stdlib.OpenDB(*testPool.Config().ConnConfig)
	defer db.Close()
	require.Error(t, user_repo.CheckTOTPSecrets(ctx, db, ring))
	oldToken := lifecycleSession(t, s, id, "totp")
	count, err := user_repo.RekeyTOTPSecrets(ctx, db, ring)
	require.NoError(t, err)
	require.Equal(t, 1, count)
	require.NoError(t, user_repo.CheckTOTPSecrets(ctx, db, ring))
	first, step, _ := remainingBackupState(t, id)
	require.Equal(t, lastStep, step)
	actual, err := ring.Decrypt(id, first)
	require.NoError(t, err)
	require.True(t, actual == secret && actual != first)
	lifecycleRejectSession(t, s, oldToken)
	token := lifecycleSession(t, s, id, "totp")
	oldKey := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x69}, 32))
	newKey := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x70}, 32))
	t.Setenv(security.TOTPKeysEnv, "next:"+newKey)
	t.Setenv(security.TOTPActiveKeyEnv, "next")
	onlyNew, err := security.LoadTOTPKeyring("", "", "", "")
	require.NoError(t, err)
	require.Error(t, user_repo.CheckTOTPSecrets(ctx, db, onlyNew))
	_, err = user_repo.RekeyTOTPSecrets(ctx, db, onlyNew)
	require.Error(t, err)
	unchanged, step, _ := remainingBackupState(t, id)
	require.True(t, unchanged == first && step == lastStep)
	_, err = s.Authenticate(ctx, token.AccessToken)
	require.NoError(t, err)
	t.Setenv(security.TOTPKeysEnv, "fixture:"+oldKey+",next:"+newKey)
	both, err := security.LoadTOTPKeyring("", "", "", "")
	require.NoError(t, err)
	count, err = user_repo.RekeyTOTPSecrets(ctx, db, both)
	require.NoError(t, err)
	require.Equal(t, 1, count)
	second, step, _ := remainingBackupState(t, id)
	require.True(t, second != first && strings.HasPrefix(second, "totp:v1:next:") && step == lastStep)
	require.NoError(t, user_repo.CheckTOTPSecrets(ctx, db, onlyNew))
	actual, err = onlyNew.Decrypt(id, second)
	require.NoError(t, err)
	require.True(t, actual == secret)
	lifecycleRejectSession(t, s, token)
	token = lifecycleSession(t, s, id, "totp")
	count, err = user_repo.RekeyTOTPSecrets(ctx, db, onlyNew)
	require.NoError(t, err)
	require.Zero(t, count)
	_, err = s.Authenticate(ctx, token.AccessToken)
	require.NoError(t, err)
	_, err = testPool.Exec(ctx, `UPDATE "User" SET two_factor_secret=$2 WHERE id=$1`, id, secret)
	require.Error(t, err, "plaintext must be rejected after conversion")
	var validated bool
	require.NoError(t, testPool.QueryRow(ctx, `SELECT convalidated FROM pg_constraint WHERE conrelid='"User"'::regclass AND conname='user_totp_secret_envelope_check'`).Scan(&validated))
	require.True(t, validated)
}

func TestFactorRemainingEmailChange_Integration(t *testing.T) {
	for _, method := range []string{"none", "email", "totp"} {
		t.Run(method, func(t *testing.T) {
			ctx := context.Background()
			s, id, password := passwordChangeFixture(t)
			var secret string
			if method != "none" {
				secret = remainingSeedFactor(t, id, method)
			}
			_, contacts, crypto := lifecycleUseCases(t, s)
			token := lifecycleSession(t, s, id, method)
			var old string
			require.NoError(t, testPool.QueryRow(ctx, `SELECT email FROM "User" WHERE id=$1`, id).Scan(&old))
			next := "test-" + uuid.NewString() + "@example.com"
			_, err := contacts.StartContact(ctx, token.AccessToken, "email", next, uuid.NewString())
			require.Error(t, err)
			start, err := contacts.StartContact(ctx, token.AccessToken, "email", next, password)
			require.NoError(t, err)
			issue := start.Issue
			if method != "none" {
				require.Nil(t, issue)
				require.Equal(t, method, start.CurrentFactorMethod)
				var code string
				if method == "email" {
					code = lifecycleOTP(t, crypto, start.ChallengeID, "email_factor_management", "email", old)
				} else {
					code = remainingCode(t, secret)
				}
				_, err = contacts.VerifyContactCurrent(ctx, token.AccessToken, "email", "other@example.com", start.ChallengeID, code)
				require.Error(t, err)
				issue, err = contacts.VerifyContactCurrent(ctx, token.AccessToken, "email", next, start.ChallengeID, code)
				require.NoError(t, err)
			}
			require.NotNil(t, issue)
			code := lifecycleOTP(t, crypto, issue.VerificationID, "email_contact_change", "email", next)
			other := lifecycleSession(t, s, id, method)
			require.Error(t, contacts.CompleteContact(ctx, other.AccessToken, issue.VerificationID, code))
			require.Error(t, contacts.CompleteContact(ctx, token.AccessToken, issue.VerificationID, wrongContactCode(code)))
			var current string
			require.NoError(t, testPool.QueryRow(ctx, `SELECT email FROM "User" WHERE id=$1`, id).Scan(&current))
			require.Equal(t, old, current)
			require.NoError(t, contacts.CompleteContact(ctx, token.AccessToken, issue.VerificationID, code))
			lifecycleRejectSession(t, s, token)
			lifecycleRejectSession(t, s, other)
			var verified bool
			require.NoError(t, testPool.QueryRow(ctx, `SELECT email,email_verified FROM "User" WHERE id=$1`, id).Scan(&current, &verified))
			require.Equal(t, next, current)
			require.True(t, verified)
			fresh := lifecycleSession(t, s, id, method)
			require.Error(t, contacts.CompleteContact(ctx, fresh.AccessToken, issue.VerificationID, code))
		})
	}
}

func TestFactorRemainingConcurrentEnrollment_Integration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s, id, password := passwordChangeFixture(t)
	factors, _, crypto := lifecycleUseCases(t, s)
	token := lifecycleSession(t, s, id, "none")
	start, err := factors.Start(ctx, token.AccessToken, password, "email")
	require.NoError(t, err)
	code := lifecycleOTP(t, crypto, start.ID, "email_factor_enrollment", "email", "")
	gate := make(chan struct{})
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() { <-gate; _, err := factors.Complete(ctx, token.AccessToken, start.ID, code); results <- err }()
	}
	close(gate)
	successes := 0
	for i := 0; i < 2; i++ {
		if <-results == nil {
			successes++
		}
	}
	require.Equal(t, 1, successes)
	lifecycleRejectSession(t, s, token)
	var count int
	require.NoError(t, testPool.QueryRow(ctx, `SELECT count(*) FROM auth_email_second_factor WHERE user_id=$1`, id).Scan(&count))
	require.Equal(t, 1, count)
	_ = lifecycleSession(t, s, id, "email")
}

func TestFactorRemainingEmailConflict_Integration(t *testing.T) {
	ctx := context.Background()
	s, id, password := passwordChangeFixture(t)
	_, contacts, crypto := lifecycleUseCases(t, s)
	token := lifecycleSession(t, s, id, "none")
	repo := &user_repo.PostgresUserRepo{Pool: testPool, Queries: testQueries}
	other := builders.NewUserBuilder().Build()
	require.NoError(t, repo.Save(ctx, other))
	require.NoError(t, repo.UpdateEmailVerified(ctx, other.GetId(), true))
	var old, occupied string
	require.NoError(t, testPool.QueryRow(ctx, `SELECT email FROM "User" WHERE id=$1`, id).Scan(&old))
	require.NoError(t, testPool.QueryRow(ctx, `SELECT email FROM "User" WHERE id=$1`, other.GetId()).Scan(&occupied))
	// The unique constraint may reject an occupied destination either during
	// issuance or when applying the verified change. Neither path can change the owner.
	start, err := contacts.StartContact(ctx, token.AccessToken, "email", occupied, password)
	if err == nil {
		require.NotNil(t, start.Issue)
		code := lifecycleOTP(t, crypto, start.Issue.VerificationID, "email_contact_change", "email", occupied)
		require.ErrorIs(t, contacts.CompleteContact(ctx, token.AccessToken, start.Issue.VerificationID, code), auth.ErrContactConflict)
		var status string
		require.NoError(t, testPool.QueryRow(ctx, `SELECT status FROM verification_challenges WHERE id=$1`, start.Issue.VerificationID).Scan(&status))
		require.Equal(t, "active", status, "conflicting update must roll back challenge consumption")
	} else {
		require.ErrorIs(t, err, auth.ErrContactConflict)
	}
	var current string
	require.NoError(t, testPool.QueryRow(ctx, `SELECT email FROM "User" WHERE id=$1`, id).Scan(&current))
	require.Equal(t, old, current)
	require.NoError(t, testPool.QueryRow(ctx, `SELECT email FROM "User" WHERE id=$1`, other.GetId()).Scan(&current))
	require.Equal(t, occupied, current)
	_, err = s.Authenticate(ctx, token.AccessToken)
	require.NoError(t, err)
}

func TestFactorRemainingConcurrentContact_Integration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s, id, password := passwordChangeFixture(t)
	_, contacts, crypto := lifecycleUseCases(t, s)
	token := lifecycleSession(t, s, id, "none")
	next := "race-" + uuid.NewString() + "@example.com"
	start, err := contacts.StartContact(ctx, token.AccessToken, "email", next, password)
	require.NoError(t, err)
	require.NotNil(t, start.Issue)
	code := lifecycleOTP(t, crypto, start.Issue.VerificationID, "email_contact_change", "email", next)
	gate := make(chan struct{})
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			<-gate
			results <- contacts.CompleteContact(ctx, token.AccessToken, start.Issue.VerificationID, code)
		}()
	}
	close(gate)
	successes := 0
	for i := 0; i < 2; i++ {
		if <-results == nil {
			successes++
		}
	}
	require.Equal(t, 1, successes)
	var current, status string
	require.NoError(t, testPool.QueryRow(ctx, `SELECT u.email,c.status FROM "User" u JOIN verification_challenges c ON c.user_id=u.id WHERE u.id=$1 AND c.id=$2`, id, start.Issue.VerificationID).Scan(&current, &status))
	require.Equal(t, next, current)
	require.Equal(t, "consumed", status)
	lifecycleRejectSession(t, s, token)
}

func TestFactorRemainingExpiredEnrollment_Integration(t *testing.T) {
	ctx := context.Background()
	s, id, password := passwordChangeFixture(t)
	factors, _, _ := lifecycleUseCases(t, s)
	token := lifecycleSession(t, s, id, "none")
	start, err := factors.Start(ctx, token.AccessToken, password, "totp")
	require.NoError(t, err)
	secret := remainingSetupSecret(t, start.SetupURI)
	_, err = testPool.Exec(ctx, `UPDATE auth_factor_enrollments SET created_at=clock_timestamp()-interval '6 minutes',expires_at=clock_timestamp()-interval '1 minute' WHERE id=$1`, start.ID)
	require.NoError(t, err)
	_, err = factors.Complete(ctx, token.AccessToken, start.ID, remainingCode(t, secret))
	require.Error(t, err)
	state, err := s.Account(ctx, id)
	require.NoError(t, err)
	require.Equal(t, "none", state.FactorMethod())
	_, err = s.Authenticate(ctx, token.AccessToken)
	require.NoError(t, err)
}
