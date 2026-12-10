package interfaces

import (
	"context"
	"time"

	"github.com/Neratus/geoguide/internal/domain"
	"github.com/google/uuid"
)

type PasswordResetAccount struct {
	ID                       domain.UserID
	Email                    string
	EmailVerified, IsBlocked bool
	AuthVersion              int64
	CanActivate              bool
}

// Implemented by the existing verification transaction, not a second connection.
type PasswordResetTx interface {
	VerificationTx
	FindResetUserID(ctx context.Context, email string) (domain.UserID, error)
	LockResetAccount(ctx context.Context, id domain.UserID) (*PasswordResetAccount, error)
	GetLatestResetChallenge(ctx context.Context, id domain.UserID) (*domain.VerificationChallenge, error)
	GetResetStats(ctx context.Context, id domain.UserID, windowSince, cooldownSince time.Time) (VerificationStats, error)
	BindResetVersion(ctx context.Context, id uuid.UUID, version int64) error
	GetResetVersion(ctx context.Context, id uuid.UUID) (int64, error)
	SetResetPassword(ctx context.Context, account PasswordResetAccount, hash string) error
}
