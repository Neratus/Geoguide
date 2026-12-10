package interfaces

import (
	"context"
	"time"

	"github.com/Neratus/geoguide/internal/domain"
	"github.com/google/uuid"
)

type VerificationUser struct {
	Email         string
	PasswordHash  string
	EmailVerified bool
	IsBlocked     bool
}

type VerificationStats struct {
	Issued      int64
	Attempts    int64
	CoolingDown bool
}

// VerificationRepository provides a transactional
// boundary for registration and contact verification.
type VerificationRepository interface {
	WithinVerificationTx(
		ctx context.Context,
		fn func(VerificationTx) error,
	) error
}

// VerificationTx contains operations executed
// using the same PostgreSQL transaction.
type VerificationTx interface {
	InsertUser(
		ctx context.Context,
		user *domain.User,
	) (domain.UserID, error)

	LockUser(
		ctx context.Context,
		userID domain.UserID,
	) (*VerificationUser, error)

	InsertChallenge(
		ctx context.Context,
		challenge *domain.VerificationChallenge,
	) error

	GetChallenge(
		ctx context.Context,
		challengeID uuid.UUID,
	) (*domain.VerificationChallenge, error)

	GetLatestEmailChallenge(
		ctx context.Context,
		userID domain.UserID,
	) (*domain.VerificationChallenge, error)

	GetEmailStats(
		ctx context.Context,
		userID domain.UserID,
		windowSince time.Time,
		cooldownSince time.Time,
	) (VerificationStats, error)

	RecordFailure(
		ctx context.Context,
		challengeID uuid.UUID,
	) error

	FinishChallenge(
		ctx context.Context,
		challengeID uuid.UUID,
		status domain.VerificationStatus,
	) error

	MarkEmailVerified(
		ctx context.Context,
		userID domain.UserID,
		contact string,
	) error

	InsertNotification(
		ctx context.Context,
		notification *domain.OutboxNotification,
	) error

	CancelNotification(
		ctx context.Context,
		challengeID uuid.UUID,
	) error
}
