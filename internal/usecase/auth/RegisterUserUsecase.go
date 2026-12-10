package auth

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/Neratus/geoguide/internal/delivery/dto"
	"github.com/Neratus/geoguide/internal/domain"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
	"github.com/Neratus/geoguide/internal/pkg/security"
	usecase_errors "github.com/Neratus/geoguide/internal/usecase"
	"github.com/google/uuid"
)

type RegisterUserUseCase struct {
	verification *VerificationService
	logger       *slog.Logger
	rateLimiter  interfaces.RateLimiter
	rateKey      *security.AuthRateKey
}

func NewRegisterUserUseCase(verification *VerificationService, logger *slog.Logger, rateLimiter interfaces.RateLimiter, rateKey *security.AuthRateKey) *RegisterUserUseCase {
	return &RegisterUserUseCase{verification: verification, logger: logger, rateLimiter: rateLimiter, rateKey: rateKey}
}

func (uc *RegisterUserUseCase) Execute(ctx context.Context, req dto.RegisterUserRequest) (*dto.RegisterUserResponse, error) {
	ipAllowed, err := uc.rateLimiter.Allow(ctx, uc.rateKey.Key("register-ip", security.LoginClientIP(ctx)), 20, 15*time.Minute)
	if err != nil {
		return nil, usecase_errors.ErrRegistrationUnavailable
	}
	if !ipAllowed {
		return nil, usecase_errors.ErrTooManyAttempts
	}
	username, err := domain.NormalizeUsername(req.Username)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", usecase_errors.ErrInvalidRegistration, err)
	}
	email, err := domain.NormalizeEmail(req.Email)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", usecase_errors.ErrInvalidRegistration, err)
	}
	allowed, err := uc.rateLimiter.Allow(ctx, uc.rateKey.Key("register", email), 3, 15*time.Minute)
	if err != nil {
		return nil, usecase_errors.ErrRegistrationUnavailable
	}
	if !allowed {
		return nil, usecase_errors.ErrTooManyAttempts
	}
	if len(username) > domain.GetConfig().MaxUsernameLength {
		return nil, fmt.Errorf("%w: %v", usecase_errors.ErrInvalidRegistration, domain.ErrUsernameTooLong)
	}
	// Pending accounts have no user-chosen credential. Discard the random secret after hashing.
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return nil, usecase_errors.ErrRegistrationUnavailable
	}
	hash, err := domain.HashNewPassword(base64.RawURLEncoding.EncodeToString(secret[:]))
	if err != nil {
		return nil, usecase_errors.ErrRegistrationUnavailable
	}
	user, err := domain.NewUser(domain.UserID(uuid.Nil), username, email, hash, "", nil, "", domain.UserRoleUser)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", usecase_errors.ErrInvalidRegistration, err)
	}
	issue, err := uc.verification.CreateRegistration(ctx, user)
	if errors.Is(err, domain.ErrUserConflict) {
		return nil, usecase_errors.ErrUserAlreadyExists
	}
	if err != nil {
		uc.logger.Error("registration transaction failed")
		return nil, usecase_errors.ErrRegistrationUnavailable
	}
	uc.logger.Info("user registered", "user_id", user.GetId())
	return &dto.RegisterUserResponse{
		ID:             user.GetId(),
		Username:       user.GetUsername(),
		Email:          user.GetEmail(),
		Message:        "Account created; verification email queued",
		VerificationID: issue.VerificationID,
		ExpiresAt:      issue.ExpiresAt,
		ResendAfter:    issue.ResendAfter,
	}, nil
}
