package auth

import (
	"context"
	"errors"
	"time"

	"github.com/Neratus/geoguide/internal/domain"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
	"github.com/Neratus/geoguide/internal/pkg/security"
	usecase_errors "github.com/Neratus/geoguide/internal/usecase"
	"github.com/google/uuid"
)

func resetEligible(account *interfaces.PasswordResetAccount) bool {
	return account != nil && (account.EmailVerified || account.CanActivate) && !account.IsBlocked && account.AuthVersion > 0
}

func isResetChallenge(challenge *domain.VerificationChallenge) bool {
	return challenge != nil && challenge.Purpose == domain.VerificationPurposeReset && challenge.Channel == domain.VerificationChannelEmail
}

func (s *VerificationService) withinResetTx(ctx context.Context, fn func(interfaces.PasswordResetTx) error) error {
	return s.repository.WithinVerificationTx(ctx, func(tx interfaces.VerificationTx) error {
		resetTx, ok := tx.(interfaces.PasswordResetTx)
		if !ok {
			return errors.New("password reset transaction unavailable")
		}
		return fn(resetTx)
	})
}

func (s *VerificationService) resetStats(ctx context.Context, tx interfaces.PasswordResetTx, id domain.UserID, now time.Time) (interfaces.VerificationStats, error) {
	return tx.GetResetStats(ctx, id, now.Add(-domain.VerificationIssueWindow), now.Add(-domain.VerificationResendCooldown))
}

// Missing or ineligible accounts and cooldowns intentionally return no issue.
func (s *VerificationService) RequestPasswordReset(ctx context.Context, email string) (*VerificationIssue, error) {
	var issue *VerificationIssue
	err := s.withinResetTx(ctx, func(tx interfaces.PasswordResetTx) error {
		id, err := tx.FindResetUserID(ctx, email)
		if err != nil || uuid.UUID(id) == uuid.Nil {
			return err
		}
		account, err := tx.LockResetAccount(ctx, id)
		if err != nil {
			return err
		}
		if !resetEligible(account) {
			return nil
		}
		currentEmail, err := domain.NormalizeEmail(account.Email)
		if err != nil || currentEmail != email {
			return nil
		}
		now := time.Now().UTC()
		stats, err := s.resetStats(ctx, tx, id, now)
		if err != nil {
			return err
		}
		if checkIssueLimit(stats) != nil {
			return nil
		}
		previous, err := tx.GetLatestResetChallenge(ctx, id)
		if err != nil {
			return err
		}
		issue, err = s.replaceChallenge(ctx, tx, id, account.Email, domain.VerificationPurposeReset, previous, now)
		if err != nil {
			return err
		}
		return tx.BindResetVersion(ctx, issue.VerificationID, account.AuthVersion)
	})
	if err != nil {
		return nil, err
	}
	return issue, nil
}

func (s *VerificationService) ResetPassword(ctx context.Context, id uuid.UUID, code, password string) error {
	if id == uuid.Nil || !security.IsValidOTP(code) {
		return usecase_errors.ErrInvalidVerificationCode
	}
	if err := domain.ValidateNewPassword(password); err != nil {
		return usecase_errors.ErrInvalidRegistration
	}
	var decision error
	err := s.withinResetTx(ctx, func(tx interfaces.PasswordResetTx) error {
		initial, err := tx.GetChallenge(ctx, id)
		if err != nil {
			return err
		}
		if !isResetChallenge(initial) {
			return usecase_errors.ErrInvalidVerificationCode
		}
		account, err := tx.LockResetAccount(ctx, initial.UserID)
		if err != nil {
			return err
		}
		if !resetEligible(account) {
			return usecase_errors.ErrInvalidVerificationCode
		}
		challenge, err := tx.GetChallenge(ctx, id)
		if err != nil {
			return err
		}
		if !isResetChallenge(challenge) || challenge.UserID != account.ID || challenge.Contact != account.Email {
			return usecase_errors.ErrInvalidVerificationCode
		}
		version, err := tx.GetResetVersion(ctx, id)
		if err != nil {
			return err
		}
		if version != account.AuthVersion {
			return usecase_errors.ErrInvalidVerificationCode
		}
		latest, err := tx.GetLatestResetChallenge(ctx, account.ID)
		if err != nil {
			return err
		}
		if latest == nil || latest.ID != id {
			return usecase_errors.ErrInvalidVerificationCode
		}
		now := time.Now().UTC()
		stats, err := s.resetStats(ctx, tx, account.ID, now)
		if err != nil {
			return err
		}
		decision, err = s.checkChallengeCode(ctx, tx, challenge, code, stats, now)
		if err != nil || decision != nil {
			return err
		}
		// Expensive hashing runs only after a valid code and while holding the user lock.
		hash, err := domain.HashNewPassword(password)
		if err != nil {
			return err
		}
		if err := tx.SetResetPassword(ctx, *account, hash); err != nil {
			return err
		}
		if !account.EmailVerified {
			previous, err := tx.GetLatestEmailChallenge(ctx, account.ID)
			if err != nil {
				return err
			}
			if previous != nil && previous.Status == domain.VerificationStatusActive {
				if err := s.finishChallenge(ctx, tx, previous.ID, domain.VerificationStatusSuperseded); err != nil {
					return err
				}
			}
		}
		return s.finishChallenge(ctx, tx, id, domain.VerificationStatusConsumed)
	})
	if err != nil {
		return err
	}
	return decision
}
