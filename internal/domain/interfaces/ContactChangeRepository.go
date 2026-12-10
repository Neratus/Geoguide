package interfaces

import (
	"context"
	"time"

	"github.com/Neratus/geoguide/internal/domain"
	"github.com/google/uuid"
)

type ContactChangeAccount struct {
	Email, Phone, Method, Role string
	PhoneVerified              bool
}

type ContactManagementRepository interface {
	CreateContactManagementFactor(context.Context, AuthSession, string, string) (string, time.Time, error)
	CompleteContactManagementFactor(context.Context, uuid.UUID, AuthSession, string, string, func(SecondFactorProof) SecondFactorResult) (uuid.UUID, int64, error)
}

// All methods run under the same verification transaction and User row lock.
type ContactChangeTx interface {
	VerificationTx
	LockContactAccount(context.Context, AuthSession) (*ContactChangeAccount, error)
	ApplyContactIntent(context.Context, AuthSession, uuid.UUID, string, string, string) error
	LatestContactChallenge(context.Context, domain.UserID, domain.VerificationPurpose) (*domain.VerificationChallenge, error)
	ContactStats(context.Context, domain.UserID, time.Time, time.Time) (VerificationStats, error)
	BindContactChallenge(context.Context, uuid.UUID, AuthSession) error
	CheckContactBinding(context.Context, uuid.UUID, AuthSession) (bool, error)
	SetVerifiedContact(context.Context, AuthSession, string, string, string) error
}
