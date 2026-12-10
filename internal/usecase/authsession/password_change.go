package authsession

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"time"

	"github.com/Neratus/geoguide/internal/domain"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
)

var ErrPasswordReuse = errors.New("new password must differ from current password")
var ErrPasswordChangeInput = errors.New("invalid new password")

type PasswordChangeProof struct {
	Secret    string `json:"-"`
	ExpiresAt time.Time
}

func passwordChangeDigest(raw string) ([32]byte, error) {
	if len(raw) != 43 {
		return [32]byte{}, interfaces.ErrPasswordChangeProof
	}
	decoded, err := base64.RawURLEncoding.Strict().DecodeString(raw)
	if err != nil || len(decoded) != 32 || base64.RawURLEncoding.EncodeToString(decoded) != raw {
		return [32]byte{}, interfaces.ErrPasswordChangeProof
	}
	return sha256.Sum256(decoded), nil
}

// IssuePasswordChange is an internal authentication continuation, NOT a public endpoint.
// Call only after fresh password verification and any required fresh second factor.
// verifiedVersion is from that proof; bearer must be empty for the due flow.
// Transport/use case must enforce rate limits before calling this method.
func (s *Service) IssuePasswordChange(ctx context.Context, id uuid.UUID, verifiedVersion int64, secondFactorVerified bool, bearer string) (PasswordChangeProof, error) {
	if s.passwordChanges == nil {
		return PasswordChangeProof{}, errors.New("password change unavailable")
	}
	binding := interfaces.PasswordChangeBinding{UserID: id, AuthVersion: verifiedVersion, Intent: interfaces.PasswordChangeDue}
	if bearer != "" {
		session, err := s.Authenticate(ctx, bearer)
		if err != nil {
			return PasswordChangeProof{}, err
		}
		if session.UserID != id || session.AuthVersion != verifiedVersion {
			return PasswordChangeProof{}, ErrUnauthorized
		}
		binding.Intent, binding.SessionID = interfaces.PasswordChangeVoluntary, session.ID
	}
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return PasswordChangeProof{}, err
	}
	expires, err := s.passwordChanges.CreatePasswordChange(ctx, sha256.Sum256(secret[:]), binding, func(state interfaces.AuthAccountState, now time.Time) error {
		if !eligible(state) || state.UserID != id || state.AuthVersion != verifiedVersion || (state.FactorMethod() != "none" && !secondFactorVerified) {
			return ErrUnauthorized
		}
		if s.passwordPolicy.Due(state.PasswordChangedAt, now) != (binding.Intent == interfaces.PasswordChangeDue) {
			return interfaces.ErrPasswordChangeProof
		}
		return nil
	})
	if err != nil {
		return PasswordChangeProof{}, err
	}
	return PasswordChangeProof{Secret: base64.RawURLEncoding.EncodeToString(secret[:]), ExpiresAt: expires}, nil
}

// CompletePasswordChange issues no session. A voluntary proof requires the originating live session.
// The use case/transport must apply IP and proof attempt limits before calling it.
func (s *Service) CompletePasswordChange(ctx context.Context, raw, newPassword, bearer string) error {
	if s.passwordChanges == nil {
		return errors.New("password change unavailable")
	}
	digest, err := passwordChangeDigest(raw)
	if err != nil {
		return err
	}
	if err := domain.ValidateNewPassword(newPassword); err != nil {
		return ErrPasswordChangeInput
	}
	var session *interfaces.AuthSession
	if bearer != "" {
		current, err := s.Authenticate(ctx, bearer)
		if err != nil {
			return err
		}
		session = &current
	}
	return s.passwordChanges.CompletePasswordChange(ctx, digest, session, func(state interfaces.AuthAccountState, intent interfaces.PasswordChangeIntent, now time.Time) (string, error) {
		if !eligible(state) || s.passwordPolicy.Due(state.PasswordChangedAt, now) != (intent == interfaces.PasswordChangeDue) {
			return "", interfaces.ErrPasswordChangeProof
		}
		switch err := bcrypt.CompareHashAndPassword([]byte(state.PasswordHash), []byte(newPassword)); {
		case err == nil:
			return "", ErrPasswordReuse
		case !errors.Is(err, bcrypt.ErrMismatchedHashAndPassword):
			return "", errors.New("invalid stored password hash")
		}
		return domain.HashNewPassword(newPassword)
	})
}
