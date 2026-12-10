package interfaces

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
)

var ErrFactorEnrollmentIneligible = errors.New("account not eligible for requested factor transition")

type FactorEnrollmentRepository interface {
	CreateFactorEnrollment(context.Context, AuthSession, uuid.UUID, string, string) (time.Time, error)
	CompleteFactorEnrollment(context.Context, AuthSession, uuid.UUID, string, func(string, time.Time) (int64, []string, error)) error
	CreateManagementFactor(context.Context, AuthSession, string) (string, time.Time, error)
	CompleteManagementFactor(context.Context, uuid.UUID, AuthSession, string, func(SecondFactorProof) SecondFactorResult) (uuid.UUID, int64, error)
	CreateFactorReplacement(context.Context, AuthSession, uuid.UUID, uuid.UUID, string, string, string) (time.Time, error)
	DisableFactor(context.Context, AuthSession, uuid.UUID, string) error
	RegenerateBackupCodes(context.Context, AuthSession, uuid.UUID, []string) error
}
