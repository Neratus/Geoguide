package auth_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/Neratus/geoguide/internal/delivery/dto"
	"github.com/Neratus/geoguide/internal/domain"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
	"github.com/Neratus/geoguide/internal/pkg/security"
	postgreSQL "github.com/Neratus/geoguide/internal/repository/postgres/sqlc"
	user_repo "github.com/Neratus/geoguide/internal/repository/user"
	usecase_errors "github.com/Neratus/geoguide/internal/usecase"
	"github.com/Neratus/geoguide/internal/usecase/auth"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/pashagolub/pgxmock/v4"
	"github.com/stretchr/testify/require"
)

type allowAllRateLimiter struct{}

func (r *allowAllRateLimiter) Allow(ctx context.Context, key string, limit int, window time.Duration) (bool, error) {
	return true, nil
}

type restrictedRateLimiter struct{}

func (r *restrictedRateLimiter) Allow(ctx context.Context, key string, limit int, window time.Duration) (bool, error) {
	return false, nil
}

type testDeps struct {
	ctx         context.Context
	logger      *slog.Logger
	userRepo    *user_repo.PostgresUserRepo
	pgxMock     pgxmock.PgxPoolIface
	sessionSpy  *sessionRepoSpy
	rateLimiter *rateLimiterSpy
	staticMock  *staticRepoMock
}

func setupTestDeps(t *testing.T) *testDeps {
	t.Helper()

	pgxMock, err := pgxmock.NewPool()
	require.NoError(t, err)

	userRepo := &user_repo.PostgresUserRepo{
		Pool:    pgxMock,
		Queries: postgreSQL.New(pgxMock),
	}

	t.Cleanup(func() {
		if err := pgxMock.ExpectationsWereMet(); err != nil {
			t.Errorf("unmet pgx expectations: %v", err)
		}
		pgxMock.Close()
	})

	return &testDeps{
		ctx:         context.Background(),
		logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		userRepo:    userRepo,
		pgxMock:     pgxMock,
		sessionSpy:  &sessionRepoSpy{},
		rateLimiter: &rateLimiterSpy{AllowResult: true},
		staticMock:  &staticRepoMock{GetFileURLResult: "https://cdn.example.com/avatar.jpg"},
	}
}

func defaultRegisterRequest() dto.RegisterUserRequest {
	return dto.RegisterUserRequest{
		Username: "newuser",
		Email:    "new@example.com",
	}
}

func defaultGetProfileRequest(userID domain.UserID) dto.GetUserProfileRequest {
	return dto.GetUserProfileRequest{UserID: userID}
}

func defaultUpdateProfileRequest(token string) dto.UpdateUserProfileRequest {
	username := "updated_user"
	return dto.UpdateUserProfileRequest{
		Token:    token,
		Username: &username,
	}
}

func defaultLogoutRequest(token string) dto.LogoutRequest {
	return dto.LogoutRequest{Token: token}
}

func defaultMockUserRow(userID uuid.UUID) *pgxmock.Rows {
	return buildMockUserRow(userID, "testuser", "test@example.com", "hashed_password", false, nil, "")
}

func buildMockUserRow(
	userID uuid.UUID,
	username, email, passwordHash string,
	isBlocked bool,
	blockedAt *time.Time,
	blockReason string,
) *pgxmock.Rows {
	now := time.Now()
	birthDate := time.Date(1990, 1, 1, 0, 0, 0, 0, time.UTC)

	blockedAtPg := pgtype.Timestamp{Valid: false}
	if blockedAt != nil {
		blockedAtPg = pgtype.Timestamp{Time: *blockedAt, Valid: true}
	}
	blockReasonPg := pgtype.Text{Valid: false}
	if blockReason != "" {
		blockReasonPg = pgtype.Text{String: blockReason, Valid: true}
	}

	return pgxmock.NewRows([]string{
		"id", "role", "username", "email", "password_hash", "phone", "registered_at",
		"birth_date", "country_of_residence", "avatar_url", "favorite_categories",
		"is_blocked", "blocked_at", "block_reason", "email_verified", "phone_verified",
		"two_factor_enabled", "two_factor_secret", "backup_codes", "auth_version", "last_totp_step", "password_changed_at",
	}).AddRow(
		pgtype.UUID{Bytes: [16]byte(userID), Valid: true},
		"USER",
		username,
		email,
		passwordHash,
		pgtype.Text{Valid: false},
		pgtype.Timestamp{Time: now, Valid: true},
		pgtype.Date{Time: birthDate, Valid: true},
		pgtype.Text{Valid: false},
		pgtype.Text{String: "test-avatar-id", Valid: true},
		[]string{},
		pgtype.Bool{Bool: isBlocked, Valid: true},
		blockedAtPg,
		blockReasonPg,
		pgtype.Bool{Bool: true, Valid: true},
		pgtype.Bool{Bool: true, Valid: true},
		pgtype.Bool{Bool: false, Valid: true},
		pgtype.Text{Valid: false},
		[]string{},
		int64(1), int64(-1),
		pgtype.Timestamptz{Time: now, Valid: true},
	)
}

const (
	sqlMarkerFindUserByEmail     = `FindUserByEmail`
	sqlMarkerSaveUser            = `SaveUser`
	sqlMarkerUpdateEmailVerified = `UpdateEmailVerified`
	sqlMarkerUpdatePhoneVerified = `UpdatePhoneVerified`
	sqlMarkerFindUserByID        = `FindUserByID`
	sqlMarkerUpdateUser          = `UpdateUser`
	sqlMarkerFindUserByUsername  = `FindUserByUsername`
)

type sessionRepoSpy struct {
	GetCalled, ExistsCalled, DeleteCalled, SaveCodeCalled, ValidateCodeCalled, DeleteCodeCalled bool
	CapturedToken                                                                               string
	CapturedUserID                                                                              domain.UserID
	CapturedDest                                                                                interface{}
}

func (s *sessionRepoSpy) Set(ctx context.Context, key string, value interface{}, ttl time.Duration) error {
	s.CapturedToken = key
	if uid, ok := value.(domain.UserID); ok {
		s.CapturedUserID = uid
	}
	return nil
}
func (s *sessionRepoSpy) Get(ctx context.Context, key string, dest interface{}) error {
	s.GetCalled, s.CapturedToken, s.CapturedDest = true, key, dest
	if ptr, ok := dest.(*uuid.UUID); ok {
		*ptr = s.CapturedUserID
	}
	return nil
}
func (s *sessionRepoSpy) Delete(ctx context.Context, key string) error {
	s.DeleteCalled, s.CapturedToken = true, key
	return nil
}
func (s *sessionRepoSpy) Exists(ctx context.Context, key string) bool {
	s.ExistsCalled, s.CapturedToken = true, key
	return true
}
func (s *sessionRepoSpy) Save_code(ctx context.Context, userID domain.UserID, contact, purpose, code string, ttl time.Duration) error {
	s.SaveCodeCalled, s.CapturedUserID = true, userID
	return nil
}
func (s *sessionRepoSpy) Validate_code(ctx context.Context, userID domain.UserID, contact, purpose, code string) (bool, error) {
	s.ValidateCodeCalled, s.CapturedUserID = true, userID
	return true, nil
}
func (s *sessionRepoSpy) Delete_code(ctx context.Context, userID domain.UserID, contact, purpose string) error {
	s.DeleteCodeCalled, s.CapturedUserID = true, userID
	return nil
}
func (s *sessionRepoSpy) CreateTwoFactorChallenge(ctx context.Context, userID domain.UserID) (string, error) {
	return "", nil
}
func (s *sessionRepoSpy) GetUserIDByChallenge(ctx context.Context, challengeID string) (domain.UserID, error) {
	return uuid.Nil, nil
}
func (s *sessionRepoSpy) DeleteChallenge(ctx context.Context, challengeID string) error { return nil }

type staticRepoMock struct {
	GetFileURLResult string
	GetFileURLError  error
}

func (m *staticRepoMock) Save(context.Context, *domain.StaticPage, io.Reader) error { return nil }
func (m *staticRepoMock) FindByID(ctx context.Context, id uuid.UUID) (*domain.StaticPage, error) {
	return nil, nil
}
func (m *staticRepoMock) Update(context.Context, *domain.StaticPage, io.Reader) error { return nil }
func (m *staticRepoMock) UploadFile(ctx context.Context, objectName string, reader io.Reader, size int64, contentType string) error {
	return nil
}
func (m *staticRepoMock) Delete(ctx context.Context, id uuid.UUID) error      { return nil }
func (m *staticRepoMock) DeleteFile(ctx context.Context, fileID string) error { return nil }
func (m *staticRepoMock) FindBySlug(ctx context.Context, slug string) (*domain.StaticPage, error) {
	return nil, nil
}
func (m *staticRepoMock) GetFile(context.Context, domain.ImageID) (io.ReadCloser, error) {
	return nil, nil
}
func (m *staticRepoMock) GetFileURL(ctx context.Context, fileID string) (string, error) {
	return m.GetFileURLResult, m.GetFileURLError
}

type rateLimiterSpy struct {
	AllowResult bool
	AllowError  error
}

func (r *rateLimiterSpy) Allow(ctx context.Context, key string, limit int, window time.Duration) (bool, error) {
	return r.AllowResult, r.AllowError
}

type mockSessionForUpdate struct{ getError error }

func (m *mockSessionForUpdate) Set(ctx context.Context, key string, value interface{}, ttl time.Duration) error {
	return nil
}
func (m *mockSessionForUpdate) Get(ctx context.Context, key string, dest interface{}) error {
	if m.getError != nil {
		return m.getError
	}
	return nil
}
func (m *mockSessionForUpdate) Delete(ctx context.Context, key string) error { return nil }
func (m *mockSessionForUpdate) Exists(ctx context.Context, key string) bool  { return true }
func (m *mockSessionForUpdate) Save_code(ctx context.Context, userID domain.UserID, contact, purpose, code string, ttl time.Duration) error {
	return nil
}
func (m *mockSessionForUpdate) Validate_code(ctx context.Context, userID domain.UserID, contact, purpose, code string) (bool, error) {
	return false, nil
}
func (m *mockSessionForUpdate) Delete_code(ctx context.Context, userID domain.UserID, contact, purpose string) error {
	return nil
}
func (m *mockSessionForUpdate) CreateTwoFactorChallenge(ctx context.Context, userID domain.UserID) (string, error) {
	return "", nil
}
func (m *mockSessionForUpdate) GetUserIDByChallenge(ctx context.Context, challengeID string) (domain.UserID, error) {
	return uuid.Nil, nil
}
func (m *mockSessionForUpdate) DeleteChallenge(ctx context.Context, challengeID string) error {
	return nil
}

func testVerificationCrypto(t *testing.T) (*security.VerificationCrypto, *security.AuthRateKey) {
	t.Helper()
	key := func(n byte) string { return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{n}, 32)) }
	crypto, err := security.NewVerificationCryptoFromBase64(key(1), key(2))
	require.NoError(t, err)
	rate, err := security.NewAuthRateKey(key(3), key(1), key(2))
	require.NoError(t, err)
	return crypto, rate
}

type registrationTestRepo struct{ tx *registrationTestTx }

func (r registrationTestRepo) WithinVerificationTx(_ context.Context, fn func(interfaces.VerificationTx) error) error {
	return fn(r.tx)
}

type registrationTestTx struct {
	interfaces.VerificationTx
	user         *domain.User
	id           uuid.UUID
	challenge    *domain.VerificationChallenge
	notification *domain.OutboxNotification
	insertErr    error
}

func (tx *registrationTestTx) InsertUser(_ context.Context, u *domain.User) (domain.UserID, error) {
	tx.user = u
	return tx.id, tx.insertErr
}
func (tx *registrationTestTx) InsertChallenge(_ context.Context, c *domain.VerificationChallenge) error {
	tx.challenge = c
	return nil
}
func (tx *registrationTestTx) InsertNotification(_ context.Context, n *domain.OutboxNotification) error {
	tx.notification = n
	return nil
}

func TestRegisterUserUseCase_Classical(t *testing.T) {
	crypto, key := testVerificationCrypto(t)
	tx := &registrationTestTx{id: uuid.New()}
	service, err := auth.NewVerificationService(registrationTestRepo{tx}, crypto)
	require.NoError(t, err)
	uc := auth.NewRegisterUserUseCase(service, slog.New(slog.NewTextHandler(io.Discard, nil)), &allowAllRateLimiter{}, key)
	req := defaultRegisterRequest()
	res, err := uc.Execute(context.Background(), req)
	require.NoError(t, err)
	require.Equal(t, tx.id, res.ID)
	require.False(t, tx.user.IsEmailVerified())
	require.NotEmpty(t, tx.user.GetPasswordHash())
	require.Error(t, domain.ComparePassword(tx.user.GetPasswordHash(), "a long test passphrase"))
	require.Equal(t, tx.challenge.ID, res.VerificationID)
	require.Equal(t, tx.challenge.ID, tx.notification.ChallengeID)
	require.Len(t, tx.challenge.CodeMAC, 32)
	binding := security.OTPBinding{ChallengeID: tx.challenge.ID, UserID: tx.id, Channel: string(tx.challenge.Channel), Contact: tx.challenge.Contact, Purpose: string(tx.challenge.Purpose)}
	code, err := crypto.DecryptOTP(tx.notification.ID, binding, tx.notification.EncryptedPayload)
	require.NoError(t, err)
	require.True(t, crypto.VerifyOTP(binding, code, tx.challenge.CodeMAC))
	tx.insertErr = domain.ErrUserConflict
	_, err = uc.Execute(context.Background(), req)
	require.ErrorIs(t, err, usecase_errors.ErrUserAlreadyExists)
	req.Email = "invalid-email"
	_, err = uc.Execute(context.Background(), req)
	require.ErrorIs(t, err, usecase_errors.ErrInvalidRegistration)
	restricted := auth.NewRegisterUserUseCase(service, slog.Default(), &restrictedRateLimiter{}, key)
	_, err = restricted.Execute(context.Background(), req)
	require.ErrorIs(t, err, usecase_errors.ErrTooManyAttempts)
}

func TestGetUserProfileUseCase_Classical(t *testing.T) {
	t.Run("Success_GetProfile", func(t *testing.T) {
		deps := setupTestDeps(t)
		uc := auth.NewGetUserProfileUseCase(deps.userRepo, deps.sessionSpy, deps.staticMock, deps.logger)
		userID := uuid.New()

		deps.pgxMock.ExpectQuery(sqlMarkerFindUserByID).WithArgs(pgxmock.AnyArg()).WillReturnRows(defaultMockUserRow(userID))

		resp, err := uc.Execute(deps.ctx, defaultGetProfileRequest(userID))

		require.NoError(t, err)
		require.Equal(t, "https://cdn.example.com/avatar.jpg", resp.AvatarURL)
		require.Equal(t, "testuser", resp.Username)
	})

	t.Run("Error_UserNotFound", func(t *testing.T) {
		deps := setupTestDeps(t)
		uc := auth.NewGetUserProfileUseCase(deps.userRepo, deps.sessionSpy, deps.staticMock, deps.logger)

		deps.pgxMock.ExpectQuery(sqlMarkerFindUserByID).WithArgs(pgxmock.AnyArg()).WillReturnError(errors.New("no rows"))

		resp, err := uc.Execute(deps.ctx, defaultGetProfileRequest(uuid.New()))
		require.Error(t, err)
		require.Contains(t, err.Error(), "no rows")
		require.Nil(t, resp)
	})
}

func TestUpdateUserProfileUseCase_Classical(t *testing.T) {
	t.Run("Success_UpdateProfile", func(t *testing.T) {
		deps := setupTestDeps(t)
		userID := uuid.New()
		deps.sessionSpy.CapturedUserID = userID

		uc := auth.NewUpdateUserProfileUseCase(deps.userRepo, deps.sessionSpy, deps.logger)
		req := defaultUpdateProfileRequest("valid-token-123")

		deps.pgxMock.ExpectQuery(sqlMarkerFindUserByID).WithArgs(pgxmock.AnyArg()).WillReturnRows(defaultMockUserRow(userID))
		deps.pgxMock.ExpectExec("UpdateProfileFields").WithArgs(pgxmock.AnyArg(), pgxmock.AnyArg(), pgxmock.AnyArg(), pgxmock.AnyArg(), pgxmock.AnyArg(), pgxmock.AnyArg(), pgxmock.AnyArg()).WillReturnResult(pgxmock.NewResult("UPDATE", 1))
		deps.pgxMock.ExpectQuery(sqlMarkerFindUserByID).WithArgs(pgxmock.AnyArg()).WillReturnRows(buildMockUserRow(userID, "updated_user", "test@example.com", "hash", false, nil, ""))

		resp, err := uc.Execute(deps.ctx, req)
		require.NoError(t, err)
		require.Equal(t, "updated_user", resp.Username)
	})

	t.Run("Error_InvalidSession", func(t *testing.T) {
		deps := setupTestDeps(t)
		uc := auth.NewUpdateUserProfileUseCase(deps.userRepo, &mockSessionForUpdate{getError: errors.New("invalid")}, deps.logger)

		resp, err := uc.Execute(deps.ctx, defaultUpdateProfileRequest("bad-token"))
		require.ErrorIs(t, err, usecase_errors.ErrInvalidSession)
		require.Nil(t, resp)
	})

	t.Run("Error_UserBlocked", func(t *testing.T) {
		deps := setupTestDeps(t)
		userID := uuid.New()
		deps.sessionSpy.CapturedUserID = userID
		uc := auth.NewUpdateUserProfileUseCase(deps.userRepo, deps.sessionSpy, deps.logger)

		blockedTime := time.Now().Add(-time.Hour)
		deps.pgxMock.ExpectQuery(sqlMarkerFindUserByID).WithArgs(pgxmock.AnyArg()).
			WillReturnRows(buildMockUserRow(userID, "blocked_user", "test@example.com", "hash", true, &blockedTime, "Spam"))

		resp, err := uc.Execute(deps.ctx, defaultUpdateProfileRequest("token"))
		require.ErrorIs(t, err, usecase_errors.ErrUserBlocked)
		require.Nil(t, resp)
	})
}
