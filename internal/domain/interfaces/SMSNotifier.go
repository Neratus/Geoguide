package interfaces

import (
	"context"
	"errors"
	"time"
)

var ErrSMSPermanent = errors.New("SMS delivery permanently rejected")

type SMSNotifier interface {
	SendVerificationSMS(ctx context.Context, phone, code string, expiresAt time.Time) error
}
