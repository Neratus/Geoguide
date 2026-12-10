package auth

import (
	"context"
	"fmt"
	"time"

	"github.com/Neratus/geoguide/internal/domain"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
	"github.com/Neratus/geoguide/internal/pkg/security"
	usecase_errors "github.com/Neratus/geoguide/internal/usecase"
	"github.com/google/uuid"
)

func (s *VerificationService) issueEmailChallenge(ctx context.Context, tx interfaces.VerificationTx, userID domain.UserID, email string, now time.Time) (*VerificationIssue, error) {
	return s.issueChallenge(ctx, tx, userID, email, domain.VerificationPurposeEmail, now)
}

func (s *VerificationService) issueChallenge(ctx context.Context, tx interfaces.VerificationTx, userID domain.UserID, email string, purpose domain.VerificationPurpose, now time.Time) (*VerificationIssue, error) {
	challengeID, err := uuid.NewRandom()
	if err != nil {
		return nil, fmt.Errorf("generate challenge id: %w", err)
	}
	outboxID, err := uuid.NewRandom()
	if err != nil {
		return nil, fmt.Errorf("generate outbox id: %w", err)
	}
	code, err := security.GenerateOTP()
	if err != nil {
		return nil, err
	}

	channel := domain.VerificationChannelEmail
	if purpose == domain.VerificationPurposePhone || purpose == domain.VerificationPurposeSMSContactChange {
		channel = domain.VerificationChannelSMS
	}
	expiresAt := now.Add(domain.VerificationCodeTTL)
	challenge := &domain.VerificationChallenge{
		ID:          challengeID,
		UserID:      userID,
		Channel:     channel,
		Contact:     email,
		Purpose:     purpose,
		MaxAttempts: domain.VerificationMaxAttempts,
		Status:      domain.VerificationStatusActive,
		CreatedAt:   now,
		ExpiresAt:   expiresAt,
	}

	binding := challengeBinding(challenge)
	challenge.CodeMAC, err = s.crypto.CodeMAC(binding, code)
	if err != nil {
		return nil, err
	}
	encryptedPayload, err := s.crypto.EncryptOTP(outboxID, binding, code)
	if err != nil {
		return nil, err
	}

	notification := &domain.OutboxNotification{
		ID:               outboxID,
		ChallengeID:      challengeID,
		EventType:        domain.NotificationEventVerification,
		EncryptedPayload: encryptedPayload,
		Status:           domain.NotificationStatusPending,
		MaxAttempts:      domain.NotificationMaxAttempts,
		NextAttemptAt:    now,
		CreatedAt:        now,
		UpdatedAt:        now,
		ExpiresAt:        expiresAt,
	}

	if err := tx.InsertChallenge(ctx, challenge); err != nil {
		return nil, fmt.Errorf("insert verification challenge: %w", err)
	}
	if err := tx.InsertNotification(ctx, notification); err != nil {
		return nil, fmt.Errorf("insert verification notification: %w", err)
	}

	return &VerificationIssue{
		VerificationID: challengeID,
		ExpiresAt:      expiresAt,
		ResendAfter:    now.Add(domain.VerificationResendCooldown),
	}, nil
}

func (s *VerificationService) CreateRegistration(ctx context.Context, user *domain.User) (*VerificationIssue, error) {
	if user == nil {
		return nil, usecase_errors.ErrInvalidRegistration
	}

	var userID domain.UserID
	var issue *VerificationIssue

	err := s.repository.WithinVerificationTx(ctx, func(tx interfaces.VerificationTx) error {
		id, err := tx.InsertUser(ctx, user)
		if err != nil {
			return err
		}
		userID = id
		issue, err = s.issueEmailChallenge(ctx, tx, userID, user.GetEmail(), time.Now().UTC())
		return err
	})
	if err != nil {
		return nil, err
	}

	// Publish the assigned ID only after the transaction commits.
	user.SetId(userID)
	return issue, nil
}

func checkIssueLimit(stats interfaces.VerificationStats) error {
	if stats.CoolingDown {
		return usecase_errors.ErrVerificationCooldown
	}
	if stats.Issued >= int64(domain.VerificationMaxIssues) || stats.Attempts >= verificationAggregateAttempts {
		return usecase_errors.ErrTooManyAttempts
	}
	return nil
}

// The caller must hold the user's row lock and check issuance limits.
func (s *VerificationService) replaceChallenge(ctx context.Context, tx interfaces.VerificationTx, userID domain.UserID, email string, purpose domain.VerificationPurpose, previous *domain.VerificationChallenge, now time.Time) (*VerificationIssue, error) {
	if previous != nil {
		if previous.Status == domain.VerificationStatusActive {
			if err := s.finishChallenge(ctx, tx, previous.ID, domain.VerificationStatusSuperseded); err != nil {
				return nil, err
			}
		} else if err := tx.CancelNotification(ctx, previous.ID); err != nil {
			return nil, err
		}
	}
	return s.issueChallenge(ctx, tx, userID, email, purpose, now)
}
