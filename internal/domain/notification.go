package domain

import (
	"time"

	"github.com/google/uuid"
)

type NotificationStatus string

const (
	NotificationStatusPending    NotificationStatus = "pending"
	NotificationStatusProcessing NotificationStatus = "processing"
	NotificationStatusSent       NotificationStatus = "sent"
	NotificationStatusFailed     NotificationStatus = "failed"
	NotificationStatusCancelled  NotificationStatus = "cancelled"
)

const (
	NotificationEventVerification = "send_verification_code"

	NotificationMaxAttempts = 5
	NotificationLeaseTTL    = 60 * time.Second
)

type OutboxNotification struct {
	ID               uuid.UUID
	ChallengeID      uuid.UUID
	EventType        string
	EncryptedPayload []byte

	Status       NotificationStatus
	AttemptCount int
	MaxAttempts  int

	NextAttemptAt time.Time

	LeaseToken *uuid.UUID
	LeaseUntil *time.Time

	CreatedAt time.Time
	UpdatedAt time.Time
	ExpiresAt time.Time
	SentAt    *time.Time

	LastErrorCode string
}

func (n *OutboxNotification) IsExpired(now time.Time) bool {
	return !now.Before(n.ExpiresAt)
}

func (n *OutboxNotification) HasAttemptsRemaining() bool {
	return n.AttemptCount < n.MaxAttempts
}
