package authcontract

import (
	"errors"
	"net/http"
	"time"

	"github.com/Neratus/geoguide/internal/domain"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
	usecase_errors "github.com/Neratus/geoguide/internal/usecase"
	"github.com/Neratus/geoguide/internal/usecase/auth"
	"github.com/Neratus/geoguide/internal/usecase/authsession"
	"github.com/google/uuid"
)

type Error struct {
	Status         int        `json:"-"`
	Message        string     `json:"error"`
	Code           string     `json:"code"`
	VerificationID *uuid.UUID `json:"verificationId,omitempty"`
	ExpiresAt      *time.Time `json:"expiresAt,omitempty"`
	ResendAfter    *time.Time `json:"resendAfter,omitempty"`
}

func Public(err error) Error {
	var pending *auth.VerificationRequiredError
	switch {
	case errors.As(err, &pending) && pending.Issue != nil:
		return Error{Status: http.StatusForbidden, Message: "email not verified", Code: "EMAIL_NOT_VERIFIED", VerificationID: &pending.Issue.VerificationID, ExpiresAt: &pending.Issue.ExpiresAt, ResendAfter: &pending.Issue.ResendAfter}
	case errors.Is(err, interfaces.ErrPasswordChangeProof):
		return Error{Status: 400, Message: "invalid or expired password change proof", Code: "INVALID_PASSWORD_CHANGE_PROOF"}
	case errors.Is(err, authsession.ErrPasswordReuse):
		return Error{Status: 400, Message: "new password must differ from current password", Code: "PASSWORD_REUSE"}
	case errors.Is(err, authsession.ErrPasswordChangeInput):
		return Error{Status: 400, Message: "invalid new password", Code: "INVALID_INPUT"}
	case errors.Is(err, authsession.ErrPasswordChangeRequired):
		return Error{Status: 401, Message: "password change required; sign in again", Code: "PASSWORD_CHANGE_REQUIRED"}
	case errors.Is(err, auth.ErrSecureContactRequired):
		return Error{Status: 403, Message: "use secure contact change", Code: "SECURE_CONTACT_REQUIRED"}
	case errors.Is(err, auth.ErrContactConflict):
		return Error{Status: 409, Message: "contact cannot be verified", Code: "CONTACT_CONFLICT"}
	case errors.Is(err, auth.ErrContactInput):
		return Error{Status: 400, Message: "invalid or unchanged contact", Code: "INVALID_CONTACT"}
	case errors.Is(err, domain.ErrInvalidPhone):
		return Error{Status: 400, Message: "phone must be in international format", Code: "INVALID_PHONE"}
	case errors.Is(err, auth.ErrPhoneAlreadyVerified):
		return Error{Status: 409, Message: "phone already verified", Code: "PHONE_ALREADY_VERIFIED"}
	case errors.Is(err, auth.ErrPhoneFactorActive):
		return Error{Status: 409, Message: "phone is an active second factor; use secure factor replacement", Code: "PHONE_FACTOR_ACTIVE"}
	case errors.Is(err, auth.ErrPhoneConflict):
		return Error{Status: 409, Message: "phone cannot be verified", Code: "PHONE_CONFLICT"}
	case errors.Is(err, usecase_errors.ErrInvalidRegistration):
		return Error{Status: 400, Message: "invalid email, username or password; new password must be at least 15 characters and at most 72 bytes", Code: "INVALID_INPUT"}
	case errors.Is(err, usecase_errors.ErrUserAlreadyExists), errors.Is(err, usecase_errors.ErrUsernameAlreadyExists):
		return Error{Status: 409, Message: "account with these credentials already exists", Code: "ACCOUNT_CONFLICT"}
	case errors.Is(err, usecase_errors.ErrInvalidCredentials):
		return Error{Status: 401, Message: "invalid identifier or password", Code: "INVALID_CREDENTIALS"}
	case errors.Is(err, usecase_errors.ErrInvalidSession):
		return Error{Status: 401, Message: "invalid or expired session", Code: "INVALID_SESSION"}
	case errors.Is(err, usecase_errors.ErrInvalidTwoFactorCode):
		return Error{Status: 401, Message: "invalid or expired second factor", Code: "INVALID_SECOND_FACTOR"}
	case errors.Is(err, usecase_errors.ErrTwoFactorRequired):
		return Error{Status: 403, Message: "TOTP enrollment required; contact the operator for secure enrollment", Code: "TOTP_ENROLLMENT_REQUIRED"}
	case errors.Is(err, interfaces.ErrFactorEnrollmentIneligible):
		return Error{Status: 403, Message: "requested factor transition is not available for this account", Code: "FACTOR_ENROLLMENT_INELIGIBLE"}
	case errors.Is(err, usecase_errors.ErrFactorManagementUnavailable):
		return Error{Status: 403, Message: "legacy factor management is disabled", Code: "FACTOR_MANAGEMENT_DISABLED"}
	case errors.Is(err, usecase_errors.ErrUserBlocked):
		return Error{Status: 403, Message: "user is blocked", Code: "ACCOUNT_BLOCKED"}
	case errors.Is(err, usecase_errors.ErrVerificationExpired):
		return Error{Status: 400, Message: "verification code expired", Code: "VERIFICATION_EXPIRED"}
	case errors.Is(err, usecase_errors.ErrInvalidVerificationCode):
		return Error{Status: 400, Message: "invalid or expired verification code", Code: "INVALID_VERIFICATION_CODE"}
	case errors.Is(err, usecase_errors.ErrTooManyAttempts):
		return Error{Status: 429, Message: "too many attempts, please try again later", Code: "RATE_LIMITED"}
	case errors.Is(err, usecase_errors.ErrVerificationCooldown):
		return Error{Status: 429, Message: "verification code was issued recently", Code: "VERIFICATION_COOLDOWN"}
	default:
		return Error{Status: 503, Message: "authentication temporarily unavailable", Code: "AUTH_UNAVAILABLE"}
	}
}
