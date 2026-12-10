package user_repo

import (
	"context"
	"database/sql"
	"errors"

	"github.com/Neratus/geoguide/internal/domain/interfaces"
	"github.com/Neratus/geoguide/internal/pkg/security"
	"github.com/google/uuid"
)

type PostgresAuthAccountReader struct {
	primary            *sql.DB
	totpKeys           *security.TOTPKeyring
	verificationCrypto *security.VerificationCrypto
	authTiming         security.AuthTiming
	smsLimiter         interfaces.RateLimiter
	smsRateKey         *security.AuthRateKey
}

func NewPostgresAuthAccountReader(primary *sql.DB) (*PostgresAuthAccountReader, error) {
	if primary == nil {
		return nil, errors.New("primary database is required")
	}
	return &PostgresAuthAccountReader{primary: primary}, nil
}

var _ interfaces.AuthAccountReader = (*PostgresAuthAccountReader)(nil)

func (r *PostgresAuthAccountReader) GetAuthAccount(ctx context.Context, userID uuid.UUID) (interfaces.AuthAccountState, error) {
	state := interfaces.AuthAccountState{UserID: userID}
	var changed sql.NullTime
	err := r.primary.QueryRowContext(ctx, `SELECT role, auth_version, password_hash, password_changed_at,
        COALESCE(email_verified,false), COALESCE(is_blocked,false), COALESCE(two_factor_enabled,false),
        EXISTS (SELECT 1 FROM auth_email_second_factor e WHERE e.user_id="User".id),
        EXISTS (SELECT 1 FROM auth_sms_second_factor f WHERE f.user_id="User".id), COALESCE(phone_verified,false)
        FROM "User" WHERE id = $1`, userID).Scan(&state.Role, &state.AuthVersion, &state.PasswordHash, &changed, &state.EmailVerified, &state.Blocked, &state.TwoFactorEnabled, &state.EmailSecondFactorEnabled, &state.SMSSecondFactorEnabled, &state.PhoneVerified)
	if errors.Is(err, sql.ErrNoRows) {
		return interfaces.AuthAccountState{}, interfaces.ErrAuthSessionMissing
	}
	if err != nil {
		return interfaces.AuthAccountState{}, err
	}
	if changed.Valid {
		state.PasswordChangedAt = changed.Time.UTC()
	}
	return state, nil
}

// The production constructors supply the existing independent HMAC and outbox keys.
func NewPostgresAuthAccountReaderWithEmailFactor(primary *sql.DB, crypto *security.VerificationCrypto, timing ...security.AuthTiming) (*PostgresAuthAccountReader, error) {
	if crypto == nil {
		return nil, errors.New("verification crypto is required")
	}
	r, err := NewPostgresAuthAccountReader(primary)
	if err != nil {
		return nil, err
	}
	r.verificationCrypto = crypto
	if len(timing) > 0 {
		r.authTiming = timing[0]
	}
	return r, nil
}
