//go:build postgres
// +build postgres

package auth_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"log"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Neratus/geoguide/internal/delivery/dto"
	"github.com/Neratus/geoguide/internal/domain"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
	"github.com/Neratus/geoguide/internal/mocks/builders"
	"github.com/Neratus/geoguide/internal/pkg/jwt"
	"github.com/Neratus/geoguide/internal/pkg/security"
	configPkg "github.com/Neratus/geoguide/internal/repository/config"
	postgreSQL "github.com/Neratus/geoguide/internal/repository/postgres/sqlc"
	session_repo "github.com/Neratus/geoguide/internal/repository/session"
	user_repo "github.com/Neratus/geoguide/internal/repository/user"
	usecase_errors "github.com/Neratus/geoguide/internal/usecase"
	"github.com/Neratus/geoguide/internal/usecase/auth"
	"github.com/Neratus/geoguide/internal/usecase/authsession"
	"github.com/go-redis/redis/v8"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pquerna/otp/totp"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
)

var testPool *pgxpool.Pool
var testQueries *postgreSQL.Queries
var testRedisClient *redis.Client
var testSession *session_repo.RedisSessionRepo

func setupPostgresForMain(baseConnStr, migrationsPath string) (*pgxpool.Pool, func(), error) {
	ctx := context.Background()
	schema := "test_" + strings.ReplaceAll(uuid.NewString(), "-", "")

	admin, err := pgx.Connect(ctx, baseConnStr)
	if err != nil {
		return nil, nil, fmt.Errorf("admin connect: %w", err)
	}
	if _, err := admin.Exec(ctx, `CREATE SCHEMA "`+schema+`"`); err != nil {
		_ = admin.Close(ctx)
		return nil, nil, fmt.Errorf("create schema: %w", err)
	}
	_ = admin.Close(ctx)

	poolCfg, err := pgxpool.ParseConfig(baseConnStr)
	if err != nil {
		return nil, nil, fmt.Errorf("parse config: %w", err)
	}
	if poolCfg.ConnConfig.RuntimeParams == nil {
		poolCfg.ConnConfig.RuntimeParams = make(map[string]string)
	}
	poolCfg.ConnConfig.RuntimeParams["search_path"] = schema

	sqlDB := stdlib.OpenDB(*poolCfg.ConnConfig)
	if err := goose.SetDialect("postgres"); err != nil {
		sqlDB.Close()
		return nil, nil, fmt.Errorf("goose dialect: %w", err)
	}
	if err := goose.Up(sqlDB, migrationsPath); err != nil {
		sqlDB.Close()
		return nil, nil, fmt.Errorf("goose up: %w", err)
	}
	sqlDB.Close()

	pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
	if err != nil {
		return nil, nil, fmt.Errorf("pool: %w", err)
	}

	teardown := func() {
		pool.Close()
		c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		conn, err := pgx.Connect(c, baseConnStr)
		if err == nil {
			_, _ = conn.Exec(c, `DROP SCHEMA "`+schema+`" CASCADE`)
			_ = conn.Close(c)
		}
	}
	return pool, teardown, nil
}

func TestMain(m *testing.M) {
	cfg, err := configPkg.LoadIsolatedTest()
	if err != nil {
		log.Fatalf("Failed to load test config: %v", err)
	}

	pool, teardownPG, err := setupPostgresForMain(cfg.PostgresConnString(), "../../../migrations")
	if err != nil {
		log.Fatalf("setup postgres: %v", err)
	}
	testPool = pool
	testQueries = postgreSQL.New(pool)

	var testImageID domain.ImageID
	testSlug := "test-auth-image-" + uuid.NewString()[:8]
	if err := pool.QueryRow(context.Background(),
		`INSERT INTO "StaticPage" (slug, title) VALUES ($1, 'Test') RETURNING id`, testSlug).
		Scan(&testImageID); err != nil {
		log.Fatalf("Failed to create test StaticPage: %v", err)
	}
	builders.DefaultImageID = testImageID

	addr := fmt.Sprintf("%s:%d", cfg.Database.Redis.Host, cfg.Database.Redis.Port)
	dbIndex := 1 + int(uuid.New()[15])%15

	testRedisClient = redis.NewClient(&redis.Options{
		Addr:     addr,
		Password: cfg.Database.Redis.Password,
		DB:       dbIndex,
	})
	if err := testRedisClient.Ping(context.Background()).Err(); err != nil {
		log.Fatalf("redis ping (db=%d): %v", dbIndex, err)
	}
	if err := testRedisClient.FlushDB(context.Background()).Err(); err != nil {
		log.Fatalf("redis flushdb (db=%d): %v", dbIndex, err)
	}
	log.Printf("auth integration tests use redis db=%d", dbIndex)

	testSession = session_repo.NewSessionRepoWithClient(testRedisClient)

	domain.SetConfig(domain.GetConfig())

	code := m.Run()

	_ = testRedisClient.FlushDB(context.Background()).Err()
	_ = testRedisClient.Close()
	teardownPG()
	os.Exit(code)
}

func setupTest(t *testing.T) *user_repo.PostgresUserRepo {
	t.Helper()

	if err := testRedisClient.FlushDB(context.Background()).Err(); err != nil {
		t.Fatalf("redis flush: %v", err)
	}

	repo := &user_repo.PostgresUserRepo{Pool: testPool, Queries: testQueries}

	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		tables := []string{"Review", "TripPlace", "Trip", "Place", "City", "Country", "User"}
		for _, table := range tables {
			_, _ = testPool.Exec(ctx, "TRUNCATE TABLE \""+table+"\" RESTART IDENTITY CASCADE;")
		}
		_ = testRedisClient.FlushDB(context.Background()).Err()
	})

	return repo
}

func newTestLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

type notifierSpy struct {
	EmailSent     bool
	LastCode      string
	LastRecipient string
}

func (n *notifierSpy) Send(ctx context.Context, msg interfaces.NotifyMessage) error { return nil }
func (n *notifierSpy) SendTemplate(ctx context.Context, to, templateName string, data interface{}) error {
	return nil
}
func (n *notifierSpy) SendWelcomeEmail(ctx context.Context, to, username string) error { return nil }
func (n *notifierSpy) SendUserBlockedNotification(ctx context.Context, to, username, reason string) error {
	return nil
}
func (n *notifierSpy) SendUserUnblockedNotification(ctx context.Context, to, username string) error {
	return nil
}
func (n *notifierSpy) SendLoginNotification(ctx context.Context, to, username, ip, userAgent string) error {
	return nil
}
func (n *notifierSpy) SendVerificationEmail(ctx context.Context, to, code string) error {
	n.EmailSent = true
	n.LastCode = code
	n.LastRecipient = to
	return nil
}

type staticStub struct{}

func (s *staticStub) Save(ctx context.Context, page *domain.StaticPage, reader io.Reader) error {
	return nil
}
func (s *staticStub) FindByID(ctx context.Context, id uuid.UUID) (*domain.StaticPage, error) {
	return nil, nil
}
func (s *staticStub) Update(ctx context.Context, page *domain.StaticPage, reader io.Reader) error {
	return nil
}
func (s *staticStub) UploadFile(ctx context.Context, objectName string, reader io.Reader, size int64, contentType string) error {
	return nil
}
func (s *staticStub) Delete(ctx context.Context, id uuid.UUID) error      { return nil }
func (s *staticStub) DeleteFile(ctx context.Context, fileID string) error { return nil }
func (s *staticStub) FindBySlug(ctx context.Context, slug string) (*domain.StaticPage, error) {
	return nil, nil
}
func (s *staticStub) GetFile(ctx context.Context, fileID domain.ImageID) (io.ReadCloser, error) {
	return nil, nil
}
func (s *staticStub) GetFileURL(ctx context.Context, fileID string) (string, error) {
	return "https://cdn.example.com/" + fileID, nil
}

func TestRegisterAndVerify_Integration(t *testing.T) {
	ctx := context.Background()
	repo := setupTest(t)
	crypto, key := testVerificationCrypto(t)
	service, err := auth.NewVerificationService(repo, crypto)
	require.NoError(t, err)
	uc := auth.NewRegisterUserUseCase(service, newTestLogger(), &allowAllRateLimiter{}, key)
	verify := auth.NewVerifyContactUseCase(service, &allowAllRateLimiter{}, key)
	req := dto.RegisterUserRequest{Username: "registration_test", Email: "registration@example.com"}
	res, err := uc.Execute(ctx, req)
	require.NoError(t, err)
	pending, err := repo.FindByID(ctx, res.ID)
	require.NoError(t, err)
	require.False(t, pending.IsEmailVerified())
	require.NotEmpty(t, pending.GetPasswordHash())
	initialHash := pending.GetPasswordHash()
	require.Error(t, domain.ComparePassword(initialHash, "owner test passphrase"))
	db := stdlib.OpenDB(*testPool.Config().ConnConfig)
	defer db.Close()
	accounts, err := user_repo.NewPostgresAuthAccountReader(db)
	require.NoError(t, err)
	signer, err := jwt.NewAccessSigner(bytes.Repeat([]byte{4}, 32))
	require.NoError(t, err)
	sessions, err := authsession.New(testSession, accounts, signer)
	require.NoError(t, err)
	state, err := sessions.Account(ctx, res.ID)
	require.NoError(t, err)
	_, err = sessions.Issue(ctx, res.ID, state.AuthVersion, false)
	require.ErrorIs(t, err, authsession.ErrUnauthorized)
	_, err = uc.Execute(ctx, req)
	require.ErrorIs(t, err, usecase_errors.ErrUserAlreadyExists)
	job, err := repo.ClaimVerification(ctx)
	require.NoError(t, err)
	require.NotNil(t, job)
	require.Equal(t, res.VerificationID, job.ChallengeID)
	code, err := crypto.DecryptOTP(job.ID, security.OTPBinding{ChallengeID: job.ChallengeID, UserID: job.UserID, Channel: string(job.Channel), Contact: job.Contact, Purpose: string(job.Purpose)}, job.Payload)
	require.NoError(t, err)
	wrong := "000000"
	if code == wrong {
		wrong = "111111"
	}
	input := dto.VerifyContactRequest{VerificationID: res.VerificationID, Code: wrong, NewPassword: "owner test passphrase"}
	require.ErrorIs(t, verify.Execute(ctx, input), usecase_errors.ErrInvalidVerificationCode)
	pending, err = repo.FindByID(ctx, res.ID)
	require.NoError(t, err)
	require.False(t, pending.IsEmailVerified())
	require.Equal(t, initialHash, pending.GetPasswordHash())
	input.Code = code
	missingPassword := input
	missingPassword.NewPassword = ""
	require.ErrorIs(t, verify.Execute(ctx, missingPassword), usecase_errors.ErrInvalidRegistration)
	require.NoError(t, verify.Execute(ctx, input))
	require.Error(t, verify.Execute(ctx, input))
	user, err := repo.FindByID(ctx, res.ID)
	require.NoError(t, err)
	require.True(t, user.IsEmailVerified())
	require.NoError(t, domain.ComparePassword(user.GetPasswordHash(), input.NewPassword))
	require.NotEqual(t, initialHash, user.GetPasswordHash())
}

func TestPendingRegistrationRecovery_Integration(t *testing.T) {
	ctx := context.Background()
	repo := setupTest(t)
	crypto, key := testVerificationCrypto(t)
	service, err := auth.NewVerificationService(repo, crypto)
	require.NoError(t, err)
	register := auth.NewRegisterUserUseCase(service, newTestLogger(), &allowAllRateLimiter{}, key)
	recovery := auth.NewPasswordResetUseCase(service, &allowAllRateLimiter{}, key)
	verify := auth.NewVerifyContactUseCase(service, &allowAllRateLimiter{}, key)
	res, err := register.Execute(ctx, dto.RegisterUserRequest{Username: "pending_recovery", Email: "pending@example.com"})
	require.NoError(t, err)
	registration, err := repo.ClaimVerification(ctx)
	require.NoError(t, err)
	require.NotNil(t, registration)
	require.Equal(t, res.VerificationID, registration.ChallengeID)
	oldCode, err := crypto.DecryptOTP(registration.ID, security.OTPBinding{ChallengeID: registration.ChallengeID, UserID: registration.UserID, Channel: registration.Channel, Contact: registration.Contact, Purpose: registration.Purpose}, registration.Payload)
	require.NoError(t, err)
	resetID, err := recovery.Request(ctx, res.Email)
	require.NoError(t, err)
	job, err := repo.ClaimVerification(ctx)
	require.NoError(t, err)
	require.NotNil(t, job)
	require.Equal(t, resetID, job.ChallengeID)
	require.Equal(t, string(domain.VerificationPurposeReset), job.Purpose)
	code, err := crypto.DecryptOTP(job.ID, security.OTPBinding{ChallengeID: job.ChallengeID, UserID: job.UserID, Channel: job.Channel, Contact: job.Contact, Purpose: job.Purpose}, job.Payload)
	require.NoError(t, err)
	password := "recovered test passphrase"
	require.NoError(t, recovery.Reset(ctx, resetID, code, password))
	user, err := repo.FindByID(ctx, res.ID)
	require.NoError(t, err)
	require.True(t, user.IsEmailVerified())
	require.NoError(t, domain.ComparePassword(user.GetPasswordHash(), password))
	require.ErrorIs(t, verify.Execute(ctx, dto.VerifyContactRequest{VerificationID: res.VerificationID, Code: oldCode, NewPassword: "another test passphrase"}), usecase_errors.ErrInvalidVerificationCode)
	require.ErrorIs(t, recovery.Reset(ctx, resetID, code, "another test passphrase"), usecase_errors.ErrInvalidVerificationCode)
}

func TestGetUserProfileUseCase_Integration(t *testing.T) {
	ctx := context.Background()
	logger := newTestLogger()
	userRepo := setupTest(t)
	staticRepo := &staticStub{}

	uc := auth.NewGetUserProfileUseCase(userRepo, testSession, staticRepo, logger)

	t.Run("Success_GetProfile", func(t *testing.T) {
		user := builders.NewUserBuilder().
			WithUsername("profile_user").
			WithEmail("profile@example.com").
			Build()
		require.NoError(t, userRepo.Save(ctx, user))

		req := dto.GetUserProfileRequest{UserID: user.GetId()}
		resp, err := uc.Execute(ctx, req)

		require.NoError(t, err)
		require.Equal(t, "profile_user", resp.Username)
		require.Equal(t, "profile@example.com", resp.Email)
	})

	t.Run("Error_UserNotFound", func(t *testing.T) {
		req := dto.GetUserProfileRequest{UserID: domain.UserID(uuid.New())}
		resp, err := uc.Execute(ctx, req)

		require.Error(t, err)
		require.Nil(t, resp)
	})
}

func TestUpdateUserProfileUseCase_Integration(t *testing.T) {
	ctx := context.Background()
	logger := newTestLogger()
	userRepo := setupTest(t)

	uc := auth.NewUpdateUserProfileUseCase(userRepo, testSession, logger)

	t.Run("Success_UpdateProfile", func(t *testing.T) {
		user := builders.NewUserBuilder().
			WithUsername("old_name").
			WithEmail("update@example.com").
			Build()
		require.NoError(t, userRepo.Save(ctx, user))

		require.NoError(t, testSession.Set(ctx, "valid-token", uuid.UUID(user.GetId()), time.Hour))

		var rt uuid.UUID
		require.NoError(t, testSession.Get(ctx, "valid-token", &rt))
		require.Equal(t, uuid.UUID(user.GetId()), rt)

		newUsername := "updated_user"
		req := dto.UpdateUserProfileRequest{
			Token:    "valid-token",
			Username: &newUsername,
		}

		resp, err := uc.Execute(ctx, req)

		require.NoError(t, err)
		require.Equal(t, "updated_user", resp.Username)

		updatedUser, err := userRepo.FindByID(ctx, user.GetId())
		require.NoError(t, err)
		require.Equal(t, "updated_user", updatedUser.GetUsername())
	})

	t.Run("Error_InvalidSession", func(t *testing.T) {
		newUsername := "hacker"
		req := dto.UpdateUserProfileRequest{
			Token:    "non-existent-token",
			Username: &newUsername,
		}

		resp, err := uc.Execute(ctx, req)

		require.ErrorIs(t, err, usecase_errors.ErrInvalidSession)
		require.Nil(t, resp)
	})

	t.Run("Error_UserBlocked", func(t *testing.T) {
		user := builders.NewUserBuilder().Build()
		require.NoError(t, userRepo.Save(ctx, user))
		require.NoError(t, userRepo.BlockUser(ctx, user.GetId(), "Spam"))

		require.NoError(t, testSession.Set(ctx, "blocked-token", uuid.UUID(user.GetId()), time.Hour))

		newUsername := "blocked_user"
		req := dto.UpdateUserProfileRequest{
			Token:    "blocked-token",
			Username: &newUsername,
		}

		resp, err := uc.Execute(ctx, req)

		require.ErrorIs(t, err, usecase_errors.ErrUserBlocked)
		require.Nil(t, resp)
	})
}

func TestLogoutUseCase_Integration(t *testing.T) {
	ctx := context.Background()
	repo := setupTest(t)
	user := builders.NewUserBuilder().Build()
	require.NoError(t, repo.Save(ctx, user))
	require.NoError(t, repo.UpdateEmailVerified(ctx, user.GetId(), true))
	db := stdlib.OpenDB(*testPool.Config().ConnConfig)
	defer db.Close()
	accounts, err := user_repo.NewPostgresAuthAccountReader(db)
	require.NoError(t, err)
	signer, err := jwt.NewAccessSigner(bytes.Repeat([]byte{4}, 32))
	require.NoError(t, err)
	sessions, err := authsession.New(testSession, accounts, signer)
	require.NoError(t, err)
	state, err := sessions.Account(ctx, user.GetId())
	require.NoError(t, err)
	tokens, err := sessions.Issue(ctx, user.GetId(), state.AuthVersion, false)
	require.NoError(t, err)
	uc := auth.NewLogoutUseCase(sessions, newTestLogger())
	res, err := uc.Execute(ctx, dto.LogoutRequest{Token: tokens.AccessToken})
	require.NoError(t, err)
	require.True(t, res.Success)
	_, err = sessions.Authenticate(ctx, tokens.AccessToken)
	require.Error(t, err)
	_, err = uc.Execute(ctx, dto.LogoutRequest{Token: "fake-token"})
	require.ErrorIs(t, err, usecase_errors.ErrInvalidSession)
}

func TestProfileUpdatePreservesCredentials_Integration(t *testing.T) {
	ctx := context.Background()
	repo := setupTest(t)
	user := builders.NewUserBuilder().Build()
	user.SetBirthDate(nil)
	user.SetFavoriteCategories([]string{"museum"})
	require.NoError(t, repo.Save(ctx, user))
	require.NoError(t, testSession.Set(ctx, "profile-test-token", uuid.UUID(user.GetId()), time.Hour))
	newHash, err := domain.HashNewPassword("new test passphrase")
	require.NoError(t, err)
	_, err = testPool.Exec(ctx, `UPDATE "User" SET password_hash=$2 WHERE id=$1`, user.GetId(), newHash)
	require.NoError(t, err)
	username := "profile_test_updated"
	uc := auth.NewUpdateUserProfileUseCase(repo, testSession, newTestLogger())
	res, err := uc.Execute(ctx, dto.UpdateUserProfileRequest{Token: "profile-test-token", Username: &username})
	require.NoError(t, err)
	require.Empty(t, res.BirthDate)
	require.Equal(t, []string{"museum"}, res.FavoriteCategories)
	current, err := repo.FindByID(ctx, user.GetId())
	require.NoError(t, err)
	require.Equal(t, newHash, current.GetPasswordHash())
	require.Equal(t, username, current.GetUsername())
}

// A deterministic key exists only in this test fixture; never use it in a deployment.
func integrationTOTPKeyring(t *testing.T) *security.TOTPKeyring {
	t.Helper()
	t.Setenv(security.TOTPKeysEnv, "fixture:"+base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x69}, 32)))
	t.Setenv(security.TOTPActiveKeyEnv, "fixture")
	ring, err := security.LoadTOTPKeyring("", "", "", "")
	require.NoError(t, err)
	return ring
}

func TestTwoFactorSetupCannotReplaceExisting_Integration(t *testing.T) {
	ctx := context.Background()
	repo := setupTest(t)
	ring := integrationTOTPKeyring(t)
	repo.ConfigureTOTPKeys(ring)
	user := builders.NewUserBuilder().Build()
	require.NoError(t, repo.Save(ctx, user))
	first, err := totp.Generate(totp.GenerateOpts{Issuer: "GeoGuide-test", AccountName: "first"})
	require.NoError(t, err)
	replacement, err := totp.Generate(totp.GenerateOpts{Issuer: "GeoGuide-test", AccountName: "replacement"})
	require.NoError(t, err)
	require.NoError(t, repo.UpdateEmailVerified(ctx, user.GetId(), false))
	require.Error(t, repo.EnableTwoFactor(ctx, user.GetId(), first.Secret(), []string{}))
	require.NoError(t, repo.UpdateEmailVerified(ctx, user.GetId(), true))
	require.NoError(t, repo.EnableTwoFactor(ctx, user.GetId(), first.Secret(), []string{}))
	require.Error(t, repo.EnableTwoFactor(ctx, user.GetId(), replacement.Secret(), []string{}))
	var stored string
	require.NoError(t, testPool.QueryRow(ctx, `SELECT two_factor_secret FROM "User" WHERE id=$1`, user.GetId()).Scan(&stored))
	require.True(t, strings.HasPrefix(stored, "totp:v1:fixture:"), "secret is not an encrypted envelope")
	require.True(t, stored != first.Secret(), "plaintext secret stored")
	actual, err := ring.Decrypt(uuid.UUID(user.GetId()), stored)
	require.NoError(t, err)
	require.True(t, actual == first.Secret(), "existing factor changed")
}
