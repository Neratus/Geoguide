package authsession

import (
	"context"
	"errors"
	"time"

	"github.com/Neratus/geoguide/internal/domain/interfaces"
	"github.com/google/uuid"
	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
	"golang.org/x/crypto/bcrypt"
)

type SecondFactor struct {
	repo     interfaces.SecondFactorRepository
	sessions *Service
}

func NewSecondFactor(repo interfaces.SecondFactorRepository, sessions *Service) (*SecondFactor, error) {
	if repo == nil || sessions == nil {
		return nil, errors.New("missing second factor dependency")
	}
	return &SecondFactor{repo: repo, sessions: sessions}, nil
}

func (s *SecondFactor) Begin(ctx context.Context, userID uuid.UUID, version int64) (string, error) {
	return s.repo.CreateSecondFactor(ctx, userID, version, "")
}

func (s *SecondFactor) Complete(ctx context.Context, challengeID, code string) (Tokens, error) {
	uid, version, err := s.complete(ctx, challengeID, code, nil)
	if err != nil {
		return Tokens{}, err
	}
	return s.sessions.Issue(ctx, uid, version, true)
}

func (s *SecondFactor) CompleteAuthentication(ctx context.Context, challengeID, code string) (AuthenticationResult, error) {
	uid, version, err := s.complete(ctx, challengeID, code, nil)
	if err != nil {
		return AuthenticationResult{}, err
	}
	return s.sessions.CompleteAuthentication(ctx, uid, version, true)
}

// BeginPasswordChange requires a freshly verified password for this exact session/version.
func (s *SecondFactor) BeginPasswordChange(ctx context.Context, session interfaces.AuthSession) (string, error) {
	if session.ID == "" {
		return "", ErrUnauthorized
	}
	return s.repo.CreateSecondFactor(ctx, session.UserID, session.AuthVersion, session.ID)
}

func (s *SecondFactor) CompletePasswordChange(ctx context.Context, challengeID, code, bearer string) (PasswordChangeProof, error) {
	session, err := s.sessions.Authenticate(ctx, bearer)
	if err != nil {
		return PasswordChangeProof{}, err
	}
	uid, version, err := s.complete(ctx, challengeID, code, &session)
	if err != nil {
		return PasswordChangeProof{}, err
	}
	return s.sessions.IssuePasswordChange(ctx, uid, version, true, bearer)
}

func (s *SecondFactor) complete(ctx context.Context, challengeID, code string, session *interfaces.AuthSession) (uuid.UUID, int64, error) {
	id, err := uuid.Parse(challengeID)
	if err != nil || id == uuid.Nil || len(code) > 72 || len(code) == 0 {
		return uuid.Nil, 0, interfaces.ErrSecondFactorRejected
	}
	return s.repo.CompleteSecondFactor(ctx, id, session, func(proof interfaces.SecondFactorProof) interfaces.SecondFactorResult {
		return verifySecondFactor(proof, code)
	})
}

func verifySecondFactor(proof interfaces.SecondFactorProof, code string) interfaces.SecondFactorResult {
	invalid := interfaces.SecondFactorResult{TOTPStep: -1, BackupIndex: -1}
	if proof.ContactOTPValid != nil {
		if proof.ContactOTPValid(code) {
			return interfaces.SecondFactorResult{Valid: true, TOTPStep: -1, BackupIndex: -1}
		}
		return invalid
	}
	if len(code) == 6 && proof.Secret != "" {
		step := proof.Now.Unix() / 30
		for _, candidate := range []int64{step, step - 1, step + 1} {
			valid, err := totp.ValidateCustom(code, proof.Secret, time.Unix(candidate*30, 0), totp.ValidateOpts{Period: 30, Skew: 0, Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1})
			if err == nil && valid {
				if candidate <= proof.LastTOTPStep {
					return invalid
				}
				return interfaces.SecondFactorResult{Valid: true, TOTPStep: candidate, BackupIndex: -1}
			}
		}
	}
	for i, hash := range proof.BackupCodes {
		if bcrypt.CompareHashAndPassword([]byte(hash), []byte(code)) == nil {
			return interfaces.SecondFactorResult{Valid: true, TOTPStep: -1, BackupIndex: i}
		}
	}
	return invalid
}

// VerifyManagementCode checks a live contact OTP or authenticator code, never a backup code.
func VerifyManagementCode(proof interfaces.SecondFactorProof, code string) interfaces.SecondFactorResult {
	proof.BackupCodes = nil
	return verifySecondFactor(proof, code)
}
