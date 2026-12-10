package dto

import (
	"time"

	"github.com/Neratus/geoguide/internal/domain"
	"github.com/google/uuid"
)

type EnableTwoFactorRequest struct {
	UserID domain.UserID
	Secret string
	Code   string
}

type VerifyTwoFactorRequest struct {
	ChallengeID string
	Code        string
}

type LoginUserRequest struct {
	Identifier string `json:"identifier"`
	Username   string `json:"username"`
	Password   string `json:"password"`
}

type LoginUserResponse struct {
	ID                      domain.UserID `json:"id"`
	Username                string        `json:"username"`
	Email                   string        `json:"email"`
	Token                   string        `json:"token,omitempty"`
	RefreshToken            string        `json:"-"`
	AccessExpiresAt         time.Time     `json:"accessExpiresAt,omitempty"`
	SessionExpiresAt        time.Time     `json:"sessionExpiresAt,omitempty"`
	SecondFactorMethod      string        `json:"-"`
	RequiresTwoFactor       bool          `json:"requires_two_factor,omitempty"`
	ChallengeID             string        `json:"challenge_id,omitempty"`
	RequiresPasswordChange  bool          `json:"-"`
	PasswordChangeProof     string        `json:"-"`
	PasswordChangeExpiresAt time.Time     `json:"-"`
}

type LogoutRequest struct {
	Token string
}

type LogoutResponse struct {
	Success bool
}

type RegisterUserRequest struct {
	Username string
	Email    string
}

type RegisterUserResponse struct {
	ID             domain.UserID
	Username       string
	Email          string
	Message        string
	VerificationID uuid.UUID `json:"verificationId"`
	ExpiresAt      time.Time `json:"expiresAt"`
	ResendAfter    time.Time `json:"resendAfter"`
}

type VerifyContactRequest struct {
	VerificationID uuid.UUID `json:"verificationId"`
	Code           string
	NewPassword    string `json:"newPassword"`
}
