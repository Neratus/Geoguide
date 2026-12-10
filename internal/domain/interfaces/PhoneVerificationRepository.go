package interfaces

import (
	"context"
	"time"

	"github.com/Neratus/geoguide/internal/domain"
	"github.com/google/uuid"
)

// Implemented on the existing verification transaction; all writes use one connection.
type PhoneVerificationTx interface {
	VerificationTx
	LockPhoneAccount(context.Context, domain.UserID) (*PhoneAccount, error)
	GetLatestPhoneChallenge(context.Context, domain.UserID) (*domain.VerificationChallenge, error)
	GetPhoneStats(context.Context, domain.UserID, time.Time, time.Time) (VerificationStats, error)
	BindPhoneChallenge(context.Context, uuid.UUID, int64, string) error
	GetPhoneBinding(context.Context, uuid.UUID) (int64, string, error)
	SetVerifiedPhone(context.Context, domain.UserID, int64, string) error
}

type PhoneAccount struct {
	Phone                            string
	Verified, EmailVerified, Blocked bool
	AuthVersion                      int64
	SMSFactorEnabled                 bool
}
