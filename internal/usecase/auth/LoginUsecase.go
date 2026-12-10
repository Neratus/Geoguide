package auth

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Neratus/geoguide/internal/delivery/dto"
	"github.com/Neratus/geoguide/internal/domain"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
	"github.com/Neratus/geoguide/internal/pkg/security"
	usecase_errors "github.com/Neratus/geoguide/internal/usecase"
	"github.com/Neratus/geoguide/internal/usecase/authsession"
	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
)

type LoginRateLimiter interface {
	interfaces.RateLimiter
	ReserveLoginAttempt(ctx context.Context, key string, limit int, window time.Duration) (string, bool, error)
	ReleaseLoginAttempt(ctx context.Context, key, token string) error
}

type LoginUseCase struct {
	userRepo              interfaces.UserRepository
	sessions              *authsession.Service
	secondFactor          *authsession.SecondFactor
	taskQueue             interfaces.TaskQueue
	logger                *slog.Logger
	rateLimiter           LoginRateLimiter
	rateKey               *security.AuthRateKey
	verification          *VerificationService
	dummyHash             string
	accountLimit, ipLimit int
	timing                security.AuthTiming
}

// VerificationRequiredError preserves the legacy GraphQL error contract, while REST can return recovery metadata.
type VerificationRequiredError struct{ Issue *VerificationIssue }

func (e *VerificationRequiredError) Error() string { return usecase_errors.ErrEmailNotVerified.Error() }
func (e *VerificationRequiredError) Unwrap() error { return usecase_errors.ErrEmailNotVerified }

func configuredLoginLimit(name string, fallback int) (int, error) {
	raw := os.Getenv(name)
	if raw == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > 1000000 {
		return 0, errors.New("invalid login rate limit configuration")
	}
	return n, nil
}

func NewLoginUseCase(userRepo interfaces.UserRepository, sessions *authsession.Service, secondFactor *authsession.SecondFactor, taskQueue interfaces.TaskQueue, logger *slog.Logger, rateLimiter LoginRateLimiter, rateKey *security.AuthRateKey, verification *VerificationService, timing ...security.AuthTiming) (*LoginUseCase, error) {
	if userRepo == nil || sessions == nil || secondFactor == nil || taskQueue == nil || rateLimiter == nil || rateKey == nil || verification == nil {
		return nil, errors.New("missing login dependency")
	}
	if logger == nil {
		logger = slog.Default()
	}
	accountLimit, err := configuredLoginLimit("GEOGUIDE_LOGIN_RATE_LIMIT", 5)
	if err != nil {
		return nil, err
	}
	ipLimit, err := configuredLoginLimit("GEOGUIDE_LOGIN_IP_RATE_LIMIT", 30)
	if err != nil {
		return nil, err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte("geoguide-dummy-credential-never-authenticates"), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}
	var authTiming security.AuthTiming
	if len(timing) > 0 {
		authTiming = timing[0]
	}
	return &LoginUseCase{timing: authTiming, userRepo: userRepo, sessions: sessions, secondFactor: secondFactor, taskQueue: taskQueue, logger: logger, rateLimiter: rateLimiter, rateKey: rateKey, verification: verification, dummyHash: string(hash), accountLimit: accountLimit, ipLimit: ipLimit}, nil
}

func loginIdentifier(req dto.LoginUserRequest) (string, bool, error) {
	identifier, legacy := strings.TrimSpace(req.Identifier), strings.TrimSpace(req.Username)
	if identifier != "" && legacy != "" && identifier != legacy {
		return "", false, usecase_errors.ErrInvalidCredentials
	}
	if identifier == "" {
		return legacy, true, nil
	}
	return identifier, false, nil
}

func (uc *LoginUseCase) findUser(ctx context.Context, identifier string, legacy bool) (*domain.User, error) {
	// The legacy username field resolves exact usernames first; identifier resolves email first.
	if legacy || !strings.Contains(identifier, "@") {
		user, err := uc.userRepo.FindByUsername(ctx, identifier)
		if err != nil || user != nil || !strings.Contains(identifier, "@") {
			return user, err
		}
	}
	if email, err := domain.NormalizeEmail(identifier); err == nil {
		user, err := uc.userRepo.FindByEmail(ctx, email)
		if err != nil || user != nil {
			return user, err
		}
	}
	if !legacy {
		return uc.userRepo.FindByUsername(ctx, identifier)
	}
	return nil, nil
}

func (uc *LoginUseCase) allow(ctx context.Context, operation, identifier string, limit int) error {
	allowed, err := uc.rateLimiter.Allow(ctx, uc.rateKey.Key(operation, identifier), limit, uc.timing.LoginWindow())
	if err != nil {
		return usecase_errors.ErrLoginUnavailable
	}
	if !allowed {
		return usecase_errors.ErrTooManyAttempts
	}
	return nil
}

// Execute preserves the old transport contract until the password-change API is wired.
func (uc *LoginUseCase) Execute(ctx context.Context, req dto.LoginUserRequest, clientIP string, userAgent string) (*dto.LoginUserResponse, error) {
	result, err := uc.ExecuteResult(ctx, req, clientIP, userAgent)
	if err == nil && result.RequiresPasswordChange {
		return nil, usecase_errors.ErrLoginUnavailable
	}
	return result, err
}

func (uc *LoginUseCase) ExecuteResult(ctx context.Context, req dto.LoginUserRequest, _ string, userAgent string) (*dto.LoginUserResponse, error) {
	ip := security.LoginClientIP(ctx)
	if err := uc.allow(ctx, "login-ip", ip, uc.ipLimit); err != nil {
		return nil, err
	}
	identifier, legacy, err := loginIdentifier(req)
	if err != nil || identifier == "" || len(identifier) > 255 || len(req.Password) == 0 || len(req.Password) > 72 {
		return nil, usecase_errors.ErrInvalidCredentials
	}

	user, err := uc.findUser(ctx, identifier, legacy)
	if err != nil {
		return nil, usecase_errors.ErrLoginUnavailable
	}
	account := "unknown:" + strings.ToLower(identifier)
	if user != nil {
		account = "user:" + uuid.UUID(user.GetId()).String()
	}
	accountKey := uc.rateKey.Key("login-attempts", account)
	reservation, allowed, err := uc.rateLimiter.ReserveLoginAttempt(ctx, accountKey, uc.accountLimit, uc.timing.LoginWindow())
	if err != nil {
		return nil, usecase_errors.ErrLoginUnavailable
	}
	if !allowed {
		return nil, usecase_errors.ErrTooManyAttempts
	}

	hash := uc.dummyHash
	var accountState interfaces.AuthAccountState
	if user != nil {
		accountState, err = uc.sessions.Account(ctx, uuid.UUID(user.GetId()))
		if errors.Is(err, interfaces.ErrAuthSessionMissing) {
			return nil, usecase_errors.ErrInvalidCredentials
		}
		if err != nil {
			return nil, usecase_errors.ErrLoginUnavailable
		}
		hash = accountState.PasswordHash
	}
	if err := domain.ComparePassword(hash, req.Password); err != nil || user == nil {
		return nil, usecase_errors.ErrInvalidCredentials
	}
	if err := uc.rateLimiter.ReleaseLoginAttempt(ctx, accountKey, reservation); err != nil {
		return nil, usecase_errors.ErrLoginUnavailable
	}
	if accountState.Blocked {
		return nil, usecase_errors.ErrUserBlocked
	}
	if !accountState.EmailVerified {
		issue, err := uc.verification.ResumeEmailVerification(ctx, user.GetId(), hash)
		if err != nil {
			if errors.Is(err, usecase_errors.ErrTooManyAttempts) || errors.Is(err, usecase_errors.ErrVerificationCooldown) {
				return nil, err
			}
			if errors.Is(err, usecase_errors.ErrInvalidCredentials) {
				return nil, err
			}
			return nil, usecase_errors.ErrLoginUnavailable
		}
		return nil, &VerificationRequiredError{Issue: issue}
	}

	if !accountState.MeetsFactorPolicy() {
		return nil, usecase_errors.ErrTwoFactorRequired
	}
	if accountState.FactorMethod() != "none" {
		challengeID, err := uc.secondFactor.Begin(ctx, uuid.UUID(user.GetId()), accountState.AuthVersion)
		if errors.Is(err, interfaces.ErrSecondFactorLimit) {
			return nil, usecase_errors.ErrTooManyAttempts
		}
		if errors.Is(err, interfaces.ErrSecondFactorRejected) {
			return nil, usecase_errors.ErrInvalidCredentials
		}
		if err != nil {
			return nil, usecase_errors.ErrLoginUnavailable
		}
		return &dto.LoginUserResponse{RequiresTwoFactor: true, ChallengeID: challengeID, SecondFactorMethod: accountState.FactorMethod()}, nil
	}
	result, err := uc.sessions.CompleteAuthentication(ctx, uuid.UUID(user.GetId()), accountState.AuthVersion, false)
	if errors.Is(err, authsession.ErrUnauthorized) || errors.Is(err, interfaces.ErrAuthSessionMissing) || errors.Is(err, interfaces.ErrPasswordChangeProof) {
		return nil, usecase_errors.ErrInvalidCredentials
	}
	if errors.Is(err, interfaces.ErrPasswordChangeLimit) {
		return nil, usecase_errors.ErrTooManyAttempts
	}
	if err != nil {
		return nil, usecase_errors.ErrLoginUnavailable
	}
	if result.PasswordChange != nil {
		return &dto.LoginUserResponse{RequiresPasswordChange: true, PasswordChangeProof: result.PasswordChange.Secret, PasswordChangeExpiresAt: result.PasswordChange.ExpiresAt}, nil
	}
	tokens := result.Tokens
	if err := uc.taskQueue.Publish(ctx, domain.LoginNotificationTask{UserID: user.GetId(), Email: user.GetEmail(), Username: user.GetUsername(), IP: ip, UserAgent: userAgent}); err != nil {
		uc.logger.Warn("failed to queue login notification", "user_id", user.GetId())
	}
	uc.logger.Info("user logged in", "user_id", user.GetId())
	return &dto.LoginUserResponse{ID: user.GetId(), Username: user.GetUsername(), Email: user.GetEmail(), Token: tokens.AccessToken, RefreshToken: tokens.RefreshToken, AccessExpiresAt: tokens.AccessExpiresAt, SessionExpiresAt: tokens.SessionExpiresAt}, nil
}
