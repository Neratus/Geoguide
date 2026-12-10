package auth

import (
	"context"
	"time"

	"github.com/Neratus/geoguide/internal/domain"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
	usecase_errors "github.com/Neratus/geoguide/internal/usecase"
)

// ResumeEmailVerification must only be called after a successful password comparison.
// Compare the observed hash against the locked user row to reject stale credentials.
func (s *VerificationService) ResumeEmailVerification(ctx context.Context, userID domain.UserID, authenticatedHash string) (*VerificationIssue, error) {
	var issue *VerificationIssue
	err := s.repository.WithinVerificationTx(ctx, func(tx interfaces.VerificationTx) error {
		user, err := tx.LockUser(ctx, userID)
		if err != nil {
			return err
		}
		if user == nil || user.IsBlocked || user.EmailVerified || authenticatedHash == "" || user.PasswordHash != authenticatedHash {
			return usecase_errors.ErrInvalidCredentials
		}
		if _, err := domain.NormalizeEmail(user.Email); err != nil {
			return usecase_errors.ErrInvalidCredentials
		}
		latest, err := tx.GetLatestEmailChallenge(ctx, userID)
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		if latest != nil && latest.Contact == user.Email && latest.IsActive(now) {
			stats, err := s.getEmailStats(ctx, tx, userID, now)
			if err != nil {
				return err
			}
			if stats.Attempts >= verificationAggregateAttempts {
				return usecase_errors.ErrTooManyAttempts
			}
			issue = &VerificationIssue{VerificationID: latest.ID, ExpiresAt: latest.ExpiresAt, ResendAfter: latest.CreatedAt.Add(domain.VerificationResendCooldown)}
			return nil
		}
		issue, err = s.replaceEmailChallenge(ctx, tx, userID, user.Email, latest, now)
		return err
	})
	if err != nil {
		return nil, err
	}
	return issue, nil
}

// replaceEmailChallenge is shared by authenticated recovery and explicit resend.
// The caller must hold the user's row lock.
func (s *VerificationService) replaceEmailChallenge(ctx context.Context, tx interfaces.VerificationTx, userID domain.UserID, email string, previous *domain.VerificationChallenge, now time.Time) (*VerificationIssue, error) {
	stats, err := s.getEmailStats(ctx, tx, userID, now)
	if err != nil {
		return nil, err
	}
	if err := checkIssueLimit(stats); err != nil {
		return nil, err
	}
	return s.replaceChallenge(ctx, tx, userID, email, domain.VerificationPurposeEmail, previous, now)
}
