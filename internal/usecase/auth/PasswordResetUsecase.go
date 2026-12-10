package auth

import (
	"context"
	"errors"
	"time"

	"github.com/Neratus/geoguide/internal/domain"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
	"github.com/Neratus/geoguide/internal/pkg/security"
	usecase_errors "github.com/Neratus/geoguide/internal/usecase"
	"github.com/google/uuid"
)

type PasswordResetUseCase struct {
	verification *VerificationService
	limiter      interfaces.RateLimiter
	key          *security.AuthRateKey
}

func NewPasswordResetUseCase(verification *VerificationService, limiter interfaces.RateLimiter, key *security.AuthRateKey) *PasswordResetUseCase {
	return &PasswordResetUseCase{verification: verification, limiter: limiter, key: key}
}

func (uc *PasswordResetUseCase) allow(ctx context.Context, operation, identifier string, limit int, window time.Duration) (bool, error) {
	allowed, err := uc.limiter.Allow(ctx, uc.key.Key(operation, identifier), limit, window)
	if err != nil {
		return false, usecase_errors.ErrVerificationUnavailable
	}
	return allowed, nil
}

func (uc *PasswordResetUseCase) Request(ctx context.Context, rawEmail string) (uuid.UUID, error) {
	allowed, err := uc.allow(ctx, "password-forgot-ip", security.LoginClientIP(ctx), 20, 15*time.Minute)
	if err != nil {
		return uuid.Nil, err
	}
	if !allowed {
		return uuid.Nil, usecase_errors.ErrTooManyAttempts
	}
	email, err := domain.NormalizeEmail(rawEmail)
	if err != nil {
		return uuid.Nil, usecase_errors.ErrInvalidRegistration
	}
	// Always generate a fresh opaque ID, even when no email is queued.
	decoy, err := uuid.NewRandom()
	if err != nil {
		return uuid.Nil, usecase_errors.ErrVerificationUnavailable
	}
	allowed, err = uc.allow(ctx, "password-forgot-email", email, 5, time.Hour)
	if err != nil {
		return uuid.Nil, err
	}
	if !allowed {
		return decoy, nil
	}
	issue, err := uc.verification.RequestPasswordReset(ctx, email)
	if err != nil {
		return uuid.Nil, usecase_errors.ErrVerificationUnavailable
	}
	if issue == nil {
		return decoy, nil
	}
	return issue.VerificationID, nil
}

func (uc *PasswordResetUseCase) Reset(ctx context.Context, id uuid.UUID, code, password string) error {
	allowed, err := uc.allow(ctx, "password-reset-ip", security.LoginClientIP(ctx), 30, 15*time.Minute)
	if err != nil {
		return err
	}
	if !allowed {
		return usecase_errors.ErrTooManyAttempts
	}
	if id == uuid.Nil || !security.IsValidOTP(code) {
		return usecase_errors.ErrInvalidVerificationCode
	}
	allowed, err = uc.allow(ctx, "password-reset-challenge", id.String(), 20, time.Minute)
	if err != nil {
		return err
	}
	if !allowed {
		return usecase_errors.ErrTooManyAttempts
	}
	err = uc.verification.ResetPassword(ctx, id, code, password)
	if err == nil || errors.Is(err, usecase_errors.ErrInvalidRegistration) {
		return err
	}
	switch publicVerificationError(err) {
	case usecase_errors.ErrVerificationUnavailable:
		return usecase_errors.ErrVerificationUnavailable
	default:
		// Do not distinguish nonexistent, expired, used and locked challenges.
		return usecase_errors.ErrInvalidVerificationCode
	}
}
