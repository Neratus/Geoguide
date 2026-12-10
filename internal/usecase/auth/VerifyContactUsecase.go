package auth

import (
	"context"
	"errors"
	"time"

	"github.com/Neratus/geoguide/internal/delivery/dto"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
	"github.com/Neratus/geoguide/internal/pkg/security"
	usecase_errors "github.com/Neratus/geoguide/internal/usecase"
	"github.com/google/uuid"
)

type VerifyContactUseCase struct {
	verification *VerificationService
	rateLimiter  interfaces.RateLimiter
	rateKey      *security.AuthRateKey
}

func NewVerifyContactUseCase(verification *VerificationService, rateLimiter interfaces.RateLimiter, rateKey *security.AuthRateKey) *VerifyContactUseCase {
	return &VerifyContactUseCase{verification: verification, rateLimiter: rateLimiter, rateKey: rateKey}
}

func (uc *VerifyContactUseCase) Execute(ctx context.Context, req dto.VerifyContactRequest) error {
	ipAllowed, err := uc.rateLimiter.Allow(ctx, uc.rateKey.Key("verify-ip", security.LoginClientIP(ctx)), 30, 15*time.Minute)
	if err != nil {
		return usecase_errors.ErrVerificationUnavailable
	}
	if !ipAllowed {
		return usecase_errors.ErrTooManyAttempts
	}
	if req.VerificationID == uuid.Nil {
		return usecase_errors.ErrInvalidVerificationCode
	}
	identifier := req.VerificationID.String()
	allowed, err := uc.rateLimiter.Allow(ctx, uc.rateKey.Key("verify", identifier), 20, time.Minute)
	if err != nil {
		return usecase_errors.ErrVerificationUnavailable
	}
	if !allowed {
		return usecase_errors.ErrTooManyAttempts
	}
	return publicVerificationError(uc.verification.VerifyEmail(ctx, req.VerificationID, req.Code, req.NewPassword))
}

func publicVerificationError(err error) error {
	if err == nil {
		return nil
	}
	for _, known := range []error{usecase_errors.ErrInvalidRegistration, usecase_errors.ErrInvalidVerificationCode, usecase_errors.ErrVerificationExpired, usecase_errors.ErrVerificationCooldown, usecase_errors.ErrTooManyAttempts} {
		if errors.Is(err, known) {
			return known
		}
	}
	return usecase_errors.ErrVerificationUnavailable
}
