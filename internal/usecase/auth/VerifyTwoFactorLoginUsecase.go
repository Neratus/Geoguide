package auth

import (
	"context"
	"errors"
	"log/slog"

	"github.com/Neratus/geoguide/internal/delivery/dto"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
	"github.com/Neratus/geoguide/internal/pkg/security"
	usecase_errors "github.com/Neratus/geoguide/internal/usecase"
	"github.com/Neratus/geoguide/internal/usecase/authsession"
)

type VerifyTwoFactorLoginUseCase struct {
	secondFactor *authsession.SecondFactor
	limiter      interfaces.RateLimiter
	rateKey      *security.AuthRateKey
	logger       *slog.Logger
	timing       security.AuthTiming
}

func NewVerifyTwoFactorLoginUseCase(secondFactor *authsession.SecondFactor, limiter interfaces.RateLimiter, rateKey *security.AuthRateKey, logger *slog.Logger, timing ...security.AuthTiming) *VerifyTwoFactorLoginUseCase {
	var authTiming security.AuthTiming
	if len(timing) > 0 {
		authTiming = timing[0]
	}
	return &VerifyTwoFactorLoginUseCase{timing: authTiming, secondFactor: secondFactor, limiter: limiter, rateKey: rateKey, logger: logger}
}

// Execute retains the old token-only contract.
func (uc *VerifyTwoFactorLoginUseCase) Execute(ctx context.Context, req dto.VerifyTwoFactorRequest) (string, error) {
	tokens, err := uc.ExecuteSession(ctx, req)
	return tokens.AccessToken, err
}

func (uc *VerifyTwoFactorLoginUseCase) ExecuteSession(ctx context.Context, req dto.VerifyTwoFactorRequest) (authsession.Tokens, error) {
	result, err := uc.ExecuteResult(ctx, req)
	if err == nil && result.PasswordChange != nil {
		return authsession.Tokens{}, usecase_errors.ErrLoginUnavailable
	}
	return result.Tokens, err
}

func (uc *VerifyTwoFactorLoginUseCase) ExecuteResult(ctx context.Context, req dto.VerifyTwoFactorRequest) (authsession.AuthenticationResult, error) {
	allowed, err := uc.limiter.Allow(ctx, uc.rateKey.Key("2fa-ip", security.LoginClientIP(ctx)), 30, uc.timing.LoginWindow())
	if err != nil {
		return authsession.AuthenticationResult{}, usecase_errors.ErrLoginUnavailable
	}
	if !allowed {
		return authsession.AuthenticationResult{}, usecase_errors.ErrTooManyAttempts
	}
	result, err := uc.secondFactor.CompleteAuthentication(ctx, req.ChallengeID, req.Code)
	switch {
	case errors.Is(err, interfaces.ErrSecondFactorLimit), errors.Is(err, interfaces.ErrPasswordChangeLimit):
		return authsession.AuthenticationResult{}, usecase_errors.ErrTooManyAttempts
	case errors.Is(err, interfaces.ErrSecondFactorRejected), errors.Is(err, authsession.ErrUnauthorized), errors.Is(err, interfaces.ErrAuthSessionMissing), errors.Is(err, interfaces.ErrPasswordChangeProof):
		return authsession.AuthenticationResult{}, usecase_errors.ErrInvalidTwoFactorCode
	case err != nil:
		uc.logger.Warn("second factor authentication unavailable")
		return authsession.AuthenticationResult{}, usecase_errors.ErrLoginUnavailable
	}
	return result, nil
}
