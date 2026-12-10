package interfaces

import (
	"context"
	"errors"
	"time"

	"github.com/Neratus/geoguide/internal/domain"

	"github.com/google/uuid"
)

var (
	ErrAuthSessionMissing       = errors.New("auth session missing or expired")
	ErrRefreshRejected          = errors.New("refresh token rejected")
	ErrRefreshReused            = errors.New("refresh token reused")
	ErrAuthSessionRotationLimit = errors.New("session rotation limit reached")
)

type AuthSession struct {
	ID          string
	UserID      uuid.UUID
	Role        string
	AuthVersion int64
	ExpiresAt   time.Time
}

type AuthSessionRepository interface {
	CreateAuthSession(ctx context.Context, session AuthSession, refreshDigest string) error
	GetAuthSession(ctx context.Context, sessionID string) (AuthSession, error)
	RotateAuthSession(ctx context.Context, sessionID, oldDigest, newDigest string) error
	RevokeAuthSession(ctx context.Context, sessionID string) error
	RevokeByRefreshDigest(ctx context.Context, sessionID, digest string) error
}

type AuthAccountState struct {
	UserID                   uuid.UUID
	Role                     string
	AuthVersion              int64
	PasswordHash             string
	PasswordChangedAt        time.Time
	EmailVerified            bool
	Blocked                  bool
	TwoFactorEnabled         bool
	EmailSecondFactorEnabled bool
	SMSSecondFactorEnabled   bool
	PhoneVerified            bool
}

type AuthAccountReader interface {
	GetAuthAccount(ctx context.Context, userID uuid.UUID) (AuthAccountState, error)
}

// RequiresTOTP is a role policy, not a user-selectable preference.
func (s AuthAccountState) RequiresTOTP() bool {
	return s.Role == domain.UserRoleModerator || s.Role == domain.UserRoleAnalyst
}

func (s AuthAccountState) MeetsFactorPolicy() bool {
	return !s.RequiresTOTP() || s.TwoFactorEnabled
}

// FactorMethod is authoritative for login and password-change continuations.
// TOTP takes precedence; contact factors are mutually exclusive.
func (s AuthAccountState) FactorMethod() string {
	if s.TwoFactorEnabled {
		return "totp"
	}
	if s.Role == domain.UserRoleUser && s.SMSSecondFactorEnabled {
		return "sms"
	}
	if s.Role == domain.UserRoleUser && s.EmailSecondFactorEnabled {
		return "email"
	}
	return "none"
}

// AllowsFactorTransition is shared by the use case and the locked repository check.
func (s AuthAccountState) AllowsFactorTransition(target string) bool {
	if target == "backup_codes" {
		return s.EmailVerified && !s.Blocked && (s.Role == domain.UserRoleUser || s.RequiresTOTP()) && s.FactorMethod() == "totp"
	}
	if target != "none" && target != "email" && target != "sms" && target != "totp" {
		return false
	}
	if !s.EmailVerified || s.Blocked {
		return false
	}
	if s.RequiresTOTP() {
		return s.FactorMethod() == "totp" && target == "totp"
	}
	if s.Role != domain.UserRoleUser || (target == "sms" && !s.PhoneVerified) {
		return false
	}
	return target != s.FactorMethod() || target == "totp"
}
