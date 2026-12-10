package user_repo

import (
	"context"
	"errors"
	"time"

	"github.com/Neratus/geoguide/internal/domain"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

var _ interfaces.NotificationRepository = (*PostgresUserRepo)(nil)

// The lease operation is one atomic statement. Keep the claim and its RETURNING
// together; separate SELECT/UPDATE calls would permit concurrent claims.
const factorEnrollmentDeliverySQL = `(c.purpose IN ('email_factor_enrollment','sms_factor_enrollment') AND u.role='USER' AND COALESCE(u.email_verified,false) AND NOT COALESCE(u.is_blocked,false)
 AND ((c.channel='email' AND c.purpose='email_factor_enrollment' AND c.contact=u.email) OR (c.channel='sms' AND c.purpose='sms_factor_enrollment' AND c.contact=u.phone AND COALESCE(u.phone_verified,false)))
 AND EXISTS (SELECT 1 FROM auth_factor_enrollments f WHERE f.id=c.id AND f.user_id=u.id AND f.method=c.channel AND f.auth_version=u.auth_version AND NOT f.consumed AND f.attempts<5 AND f.expires_at>clock_timestamp()))`

const smsFactorDeliveryEligibleSQL = `(c.channel='sms' AND c.contact=u.phone AND u.role='USER'
 AND COALESCE(u.phone_verified,false) AND COALESCE(u.email_verified,false) AND NOT COALESCE(u.is_blocked,false)
 AND NOT COALESCE(u.two_factor_enabled,false) AND NOT EXISTS (SELECT 1 FROM auth_email_second_factor e WHERE e.user_id=u.id)
 AND EXISTS (SELECT 1 FROM auth_sms_second_factor f WHERE f.user_id=u.id)
 AND EXISTS (SELECT 1 FROM auth_second_factor_challenges f WHERE f.id=c.id AND f.user_id=u.id AND f.method='sms'
 AND f.auth_version=u.auth_version AND NOT f.consumed AND f.attempts<5 AND f.expires_at>clock_timestamp()
 AND ((f.purpose='login' AND c.purpose='sms_login_second_factor') OR (f.purpose='password_change' AND c.purpose='sms_password_change_second_factor') OR (f.purpose='factor_management' AND c.purpose='sms_factor_management'))))`

const deliveryAccountEligibleSQL = `((c.purpose IN ('email_contact_change','sms_contact_change') AND c.contact_auth_version=u.auth_version AND c.contact_session_id IS NOT NULL AND COALESCE(u.email_verified,false) AND NOT COALESCE(u.is_blocked,false)) OR ` + factorEnrollmentDeliverySQL + ` OR ` + smsFactorDeliveryEligibleSQL + ` OR (c.channel='sms' AND c.purpose='phone_verification' AND COALESCE(c.phone_auth_version=u.auth_version,false) AND c.phone_session_id IS NOT NULL AND COALESCE(u.email_verified,false) AND NOT COALESCE(u.is_blocked,false)) OR (c.channel = 'email' AND c.contact = u.email AND NOT COALESCE(u.is_blocked,false)
 AND ((c.purpose = 'email_verification' AND NOT COALESCE(u.email_verified,false))
 OR (c.purpose = 'password_reset' AND (COALESCE(u.email_verified,false) OR (u.role='USER' AND NOT COALESCE(u.two_factor_enabled,false) AND NOT COALESCE(u.phone_verified,false) AND NOT EXISTS (SELECT 1 FROM auth_email_second_factor e WHERE e.user_id=u.id) AND NOT EXISTS (SELECT 1 FROM auth_sms_second_factor f WHERE f.user_id=u.id))) AND COALESCE(c.reset_auth_version = u.auth_version,false))
 OR (c.purpose IN ('email_login_second_factor','email_password_change_second_factor','email_factor_management')
 AND u.role='USER' AND COALESCE(u.email_verified,false) AND NOT COALESCE(u.two_factor_enabled,false)
 AND EXISTS (SELECT 1 FROM auth_email_second_factor e WHERE e.user_id=u.id)
 AND EXISTS (SELECT 1 FROM auth_second_factor_challenges f WHERE f.id=c.id AND f.user_id=u.id
 AND f.method='email' AND f.auth_version=u.auth_version AND NOT f.consumed AND f.attempts<5
 AND f.expires_at>clock_timestamp() AND ((f.purpose='login' AND c.purpose='email_login_second_factor')
 OR (f.purpose='password_change' AND c.purpose='email_password_change_second_factor') OR (f.purpose='factor_management' AND c.purpose='email_factor_management')))))))`

const claimVerificationSQL = `
WITH candidate AS (
 SELECT o.id FROM notification_outbox o
 JOIN verification_challenges c ON c.id = o.challenge_id
 JOIN "User" u ON u.id = c.user_id
 WHERE o.event_type = 'send_verification_code' AND ($3::boolean OR c.channel='email')
   AND o.attempt_count < o.max_attempts
   AND o.expires_at > clock_timestamp()
   AND c.status = 'active' AND c.expires_at > clock_timestamp()
   AND c.attempt_count < c.max_attempts
   AND ` + deliveryAccountEligibleSQL + `
   AND ((o.status = 'pending' AND o.next_attempt_at <= clock_timestamp())
     OR (o.status = 'processing' AND o.lease_until <= clock_timestamp()))
 ORDER BY o.next_attempt_at, o.created_at, o.id
 LIMIT 1 FOR UPDATE OF o SKIP LOCKED
), claimed AS (
 UPDATE notification_outbox o
 SET status = 'processing', lease_token = $1,
     lease_until = clock_timestamp() + $2::bigint * interval '1 millisecond',
     attempt_count = attempt_count + 1, updated_at = clock_timestamp()
 FROM candidate WHERE o.id = candidate.id
 RETURNING o.id, o.lease_token, o.challenge_id, o.encrypted_payload,
           o.attempt_count, o.max_attempts, o.expires_at
)
SELECT o.id, o.lease_token, o.challenge_id, c.user_id, c.channel, c.contact,
       c.purpose, o.encrypted_payload, o.attempt_count, o.max_attempts,
       LEAST(o.expires_at,c.expires_at)
FROM claimed o JOIN verification_challenges c ON c.id = o.challenge_id`

func (r *PostgresUserRepo) ClaimVerification(ctx context.Context) (*interfaces.VerificationDelivery, error) {
	return r.ClaimVerificationForChannels(ctx, true)
}

func (r *PostgresUserRepo) ClaimVerificationForChannels(ctx context.Context, allowSMS bool) (*interfaces.VerificationDelivery, error) {
	lease, err := uuid.NewRandom()
	if err != nil {
		return nil, err
	}
	var id, token, challenge, user pgtype.UUID
	var attempts, maxAttempts int32
	var delivery interfaces.VerificationDelivery
	err = r.Pool.QueryRow(ctx, claimVerificationSQL, pgtype.UUID{Bytes: lease, Valid: true}, domain.NotificationLeaseTTL.Milliseconds(), allowSMS).Scan(
		&id, &token, &challenge, &user, &delivery.Channel, &delivery.Contact, &delivery.Purpose, &delivery.Payload, &attempts, &maxAttempts, &delivery.ExpiresAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	delivery.ID, delivery.LeaseToken, delivery.ChallengeID = uuid.UUID(id.Bytes), uuid.UUID(token.Bytes), uuid.UUID(challenge.Bytes)
	delivery.UserID = domain.UserID(uuid.UUID(user.Bytes))
	delivery.Attempts, delivery.MaxAttempts = int(attempts), int(maxAttempts)
	return &delivery, nil
}

const finishVerificationSQL = `
UPDATE notification_outbox SET
 status = $3::varchar,
 encrypted_payload = CASE WHEN $3::varchar = 'pending' THEN encrypted_payload ELSE NULL END,
 lease_token = NULL, lease_until = NULL,
 next_attempt_at = clock_timestamp() + $5::bigint * interval '1 millisecond',
 sent_at = CASE WHEN $3::varchar = 'sent' THEN clock_timestamp() ELSE NULL END,
 last_error_code = NULLIF($4::text, ''), updated_at = clock_timestamp()
WHERE id = $1 AND lease_token = $2 AND status = 'processing'
 AND lease_until > clock_timestamp()`

func (r *PostgresUserRepo) FinishVerificationDelivery(ctx context.Context, id, lease uuid.UUID, status, reason string, delay time.Duration) (bool, error) {
	switch status {
	case "pending", "sent", "failed", "cancelled":
	default:
		return false, errors.New("invalid delivery outcome")
	}
	tag, err := r.Pool.Exec(ctx, finishVerificationSQL, pgtype.UUID{Bytes: id, Valid: true}, pgtype.UUID{Bytes: lease, Valid: true}, status, reason, delay.Milliseconds())
	// Zero affected rows means another worker or verification transaction owns the result.
	return tag.RowsAffected() == 1, err
}

const cleanupVerificationSQL = `
WITH stale AS (
 SELECT o.id,
  CASE WHEN o.expires_at <= clock_timestamp() OR c.expires_at <= clock_timestamp()
       OR c.status <> 'active' OR c.attempt_count >= c.max_attempts
       OR NOT ` + deliveryAccountEligibleSQL + `
       THEN 'cancelled' ELSE 'failed' END AS terminal_status
 FROM notification_outbox o
 JOIN verification_challenges c ON c.id = o.challenge_id
 JOIN "User" u ON u.id = c.user_id
 WHERE o.event_type = 'send_verification_code' AND o.status IN ('pending','processing')
   AND (o.expires_at <= clock_timestamp() OR c.expires_at <= clock_timestamp()
     OR c.status <> 'active' OR c.attempt_count >= c.max_attempts
     OR NOT ` + deliveryAccountEligibleSQL + `
     OR (o.attempt_count >= o.max_attempts AND (o.status = 'pending' OR o.lease_until <= clock_timestamp())))
 ORDER BY o.expires_at LIMIT 100 FOR UPDATE OF o SKIP LOCKED
)
UPDATE notification_outbox o SET status = stale.terminal_status,
 encrypted_payload = NULL, lease_token = NULL, lease_until = NULL,
 last_error_code = CASE WHEN stale.terminal_status = 'failed' THEN 'attempts_exhausted' ELSE 'challenge_inactive' END,
 updated_at = clock_timestamp()
FROM stale WHERE o.id = stale.id`

func (r *PostgresUserRepo) CleanupVerificationDeliveries(ctx context.Context) error {
	if _, err := r.Pool.Exec(ctx, cleanupVerificationSQL); err != nil {
		return err
	}
	// Expired enrollment secrets must not remain indefinitely, even if the user
	// never starts another enrollment. Avoid waiting on live verification.
	_, err := r.Pool.Exec(ctx, `WITH expired AS (
        SELECT id FROM auth_factor_enrollments WHERE NOT consumed AND expires_at <= clock_timestamp()
        ORDER BY expires_at LIMIT 100 FOR UPDATE SKIP LOCKED
    ) UPDATE auth_factor_enrollments f SET consumed=true,encrypted_secret=NULL FROM expired WHERE f.id=expired.id`)
	return err
}
