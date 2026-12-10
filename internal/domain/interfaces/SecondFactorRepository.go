package interfaces

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
)

var ErrSecondFactorLimit = errors.New("second factor attempt limit reached")
var ErrSecondFactorRejected = errors.New("second factor rejected")

type SecondFactorProof struct {
	Secret          string
	BackupCodes     []string
	LastTOTPStep    int64
	Now             time.Time
	ContactOTPValid func(code string) bool
}

type SecondFactorResult struct {
	Valid       bool
	TOTPStep    int64
	BackupIndex int
}

type SecondFactorRepository interface {
	CreateSecondFactor(ctx context.Context, userID uuid.UUID, version int64, sessionID string) (string, error)
	CompleteSecondFactor(ctx context.Context, challengeID uuid.UUID, session *AuthSession, verify func(SecondFactorProof) SecondFactorResult) (uuid.UUID, int64, error)
}
