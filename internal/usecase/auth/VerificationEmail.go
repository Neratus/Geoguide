package auth

import (
	"context"
	"time"

	"github.com/Neratus/geoguide/internal/domain"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
	"github.com/Neratus/geoguide/internal/pkg/security"
	usecase_errors "github.com/Neratus/geoguide/internal/usecase"
	"github.com/google/uuid"
)

func (s *VerificationService) VerifyEmail(ctx context.Context, challengeID uuid.UUID, code, newPassword string) error {
	if challengeID == uuid.Nil || !security.IsValidOTP(code) {
		return usecase_errors.ErrInvalidVerificationCode
	}

	if err := domain.ValidateNewPassword(newPassword); err != nil {
		return usecase_errors.ErrInvalidRegistration
	}

	// Business rejections that modify state must commit before being returned.
	var decision error
	err := s.withinResetTx(ctx, func(tx interfaces.PasswordResetTx) error {
		challenge, _, err := s.loadEmailChallenge(ctx, tx, challengeID)
		if err != nil {
			return err
		}

		now := time.Now().UTC()
		stats, err := s.getEmailStats(ctx, tx, challenge.UserID, now)
		if err != nil {
			return err
		}
		decision, err = s.checkChallengeCode(ctx, tx, challenge, code, stats, now)
		if err != nil || decision != nil {
			return err
		}

		account, err := tx.LockResetAccount(ctx, challenge.UserID)
		if err != nil {
			return err
		}
		if account == nil || !account.CanActivate || account.EmailVerified || account.IsBlocked || account.Email != challenge.Contact {
			return usecase_errors.ErrInvalidVerificationCode
		}
		hash, err := domain.HashNewPassword(newPassword)
		if err != nil {
			return err
		}
		if err := tx.SetResetPassword(ctx, *account, hash); err != nil {
			return err
		}
		return s.finishChallenge(ctx, tx, challenge.ID, domain.VerificationStatusConsumed)
	})
	if err != nil {
		return err
	}
	return decision
}

func (s *VerificationService) ResendEmail(ctx context.Context, challengeID uuid.UUID) (*VerificationIssue, error) {
	if challengeID == uuid.Nil {
		return nil, usecase_errors.ErrInvalidVerificationCode
	}

	var issue *VerificationIssue
	err := s.repository.WithinVerificationTx(ctx, func(tx interfaces.VerificationTx) error {
		challenge, user, err := s.loadEmailChallenge(ctx, tx, challengeID)
		if err != nil {
			return err
		}
		switch challenge.Status {
		case domain.VerificationStatusActive, domain.VerificationStatusExpired, domain.VerificationStatusLocked:
		default:
			return usecase_errors.ErrInvalidVerificationCode
		}

		now := time.Now().UTC()
		if !now.Before(challenge.CreatedAt.Add(verificationResendAccessTTL)) {
			return usecase_errors.ErrVerificationExpired
		}

		issue, err = s.replaceEmailChallenge(ctx, tx, challenge.UserID, user.Email, challenge, now)
		return err
	})
	if err != nil {
		return nil, err
	}
	return issue, nil
}
