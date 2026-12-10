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
	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
)

type TOTPBootstrapRepository interface {
	interfaces.AuthAccountReader
	EnrollInitialTOTP(context.Context, uuid.UUID, int64, string, int64, []string) error
	RecoverTOTP(context.Context, uuid.UUID, int64, string, string, int64, time.Time, []string) error
}

// TOTPBootstrap is a local operator workflow, not an HTTP use case. It does not
// issue a session or authorize any other operation, including password changes.
type TOTPBootstrap struct {
	repo         TOTPBootstrapRepository
	limiter      LoginRateLimiter
	rateKey      *security.AuthRateKey
	timing       security.AuthTiming
	accountLimit int
}

type TOTPEnrollment struct {
	id       uuid.UUID
	version  int64
	secret   string
	uri      string
	expires  time.Time
	used     bool
	recovery bool
}

func NewTOTPBootstrap(repo TOTPBootstrapRepository, limiter LoginRateLimiter, key *security.AuthRateKey, timing security.AuthTiming) (*TOTPBootstrap, error) {
	if repo == nil || limiter == nil || key == nil {
		return nil, errors.New("missing TOTP enrollment dependency")
	}
	limit, err := configuredLoginLimit("GEOGUIDE_LOGIN_RATE_LIMIT", 5)
	if err != nil {
		return nil, err
	}
	return &TOTPBootstrap{repo: repo, limiter: limiter, rateKey: key, timing: timing, accountLimit: limit}, nil
}

func (u *TOTPBootstrap) Start(ctx context.Context, id uuid.UUID, password string) (*TOTPEnrollment, error) {
	return u.start(ctx, id, password, false)
}

// StartRecovery does not issue a session or authorize removal of TOTP.
func (u *TOTPBootstrap) StartRecovery(ctx context.Context, id uuid.UUID, password string) (*TOTPEnrollment, error) {
	return u.start(ctx, id, password, true)
}

func (u *TOTPBootstrap) start(ctx context.Context, id uuid.UUID, password string, recovery bool) (*TOTPEnrollment, error) {
	if id == uuid.Nil || len(password) == 0 || len(password) > 72 {
		return nil, usecase_errors.ErrInvalidCredentials
	}
	account := "user:" + id.String()
	allowed, err := u.limiter.Allow(ctx, u.rateKey.Key("totp-bootstrap", account), 5, 15*time.Minute)
	if err != nil {
		return nil, errors.New("TOTP enrollment temporarily unavailable")
	}
	if !allowed {
		return nil, usecase_errors.ErrTooManyAttempts
	}
	key := u.rateKey.Key("login-attempts", account)
	reservation, allowed, err := u.limiter.ReserveLoginAttempt(ctx, key, u.accountLimit, u.timing.LoginWindow())
	if err != nil {
		return nil, errors.New("TOTP enrollment temporarily unavailable")
	}
	if !allowed {
		return nil, usecase_errors.ErrTooManyAttempts
	}
	state, err := u.repo.GetAuthAccount(ctx, id)
	if err != nil || state.UserID != id || domain.ComparePassword(state.PasswordHash, password) != nil {
		return nil, usecase_errors.ErrInvalidCredentials
	}
	if err := u.limiter.ReleaseLoginAttempt(ctx, key, reservation); err != nil {
		return nil, errors.New("TOTP enrollment temporarily unavailable")
	}
	if !state.EmailVerified || state.Blocked || state.TwoFactorEnabled != recovery || state.EmailSecondFactorEnabled || state.SMSSecondFactorEnabled ||
		(state.Role != domain.UserRoleUser && !state.RequiresTOTP()) {
		return nil, errors.New("account is not eligible for the requested TOTP operation")
	}
	keyOTP, err := totp.Generate(totp.GenerateOpts{Issuer: "GeoGuide", AccountName: id.String(), SecretSize: 20})
	if err != nil {
		return nil, errors.New("TOTP enrollment temporarily unavailable")
	}
	return &TOTPEnrollment{id: id, version: state.AuthVersion, secret: keyOTP.Secret(), uri: keyOTP.URL(), expires: time.Now().Add(5 * time.Minute), recovery: recovery}, nil
}

// SetupURI is disclosed only in a private local setup file, never in logs.
func (e *TOTPEnrollment) SetupURI() string { return e.uri }

// Complete accepts one code and saves recovery codes through the trusted local
// callback before committing, so a failed local write does not enable TOTP.
// Only the synchronous CLI owns the enrollment object.
func (u *TOTPBootstrap) Complete(ctx context.Context, e *TOTPEnrollment, code string, save func([]string) error) error {
	return u.complete(ctx, e, code, "", false, save)
}

func (u *TOTPBootstrap) CompleteRecovery(ctx context.Context, e *TOTPEnrollment, code, backup string, save func([]string) error) error {
	return u.complete(ctx, e, code, backup, true, save)
}

func (u *TOTPBootstrap) complete(ctx context.Context, e *TOTPEnrollment, code, backup string, recovery bool, save func([]string) error) error {
	if e == nil || e.used || save == nil || e.recovery != recovery {
		return usecase_errors.ErrInvalidTwoFactorCode
	}
	e.used = true
	defer func() { e.secret = ""; e.uri = "" }()
	now := time.Now()
	if !now.Before(e.expires) || len(code) != 6 {
		return usecase_errors.ErrInvalidTwoFactorCode
	}
	step := int64(-1)
	current := now.Unix() / 30
	for _, candidate := range []int64{current, current - 1, current + 1} {
		ok, err := totp.ValidateCustom(code, e.secret, time.Unix(candidate*30, 0), totp.ValidateOpts{Period: 30, Skew: 0, Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1})
		if err == nil && ok {
			step = candidate
			break
		}
	}
	if step < 0 {
		return usecase_errors.ErrInvalidTwoFactorCode
	}
	if recovery {
		if len(backup) != 8 {
			return usecase_errors.ErrInvalidTwoFactorCode
		}
		for _, digit := range backup {
			if digit < '0' || digit > '9' {
				return usecase_errors.ErrInvalidTwoFactorCode
			}
		}
	}
	codes, hashes, err := newBackupCodeSet()
	if err != nil {
		return errors.New("backup code generation failed")
	}
	if !time.Now().Before(e.expires) {
		return usecase_errors.ErrInvalidTwoFactorCode
	}
	if err := save(codes); err != nil {
		return errors.New("private recovery file could not be written")
	}
	if recovery {
		if err := u.repo.RecoverTOTP(ctx, e.id, e.version, backup, e.secret, step, e.expires, hashes); err != nil {
			return errors.New("TOTP recovery rejected; restart recovery or contact support")
		}
		return nil
	}
	return u.repo.EnrollInitialTOTP(ctx, e.id, e.version, e.secret, step, hashes)
}
