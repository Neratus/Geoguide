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

const (
	verificationAggregateAttempts = 10
	verificationResendAccessTTL   = 24 * time.Hour
)

type VerificationIssue struct {
	VerificationID uuid.UUID
	ExpiresAt      time.Time
	ResendAfter    time.Time
}

type VerificationService struct {
	repository interfaces.VerificationRepository
	crypto     *security.VerificationCrypto
}

func NewVerificationService(repository interfaces.VerificationRepository, crypto *security.VerificationCrypto) (*VerificationService, error) {
	if repository == nil {
		return nil, errors.New("verification repository is required")
	}
	if crypto == nil {
		return nil, errors.New("verification crypto is required")
	}
	return &VerificationService{repository: repository, crypto: crypto}, nil
}

func challengeBinding(challenge *domain.VerificationChallenge) security.OTPBinding {
	return security.OTPBinding{
		ChallengeID: challenge.ID,
		UserID:      uuid.UUID(challenge.UserID),
		Channel:     string(challenge.Channel),
		Contact:     challenge.Contact,
		Purpose:     string(challenge.Purpose),
	}
}

func (s *VerificationService) loadEmailChallenge(ctx context.Context, tx interfaces.VerificationTx, challengeID uuid.UUID) (*domain.VerificationChallenge, *interfaces.VerificationUser, error) {
	initial, err := tx.GetChallenge(ctx, challengeID)
	if err != nil {
		return nil, nil, err
	}
	if initial == nil || initial.Channel != domain.VerificationChannelEmail || initial.Purpose != domain.VerificationPurposeEmail {
		return nil, nil, usecase_errors.ErrInvalidVerificationCode
	}

	// Serialize verification operations on the user row, then reload the challenge.
	user, err := tx.LockUser(ctx, initial.UserID)
	if err != nil {
		return nil, nil, err
	}
	if user == nil || user.IsBlocked || user.EmailVerified {
		return nil, nil, usecase_errors.ErrInvalidVerificationCode
	}

	challenge, err := tx.GetChallenge(ctx, challengeID)
	if err != nil {
		return nil, nil, err
	}
	if challenge == nil || challenge.UserID != initial.UserID || challenge.Channel != domain.VerificationChannelEmail || challenge.Purpose != domain.VerificationPurposeEmail {
		return nil, nil, usecase_errors.ErrInvalidVerificationCode
	}
	if challenge.Contact != user.Email {
		return nil, nil, usecase_errors.ErrInvalidVerificationCode
	}

	latest, err := tx.GetLatestEmailChallenge(ctx, challenge.UserID)
	if err != nil {
		return nil, nil, err
	}
	if latest == nil || latest.ID != challenge.ID {
		return nil, nil, usecase_errors.ErrInvalidVerificationCode
	}
	return challenge, user, nil
}

func (s *VerificationService) finishChallenge(ctx context.Context, tx interfaces.VerificationTx, challengeID uuid.UUID, status domain.VerificationStatus) error {
	if err := tx.FinishChallenge(ctx, challengeID, status); err != nil {
		return err
	}
	return tx.CancelNotification(ctx, challengeID)
}

func (s *VerificationService) getEmailStats(ctx context.Context, tx interfaces.VerificationTx, userID domain.UserID, now time.Time) (interfaces.VerificationStats, error) {
	return tx.GetEmailStats(ctx, userID, now.Add(-domain.VerificationIssueWindow), now.Add(-domain.VerificationResendCooldown))
}
