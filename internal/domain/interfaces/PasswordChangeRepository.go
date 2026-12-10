package interfaces

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
)

var ErrPasswordChangeLimit = errors.New("password change issuance limit reached")

var ErrPasswordChangeProof = errors.New("invalid password change proof")

type PasswordChangeIntent string

const (
	PasswordChangeDue       PasswordChangeIntent = "due"
	PasswordChangeVoluntary PasswordChangeIntent = "voluntary"
)

type PasswordChangeBinding struct {
	UserID      uuid.UUID
	AuthVersion int64
	Intent      PasswordChangeIntent
	SessionID   string
}

// Callbacks run inside the primary transaction under the user row lock.
// A callback error must leave the proof and password unchanged.
type PasswordChangeRepository interface {
	CreatePasswordChange(ctx context.Context, digest [32]byte, binding PasswordChangeBinding, validate func(AuthAccountState, time.Time) error) (time.Time, error)
	CompletePasswordChange(ctx context.Context, digest [32]byte, session *AuthSession, replace func(AuthAccountState, PasswordChangeIntent, time.Time) (string, error)) error
}
