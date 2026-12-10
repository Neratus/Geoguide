package user_repo

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/Neratus/geoguide/internal/domain"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
	"github.com/Neratus/geoguide/internal/pkg/security"
	"github.com/google/uuid"
)

const secondFactorAccountSQL = `SELECT auth_version, CASE
 WHEN COALESCE(two_factor_enabled,false) THEN 'totp'
 WHEN role='USER' AND EXISTS (SELECT 1 FROM auth_sms_second_factor f WHERE f.user_id="User".id) THEN 'sms'
 WHEN role='USER' AND EXISTS (SELECT 1 FROM auth_email_second_factor e WHERE e.user_id="User".id) THEN 'email'
 ELSE 'none' END, CASE WHEN EXISTS (SELECT 1 FROM auth_sms_second_factor f WHERE f.user_id="User".id) THEN CASE WHEN COALESCE(phone_verified,false) THEN COALESCE(phone,'') ELSE '' END ELSE email END FROM "User" WHERE id=$1 AND COALESCE(email_verified,false)
 AND NOT COALESCE(is_blocked,false) FOR UPDATE`

func contactFactorPurpose(method, purpose string) string {
	if purpose == "factor_management" {
		if method == "sms" {
			return string(domain.VerificationPurposeSMSManagement)
		}
		return string(domain.VerificationPurposeEmailManagement)
	}
	if method == "sms" {
		if purpose == "password_change" {
			return string(domain.VerificationPurposeSMSPasswordChange)
		}
		return string(domain.VerificationPurposeSMSLogin)
	}
	if purpose == "password_change" {
		return string(domain.VerificationPurposeEmailPasswordChange)
	}
	return string(domain.VerificationPurposeEmailLogin)
}

// The caller holds the User row lock. Cancel pending delivery and supersede the OTP
// in the same transaction as the second-factor challenge replacement.
func supersedeContactFactor(ctx context.Context, tx *sql.Tx, uid uuid.UUID, purpose string) error {
	_, err := tx.ExecContext(ctx, `WITH superseded AS (
  UPDATE verification_challenges SET status='superseded' WHERE user_id=$1 AND purpose IN ($2,$3) AND status='active' RETURNING id
 ) UPDATE notification_outbox SET status='cancelled', encrypted_payload=NULL, lease_token=NULL, lease_until=NULL,
 updated_at=clock_timestamp(), last_error_code='challenge_inactive'
 WHERE challenge_id IN (SELECT id FROM superseded) AND status IN ('pending','processing')`, uid, contactFactorPurpose("email", purpose), contactFactorPurpose("sms", purpose))
	return err
}

func (r *PostgresAuthAccountReader) issueContactFactor(ctx context.Context, tx *sql.Tx, id, uid uuid.UUID, contact, method, purpose string) error {
	if r.verificationCrypto == nil {
		return errors.New("contact second factor crypto unavailable")
	}
	code, err := security.GenerateOTP()
	if err != nil {
		return err
	}
	outboxID, err := uuid.NewRandom()
	if err != nil {
		return err
	}
	binding := security.OTPBinding{ChallengeID: id, UserID: uid, Channel: method, Contact: contact, Purpose: contactFactorPurpose(method, purpose)}
	mac, err := r.verificationCrypto.CodeMAC(binding, code)
	if err != nil {
		return err
	}
	payload, err := r.verificationCrypto.EncryptOTP(outboxID, binding, code)
	if err != nil {
		return err
	}
	// Same ID and absolute lifetime as the authentication challenge. The parent
	// binds the OTP to auth_version, intent and (for voluntary changes) session ID.
	if _, err := tx.ExecContext(ctx, `INSERT INTO verification_challenges(id,user_id,channel,contact,purpose,code_mac,created_at,expires_at,max_attempts)
 SELECT id,user_id,$5,$2,$3,$4,created_at,expires_at,5 FROM auth_second_factor_challenges WHERE id=$1`, id, contact, binding.Purpose, mac, method); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO notification_outbox(id,challenge_id,event_type,encrypted_payload,max_attempts,next_attempt_at,created_at,updated_at,expires_at)
 SELECT $2,id,'send_verification_code',$3,$4,created_at,created_at,created_at,expires_at FROM verification_challenges WHERE id=$1`, id, outboxID, payload, domain.NotificationMaxAttempts)
	return err
}

// Called with the User and scoped authentication challenge locked. The verification
// record shares their lifetime and failed-attempt counter. Never try TOTP/backups here.
func (r *PostgresAuthAccountReader) completeContactFactor(ctx context.Context, tx *sql.Tx, id, uid uuid.UUID, version int64, expectedContact, method, purpose string, attempts int, total int64, verify func(interfaces.SecondFactorProof) interfaces.SecondFactorResult) (uuid.UUID, int64, error) {
	if r.verificationCrypto == nil {
		return uuid.Nil, 0, errors.New("contact second factor crypto unavailable")
	}
	var mac []byte
	var status, contact string
	var count int
	var expires, now time.Time
	err := tx.QueryRowContext(ctx, `SELECT code_mac,status,contact,attempt_count,expires_at,clock_timestamp() FROM verification_challenges
 WHERE id=$1 AND user_id=$2 AND channel=$4 AND purpose=$3 FOR UPDATE`, id, uid, contactFactorPurpose(method, purpose), method).Scan(&mac, &status, &contact, &count, &expires, &now)
	if err != nil {
		return uuid.Nil, 0, err
	}
	if status != "active" || contact != expectedContact || count != attempts || !now.Before(expires) {
		return uuid.Nil, 0, interfaces.ErrSecondFactorRejected
	}
	binding := security.OTPBinding{ChallengeID: id, UserID: uid, Channel: method, Contact: contact, Purpose: contactFactorPurpose(method, purpose)}
	result := verify(interfaces.SecondFactorProof{Now: now, ContactOTPValid: func(code string) bool { return r.verificationCrypto.VerifyOTP(binding, code, mac) }})
	if !result.Valid {
		if _, err := tx.ExecContext(ctx, `UPDATE auth_second_factor_challenges SET attempts=attempts+1,last_failed_at=clock_timestamp() WHERE id=$1`, id); err != nil {
			return uuid.Nil, 0, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE verification_challenges SET attempt_count=attempt_count+1,status=CASE WHEN attempt_count+1>=max_attempts THEN 'locked' ELSE status END WHERE id=$1`, id); err != nil {
			return uuid.Nil, 0, err
		}
		if attempts+1 >= 5 || total+1 >= 10 {
			if err := cancelContactFactorDelivery(ctx, tx, id); err != nil {
				return uuid.Nil, 0, err
			}
		}
		if err := tx.Commit(); err != nil {
			return uuid.Nil, 0, err
		}
		if attempts+1 >= 5 || total+1 >= 10 {
			return uuid.Nil, 0, interfaces.ErrSecondFactorLimit
		}
		return uuid.Nil, 0, interfaces.ErrSecondFactorRejected
	}
	if _, err := tx.ExecContext(ctx, `UPDATE auth_second_factor_challenges SET consumed=true,management_verified_at=CASE WHEN purpose='factor_management' THEN clock_timestamp() ELSE NULL END WHERE id=$1`, id); err != nil {
		return uuid.Nil, 0, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE verification_challenges SET status='consumed',consumed_at=clock_timestamp() WHERE id=$1`, id); err != nil {
		return uuid.Nil, 0, err
	}
	if err := cancelContactFactorDelivery(ctx, tx, id); err != nil {
		return uuid.Nil, 0, err
	}
	if err := tx.Commit(); err != nil {
		return uuid.Nil, 0, err
	}
	return uid, version, nil
}

func cancelContactFactorDelivery(ctx context.Context, tx *sql.Tx, id uuid.UUID) error {
	_, err := tx.ExecContext(ctx, `UPDATE notification_outbox SET status='cancelled',encrypted_payload=NULL,lease_token=NULL,lease_until=NULL,
 updated_at=clock_timestamp(),last_error_code='challenge_inactive' WHERE challenge_id=$1 AND status IN ('pending','processing')`, id)
	return err
}
