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
	"github.com/google/uuid"
	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
)

type FactorEnrollmentStart struct {
	ID                  uuid.UUID `json:"challengeId"`
	Method              string    `json:"method"`
	ExpiresAt           time.Time `json:"expiresAt"`
	SetupURI            string    `json:"setupUri,omitempty"`
	CurrentFactorMethod string    `json:"currentFactorMethod,omitempty"`
	Completed           bool      `json:"completed,omitempty"`
	BackupCodes         []string  `json:"-"`
}

type FactorEnrollmentUseCase struct {
	repo     interfaces.FactorEnrollmentRepository
	sessions *authsession.Service
	password *PasswordChangeUseCase
}

func NewFactorEnrollmentUseCase(repo interfaces.FactorEnrollmentRepository, sessions *authsession.Service, password *PasswordChangeUseCase) *FactorEnrollmentUseCase {
	return &FactorEnrollmentUseCase{repo: repo, sessions: sessions, password: password}
}

// Existing factors require a separate current-factor challenge after password verification.
func (u *FactorEnrollmentUseCase) Start(ctx context.Context, bearer, password, method string) (FactorEnrollmentStart, error) {
	if method != "email" && method != "totp" && method != "sms" && method != "none" && method != "backup_codes" {
		return FactorEnrollmentStart{}, usecase_errors.ErrInvalidVerificationCode
	}
	if err := u.password.allow(ctx, "login-ip", security.LoginClientIP(ctx), u.password.ipLimit, u.password.timing.LoginWindow()); err != nil {
		return FactorEnrollmentStart{}, err
	}
	session, err := u.sessions.Authenticate(ctx, bearer)
	if err != nil {
		return FactorEnrollmentStart{}, passwordChangeError(err)
	}
	if err := u.password.allow(ctx, "factor-enroll-user", session.UserID.String(), 10, u.password.timing.LoginWindow()); err != nil {
		return FactorEnrollmentStart{}, err
	}
	if len(password) == 0 || len(password) > 72 {
		return FactorEnrollmentStart{}, usecase_errors.ErrInvalidCredentials
	}
	key := u.password.key.Key("login-attempts", "user:"+session.UserID.String())
	reservation, allowed, err := u.password.limiter.ReserveLoginAttempt(ctx, key, u.password.accountLimit, u.password.timing.LoginWindow())
	if err != nil {
		return FactorEnrollmentStart{}, usecase_errors.ErrLoginUnavailable
	}
	if !allowed {
		return FactorEnrollmentStart{}, usecase_errors.ErrTooManyAttempts
	}
	state, err := u.sessions.Account(ctx, session.UserID)
	if err != nil {
		return FactorEnrollmentStart{}, passwordChangeError(err)
	}
	if state.AuthVersion != session.AuthVersion || state.Role != session.Role || state.UserID != session.UserID {
		return FactorEnrollmentStart{}, usecase_errors.ErrInvalidSession
	}
	if domain.ComparePassword(state.PasswordHash, password) != nil {
		return FactorEnrollmentStart{}, usecase_errors.ErrInvalidCredentials
	}
	if err := u.password.limiter.ReleaseLoginAttempt(ctx, key, reservation); err != nil {
		return FactorEnrollmentStart{}, usecase_errors.ErrLoginUnavailable
	}
	if !state.AllowsFactorTransition(method) {
		return FactorEnrollmentStart{}, interfaces.ErrFactorEnrollmentIneligible
	}
	current, err := u.sessions.Authenticate(ctx, bearer)
	if err != nil {
		return FactorEnrollmentStart{}, passwordChangeError(err)
	}
	if current.ID != session.ID || current.UserID != session.UserID || current.AuthVersion != session.AuthVersion {
		return FactorEnrollmentStart{}, usecase_errors.ErrInvalidSession
	}
	if state.FactorMethod() != "none" {
		id, expires, err := u.repo.CreateManagementFactor(ctx, current, method)
		if err != nil {
			return FactorEnrollmentStart{}, enrollmentError(err)
		}
		challenge, err := uuid.Parse(id)
		if err != nil {
			return FactorEnrollmentStart{}, usecase_errors.ErrLoginUnavailable
		}
		return FactorEnrollmentStart{ID: challenge, Method: method, CurrentFactorMethod: state.FactorMethod(), ExpiresAt: expires}, nil
	}
	return u.createEnrollment(ctx, current, uuid.Nil, method, "none")
}

func (u *FactorEnrollmentUseCase) createEnrollment(ctx context.Context, session interfaces.AuthSession, managementID uuid.UUID, method, previous string) (FactorEnrollmentStart, error) {
	id, err := uuid.NewRandom()
	if err != nil {
		return FactorEnrollmentStart{}, usecase_errors.ErrLoginUnavailable
	}
	result := FactorEnrollmentStart{ID: id, Method: method}
	var secret string
	if method == "totp" {
		k, err := totp.Generate(totp.GenerateOpts{Issuer: "GeoGuide", AccountName: session.UserID.String(), SecretSize: 20})
		if err != nil {
			return FactorEnrollmentStart{}, usecase_errors.ErrLoginUnavailable
		}
		secret = k.Secret()
		result.SetupURI = k.URL()
	}
	if previous == "none" {
		result.ExpiresAt, err = u.repo.CreateFactorEnrollment(ctx, session, id, method, secret)
	} else {
		result.ExpiresAt, err = u.repo.CreateFactorReplacement(ctx, session, id, managementID, method, secret, previous)
	}
	if err != nil {
		return FactorEnrollmentStart{}, enrollmentError(err)
	}
	return result, nil
}

func (u *FactorEnrollmentUseCase) Status(ctx context.Context, bearer string) (string, bool, bool, error) {
	s, err := u.sessions.Authenticate(ctx, bearer)
	if err != nil {
		return "", false, false, passwordChangeError(err)
	}
	state, err := u.sessions.Account(ctx, s.UserID)
	if err != nil {
		return "", false, false, passwordChangeError(err)
	}
	if state.UserID != s.UserID || state.AuthVersion != s.AuthVersion || state.Role != s.Role {
		return "", false, false, usecase_errors.ErrInvalidSession
	}
	return state.FactorMethod(), state.RequiresTOTP(), state.PhoneVerified, nil
}

// A current-factor challenge is distinct from login and password-change challenges.
func (u *FactorEnrollmentUseCase) VerifyCurrent(ctx context.Context, bearer string, id uuid.UUID, target, code string) (FactorEnrollmentStart, error) {
	if err := u.password.allow(ctx, "2fa-ip", security.LoginClientIP(ctx), 30, u.password.timing.LoginWindow()); err != nil {
		return FactorEnrollmentStart{}, err
	}
	session, err := u.sessions.Authenticate(ctx, bearer)
	if err != nil {
		return FactorEnrollmentStart{}, passwordChangeError(err)
	}
	state, err := u.sessions.Account(ctx, session.UserID)
	if err != nil {
		return FactorEnrollmentStart{}, passwordChangeError(err)
	}
	previous := state.FactorMethod()
	if state.UserID != session.UserID || state.AuthVersion != session.AuthVersion || state.Role != session.Role || previous == "none" || !state.AllowsFactorTransition(target) {
		return FactorEnrollmentStart{}, interfaces.ErrFactorEnrollmentIneligible
	}
	if id == uuid.Nil || !security.IsValidOTP(code) {
		return FactorEnrollmentStart{}, usecase_errors.ErrInvalidVerificationCode
	}
	uid, version, err := u.repo.CompleteManagementFactor(ctx, id, session, target, func(p interfaces.SecondFactorProof) interfaces.SecondFactorResult {
		return authsession.VerifyManagementCode(p, code)
	})
	if err != nil {
		return FactorEnrollmentStart{}, enrollmentError(err)
	}
	if uid != session.UserID || version != session.AuthVersion {
		return FactorEnrollmentStart{}, usecase_errors.ErrInvalidSession
	}
	current, err := u.sessions.Authenticate(ctx, bearer)
	if err != nil {
		return FactorEnrollmentStart{}, passwordChangeError(err)
	}
	if current.ID != session.ID || current.AuthVersion != session.AuthVersion || current.UserID != session.UserID {
		return FactorEnrollmentStart{}, usecase_errors.ErrInvalidSession
	}
	if target == "backup_codes" {
		codes, hashes, err := newBackupCodeSet()
		if err != nil {
			return FactorEnrollmentStart{}, usecase_errors.ErrLoginUnavailable
		}
		if err := u.repo.RegenerateBackupCodes(ctx, current, id, hashes); err != nil {
			return FactorEnrollmentStart{}, enrollmentError(err)
		}
		return FactorEnrollmentStart{Method: target, Completed: true, BackupCodes: codes}, nil
	}
	if target == "none" {
		if err := u.repo.DisableFactor(ctx, current, id, previous); err != nil {
			return FactorEnrollmentStart{}, enrollmentError(err)
		}
		return FactorEnrollmentStart{Method: "none", Completed: true}, nil
	}
	return u.createEnrollment(ctx, current, id, target, previous)
}

func (u *FactorEnrollmentUseCase) Complete(ctx context.Context, bearer string, id uuid.UUID, code string) ([]string, error) {
	if err := u.password.allow(ctx, "2fa-ip", security.LoginClientIP(ctx), 30, u.password.timing.LoginWindow()); err != nil {
		return nil, err
	}
	session, err := u.sessions.Authenticate(ctx, bearer)
	if err != nil {
		return nil, passwordChangeError(err)
	}
	if id == uuid.Nil || !security.IsValidOTP(code) {
		return nil, usecase_errors.ErrInvalidVerificationCode
	}
	var codes []string
	err = u.repo.CompleteFactorEnrollment(ctx, session, id, code, func(secret string, now time.Time) (int64, []string, error) {
		step := int64(-1)
		current := now.Unix() / 30
		for _, candidate := range []int64{current, current - 1, current + 1} {
			ok, e := totp.ValidateCustom(code, secret, time.Unix(candidate*30, 0), totp.ValidateOpts{Period: 30, Skew: 0, Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1})
			if e == nil && ok {
				step = candidate
				break
			}
		}
		if step < 0 {
			return -1, nil, nil
		}
		plain, hashes, e := newBackupCodeSet()
		if e != nil {
			return -1, nil, e
		}
		codes = plain
		return step, hashes, nil
	})
	if err != nil {
		return nil, enrollmentError(err)
	}
	if codes == nil {
		codes = []string{}
	}
	return codes, nil
}

func enrollmentError(err error) error {
	switch {
	case errors.Is(err, interfaces.ErrFactorEnrollmentIneligible):
		return err
	case errors.Is(err, interfaces.ErrSecondFactorLimit):
		return usecase_errors.ErrTooManyAttempts
	case errors.Is(err, interfaces.ErrSecondFactorRejected):
		return usecase_errors.ErrInvalidVerificationCode
	default:
		return usecase_errors.ErrLoginUnavailable
	}
}
