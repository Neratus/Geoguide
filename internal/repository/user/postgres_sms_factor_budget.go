package user_repo

import (
	"context"
	"errors"
	"time"

	"github.com/Neratus/geoguide/internal/domain"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
	"github.com/Neratus/geoguide/internal/pkg/security"
)

// ConfigureSMSFactors is called at startup only if SMS delivery is configured.
func (r *PostgresAuthAccountReader) ConfigureSMSFactors(limiter interfaces.RateLimiter, key *security.AuthRateKey) {
	r.smsLimiter, r.smsRateKey = limiter, key
}

// Reuse F02's destination and deployment-wide budgets. A reservation is not refunded
// if the transaction fails, to avoid reopening the budget after ambiguous outcomes.
func (r *PostgresAuthAccountReader) reserveFactorSMS(ctx context.Context, contact string) error {
	if r.smsLimiter == nil || r.smsRateKey == nil {
		return errors.New("SMS factor delivery unavailable")
	}
	normalized, err := domain.NormalizePhone(contact)
	if err != nil || normalized != contact {
		return interfaces.ErrSecondFactorRejected
	}
	for _, budget := range []struct {
		operation, value string
		limit            int
		window           time.Duration
	}{
		{"phone-start-destination", contact, 3, time.Hour},
		{"phone-start-global", "all", 100, 24 * time.Hour},
	} {
		allowed, err := r.smsLimiter.Allow(ctx, r.smsRateKey.Key(budget.operation, budget.value), budget.limit, budget.window)
		if err != nil {
			return errors.New("SMS factor rate limiter unavailable")
		}
		if !allowed {
			return interfaces.ErrSecondFactorLimit
		}
	}
	return nil
}
