package auth

import (
	"context"
	"errors"
	"time"

	"github.com/Neratus/geoguide/internal/domain/interfaces"
	"github.com/Neratus/geoguide/internal/pkg/security"
	usecase_errors "github.com/Neratus/geoguide/internal/usecase"
	"github.com/Neratus/geoguide/internal/usecase/authsession"
	"github.com/google/uuid"
)

var ErrPhoneAlreadyVerified = errors.New("phone already verified on this account")
var ErrPhoneUnavailable = errors.New("phone verification unavailable")
var ErrPhoneFactorActive = errors.New("phone is an active second factor")
var ErrPhoneConflict = errors.New("phone cannot be verified")
var ErrVerifiedPhoneChange = errors.New("use secure contact change to change a verified number")

type PhoneVerificationUseCase struct {
	verification *VerificationService
	sessions     *authsession.Service
	limiter      interfaces.RateLimiter
	key          *security.AuthRateKey
	enabled      bool
	management   interfaces.ContactManagementRepository
	password     *PasswordChangeUseCase
}

func NewPhoneVerificationUseCase(v *VerificationService, s *authsession.Service, l interfaces.RateLimiter, k *security.AuthRateKey, enabled bool) *PhoneVerificationUseCase {
	return &PhoneVerificationUseCase{verification: v, sessions: s, limiter: l, key: k, enabled: enabled}
}
func (uc *PhoneVerificationUseCase) allow(ctx context.Context, operation, id string, limit int, window time.Duration) error {
	ok, err := uc.limiter.Allow(ctx, uc.key.Key(operation, id), limit, window)
	if err != nil {
		return ErrPhoneUnavailable
	}
	if !ok {
		return usecase_errors.ErrTooManyAttempts
	}
	return nil
}

// Legacy F02 requests did not require fresh authentication. Keep the contract
// temporarily for compatibility, but never issue or consume those proofs.
func (uc *PhoneVerificationUseCase) Start(context.Context, string, string) (*VerificationIssue, error) {
	return nil, ErrSecureContactRequired
}
func (uc *PhoneVerificationUseCase) Verify(context.Context, string, uuid.UUID, string) error {
	return ErrSecureContactRequired
}
