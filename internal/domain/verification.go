package domain

import (
	"time"

	"github.com/google/uuid"
)

type VerificationChannel string
type VerificationPurpose string
type VerificationStatus string

const (
	VerificationChannelEmail VerificationChannel = "email"
	VerificationChannelSMS   VerificationChannel = "sms"
)

const (
	VerificationPurposeEmail               VerificationPurpose = "email_verification"
	VerificationPurposePhone               VerificationPurpose = "phone_verification"
	VerificationPurposeReset               VerificationPurpose = "password_reset"
	VerificationPurposeEmailLogin          VerificationPurpose = "email_login_second_factor"
	VerificationPurposeEmailPasswordChange VerificationPurpose = "email_password_change_second_factor"
	VerificationPurposeEmailEnrollment     VerificationPurpose = "email_factor_enrollment"
	VerificationPurposeSMSLogin            VerificationPurpose = "sms_login_second_factor"
	VerificationPurposeSMSPasswordChange   VerificationPurpose = "sms_password_change_second_factor"
	VerificationPurposeSMSEnrollment       VerificationPurpose = "sms_factor_enrollment"
	VerificationPurposeEmailManagement     VerificationPurpose = "email_factor_management"
	VerificationPurposeSMSManagement       VerificationPurpose = "sms_factor_management"
	VerificationPurposeEmailContactChange  VerificationPurpose = "email_contact_change"
	VerificationPurposeSMSContactChange    VerificationPurpose = "sms_contact_change"
)

const (
	VerificationStatusActive     VerificationStatus = "active"
	VerificationStatusConsumed   VerificationStatus = "consumed"
	VerificationStatusExpired    VerificationStatus = "expired"
	VerificationStatusLocked     VerificationStatus = "locked"
	VerificationStatusSuperseded VerificationStatus = "superseded"
)

const (
	VerificationCodeLength     = 6
	VerificationMaxAttempts    = 5
	VerificationMaxIssues      = 5
	VerificationCodeTTL        = 15 * time.Minute
	VerificationResendCooldown = 60 * time.Second
	VerificationIssueWindow    = time.Hour
)

type VerificationChallenge struct {
	ID           uuid.UUID
	UserID       UserID
	Channel      VerificationChannel
	Contact      string
	Purpose      VerificationPurpose
	CodeMAC      []byte
	AttemptCount int
	MaxAttempts  int
	Status       VerificationStatus
	CreatedAt    time.Time
	ExpiresAt    time.Time
	ConsumedAt   *time.Time
}

func (v *VerificationChallenge) IsActive(now time.Time) bool {
	return v.Status == VerificationStatusActive &&
		now.Before(v.ExpiresAt) &&
		v.AttemptCount < v.MaxAttempts
}

func (v *VerificationChallenge) RemainingAttempts() int {
	remaining := v.MaxAttempts - v.AttemptCount
	if remaining < 0 {
		return 0
	}

	return remaining
}
