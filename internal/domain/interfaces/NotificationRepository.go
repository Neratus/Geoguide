package interfaces

import (
	"context"
	"github.com/Neratus/geoguide/internal/domain"
	"github.com/google/uuid"
	"time"
)

type VerificationDelivery struct {
	ID, LeaseToken, ChallengeID uuid.UUID
	UserID                      domain.UserID
	Channel, Contact, Purpose   string
	Payload                     []byte
	Attempts, MaxAttempts       int
	ExpiresAt                   time.Time
}

type NotificationRepository interface {
	ClaimVerification(ctx context.Context) (*VerificationDelivery, error)
	FinishVerificationDelivery(ctx context.Context, id, lease uuid.UUID, status, reason string, delay time.Duration) (bool, error)
	CleanupVerificationDeliveries(ctx context.Context) error
}
