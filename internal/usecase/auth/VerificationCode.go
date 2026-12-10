package auth

import (
	"context"
	"time"

	"github.com/Neratus/geoguide/internal/domain"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
	usecase_errors "github.com/Neratus/geoguide/internal/usecase"
)

// The first result is a business rejection; the second is a transaction error.
// A rejection must not roll back a recorded failed attempt.
func (s *VerificationService) checkChallengeCode(ctx context.Context, tx interfaces.VerificationTx, challenge *domain.VerificationChallenge, code string, stats interfaces.VerificationStats, now time.Time) (error, error) {
	switch challenge.Status {
	case domain.VerificationStatusLocked:
		return usecase_errors.ErrTooManyAttempts, nil
	case domain.VerificationStatusExpired:
		return usecase_errors.ErrVerificationExpired, nil
	case domain.VerificationStatusActive:
	default:
		return usecase_errors.ErrInvalidVerificationCode, nil
	}
	if !now.Before(challenge.ExpiresAt) {
		return usecase_errors.ErrVerificationExpired, s.finishChallenge(ctx, tx, challenge.ID, domain.VerificationStatusExpired)
	}
	if challenge.RemainingAttempts() <= 0 {
		return usecase_errors.ErrTooManyAttempts, s.finishChallenge(ctx, tx, challenge.ID, domain.VerificationStatusLocked)
	}
	if stats.Attempts >= verificationAggregateAttempts {
		return usecase_errors.ErrTooManyAttempts, nil
	}
	if s.crypto.VerifyOTP(challengeBinding(challenge), code, challenge.CodeMAC) {
		return nil, nil
	}
	if err := tx.RecordFailure(ctx, challenge.ID); err != nil {
		return nil, err
	}
	if challenge.RemainingAttempts() == 1 {
		return usecase_errors.ErrTooManyAttempts, tx.CancelNotification(ctx, challenge.ID)
	}
	return usecase_errors.ErrInvalidVerificationCode, nil
}
