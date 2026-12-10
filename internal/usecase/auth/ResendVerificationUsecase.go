package auth

import (
	"context"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
	"github.com/Neratus/geoguide/internal/pkg/security"
	usecase_errors "github.com/Neratus/geoguide/internal/usecase"
	"github.com/google/uuid"
	"time"
)

type ResendVerificationUseCase struct {
	verification *VerificationService
	rateLimiter  interfaces.RateLimiter
	rateKey      *security.AuthRateKey
}

func NewResendVerificationUseCase(verification *VerificationService, rateLimiter interfaces.RateLimiter, rateKey *security.AuthRateKey) *ResendVerificationUseCase {
	return &ResendVerificationUseCase{verification: verification, rateLimiter: rateLimiter, rateKey: rateKey}
}

func (uc *ResendVerificationUseCase) Execute(ctx context.Context, id uuid.UUID) (*VerificationIssue, error) {
	ipAllowed, err := uc.rateLimiter.Allow(ctx, uc.rateKey.Key("resend-ip", security.LoginClientIP(ctx)), 20, 15*time.Minute)
	if err != nil {
		return nil, usecase_errors.ErrVerificationUnavailable
	}
	if !ipAllowed {
		return nil, usecase_errors.ErrTooManyAttempts
	}
	if id == uuid.Nil {
		return nil, usecase_errors.ErrInvalidVerificationCode
	}
	allowed, err := uc.rateLimiter.Allow(ctx, uc.rateKey.Key("resend", id.String()), 10, time.Minute)
	if err != nil {
		return nil, usecase_errors.ErrVerificationUnavailable
	}
	if !allowed {
		return nil, usecase_errors.ErrTooManyAttempts
	}
	issue, err := uc.verification.ResendEmail(ctx, id)
	return issue, publicVerificationError(err)
}
