package authsession

import (
	"context"
	"errors"

	"github.com/google/uuid"
)

// AuthenticationResult contains exactly one continuation on success. It is not a wire DTO.
type AuthenticationResult struct {
	Tokens         Tokens               `json:"-"`
	PasswordChange *PasswordChangeProof `json:"-"`
}

// CompleteAuthentication is called only after the password and all required factors have been verified.
// Issue checks the authoritative account before returning either a session or a due-password error.
func (s *Service) CompleteAuthentication(ctx context.Context, id uuid.UUID, version int64, factorVerified bool) (AuthenticationResult, error) {
	tokens, err := s.Issue(ctx, id, version, factorVerified)
	if err == nil {
		return AuthenticationResult{Tokens: tokens}, nil
	}
	if !errors.Is(err, ErrPasswordChangeRequired) {
		return AuthenticationResult{}, err
	}
	proof, err := s.IssuePasswordChange(ctx, id, version, factorVerified, "")
	if err != nil {
		return AuthenticationResult{}, err
	}
	return AuthenticationResult{PasswordChange: &proof}, nil
}
