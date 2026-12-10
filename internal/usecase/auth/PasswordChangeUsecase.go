package auth

import (
	"context"
	"errors"
	"time"

	"github.com/Neratus/geoguide/internal/domain"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
	"github.com/Neratus/geoguide/internal/pkg/security"
	usecase_errors "github.com/Neratus/geoguide/internal/usecase"
	"github.com/Neratus/geoguide/internal/usecase/authsession"
)

// PasswordChangeStart contains exactly one continuation. No credentials are serialized implicitly.
type PasswordChangeStart struct {
	SecondFactorMethod string                           `json:"-"`
	ChallengeID        string                           `json:"-"`
	Proof              *authsession.PasswordChangeProof `json:"-"`
}

type PasswordChangeUseCase struct {
	sessions              *authsession.Service
	factor                *authsession.SecondFactor
	limiter               LoginRateLimiter
	key                   *security.AuthRateKey
	accountLimit, ipLimit int
	timing                security.AuthTiming
}

func NewPasswordChangeUseCase(sessions *authsession.Service, factor *authsession.SecondFactor, limiter LoginRateLimiter, key *security.AuthRateKey, timing ...security.AuthTiming) (*PasswordChangeUseCase, error) {
	if sessions == nil || factor == nil || limiter == nil || key == nil {
		return nil, errors.New("missing password change dependency")
	}
	accountLimit, err := configuredLoginLimit("GEOGUIDE_LOGIN_RATE_LIMIT", 5)
	if err != nil {
		return nil, err
	}
	ipLimit, err := configuredLoginLimit("GEOGUIDE_LOGIN_IP_RATE_LIMIT", 30)
	if err != nil {
		return nil, err
	}
	var authTiming security.AuthTiming
	if len(timing) > 0 {
		authTiming = timing[0]
	}
	return &PasswordChangeUseCase{timing: authTiming, sessions: sessions, factor: factor, limiter: limiter, key: key, accountLimit: accountLimit, ipLimit: ipLimit}, nil
}

func (uc *PasswordChangeUseCase) allow(ctx context.Context, operation, identifier string, limit int, window time.Duration) error {
	allowed, err := uc.limiter.Allow(ctx, uc.key.Key(operation, identifier), limit, window)
	if err != nil {
		return usecase_errors.ErrLoginUnavailable
	}
	if !allowed {
		return usecase_errors.ErrTooManyAttempts
	}
	return nil
}

// Start requires a live session and fresh knowledge of the password. Reuse the login
// reservation keys, so a second endpoint cannot bypass the account/IP password budget.
func (uc *PasswordChangeUseCase) Start(ctx context.Context, bearer, currentPassword string) (PasswordChangeStart, error) {
	if err := uc.allow(ctx, "login-ip", security.LoginClientIP(ctx), uc.ipLimit, uc.timing.LoginWindow()); err != nil {
		return PasswordChangeStart{}, err
	}
	session, err := uc.sessions.Authenticate(ctx, bearer)
	if err != nil {
		return PasswordChangeStart{}, passwordChangeError(err)
	}
	if err := uc.allow(ctx, "password-change-start-user", session.UserID.String(), 10, uc.timing.LoginWindow()); err != nil {
		return PasswordChangeStart{}, err
	}
	if len(currentPassword) == 0 || len(currentPassword) > 72 {
		return PasswordChangeStart{}, usecase_errors.ErrInvalidCredentials
	}
	accountKey := uc.key.Key("login-attempts", "user:"+session.UserID.String())
	reservation, allowed, err := uc.limiter.ReserveLoginAttempt(ctx, accountKey, uc.accountLimit, uc.timing.LoginWindow())
	if err != nil {
		return PasswordChangeStart{}, usecase_errors.ErrLoginUnavailable
	}
	if !allowed {
		return PasswordChangeStart{}, usecase_errors.ErrTooManyAttempts
	}
	state, err := uc.sessions.Account(ctx, session.UserID)
	if err != nil {
		return PasswordChangeStart{}, passwordChangeError(err)
	}
	if state.UserID != session.UserID || state.Role != session.Role || state.AuthVersion != session.AuthVersion || !state.EmailVerified || state.Blocked {
		return PasswordChangeStart{}, usecase_errors.ErrInvalidSession
	}
	if domain.ComparePassword(state.PasswordHash, currentPassword) != nil {
		return PasswordChangeStart{}, usecase_errors.ErrInvalidCredentials
	}
	if err := uc.limiter.ReleaseLoginAttempt(ctx, accountKey, reservation); err != nil {
		return PasswordChangeStart{}, usecase_errors.ErrLoginUnavailable
	}
	// Recheck expiry, policy and the originating session after bcrypt.
	current, err := uc.sessions.Authenticate(ctx, bearer)
	if err != nil {
		return PasswordChangeStart{}, passwordChangeError(err)
	}
	if current.ID != session.ID || current.UserID != session.UserID || current.AuthVersion != session.AuthVersion {
		return PasswordChangeStart{}, usecase_errors.ErrInvalidSession
	}
	if state.FactorMethod() != "none" {
		id, err := uc.factor.BeginPasswordChange(ctx, session)
		if err != nil {
			return PasswordChangeStart{}, passwordChangeError(err)
		}
		return PasswordChangeStart{ChallengeID: id, SecondFactorMethod: state.FactorMethod()}, nil
	}
	proof, err := uc.sessions.IssuePasswordChange(ctx, session.UserID, session.AuthVersion, false, bearer)
	if err != nil {
		return PasswordChangeStart{}, passwordChangeError(err)
	}
	return PasswordChangeStart{Proof: &proof}, nil
}

func (uc *PasswordChangeUseCase) VerifyFactor(ctx context.Context, bearer, challengeID, code string) (authsession.PasswordChangeProof, error) {
	// Share the IP budget with login 2FA; the repository shares account/challenge limits.
	if err := uc.allow(ctx, "2fa-ip", security.LoginClientIP(ctx), 30, uc.timing.LoginWindow()); err != nil {
		return authsession.PasswordChangeProof{}, err
	}
	proof, err := uc.factor.CompletePasswordChange(ctx, challengeID, code, bearer)
	return proof, passwordChangeError(err)
}

func (uc *PasswordChangeUseCase) Complete(ctx context.Context, bearer, proof, newPassword string) error {
	if err := uc.allow(ctx, "password-change-complete-ip", security.LoginClientIP(ctx), 30, uc.timing.LoginWindow()); err != nil {
		return err
	}
	if len(proof) != 43 {
		return interfaces.ErrPasswordChangeProof
	}
	// HMAC-derived key: no raw proof in Redis. Bound bcrypt calls per proof and IP.
	if err := uc.allow(ctx, "password-change-proof", proof, 10, 5*time.Minute); err != nil {
		return err
	}
	return passwordChangeError(uc.sessions.CompletePasswordChange(ctx, proof, newPassword, bearer))
}

func passwordChangeError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, interfaces.ErrPasswordChangeLimit), errors.Is(err, interfaces.ErrSecondFactorLimit):
		return usecase_errors.ErrTooManyAttempts
	case errors.Is(err, interfaces.ErrSecondFactorRejected):
		return usecase_errors.ErrInvalidTwoFactorCode
	case errors.Is(err, authsession.ErrUnauthorized), errors.Is(err, interfaces.ErrAuthSessionMissing):
		return usecase_errors.ErrInvalidSession
	case errors.Is(err, interfaces.ErrPasswordChangeProof), errors.Is(err, authsession.ErrPasswordChangeInput), errors.Is(err, authsession.ErrPasswordReuse), errors.Is(err, authsession.ErrPasswordChangeRequired):
		return err
	default:
		return usecase_errors.ErrLoginUnavailable
	}
}
