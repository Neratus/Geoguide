package user_repo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/Neratus/geoguide/internal/domain"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
	"github.com/Neratus/geoguide/internal/pkg/security"
	"github.com/google/uuid"
)

var _ interfaces.FactorEnrollmentRepository = (*PostgresAuthAccountReader)(nil)

func lockFactorEnrollment(ctx context.Context, tx *sql.Tx, s interfaces.AuthSession, method, previous string) (string, error) {
	state, err := lockPasswordAccount(ctx, tx, s.UserID)
	if err != nil {
		return "", err
	}
	if state.Role != s.Role || state.AuthVersion != s.AuthVersion || !state.EmailVerified || state.Blocked || state.FactorMethod() != previous || !state.AllowsFactorTransition(method) {
		return "", interfaces.ErrFactorEnrollmentIneligible
	}
	var contact string
	if method == "sms" {
		if !state.PhoneVerified {
			return "", interfaces.ErrFactorEnrollmentIneligible
		}
		err = tx.QueryRowContext(ctx, `SELECT COALESCE(phone,'') FROM "User" WHERE id=$1`, s.UserID).Scan(&contact)
		if err != nil {
			return "", err
		}
		normalized, err := domain.NormalizePhone(contact)
		if err != nil || normalized != contact {
			return "", interfaces.ErrFactorEnrollmentIneligible
		}
		return contact, nil
	}
	err = tx.QueryRowContext(ctx, `SELECT email FROM "User" WHERE id=$1`, s.UserID).Scan(&contact)
	return contact, err
}

func (r *PostgresAuthAccountReader) CreateFactorEnrollment(ctx context.Context, s interfaces.AuthSession, id uuid.UUID, method, secret string) (time.Time, error) {
	return r.createFactorEnrollment(ctx, s, id, uuid.Nil, method, secret, "none")
}

func (r *PostgresAuthAccountReader) CreateFactorReplacement(ctx context.Context, s interfaces.AuthSession, id, managementID uuid.UUID, method, secret, previous string) (time.Time, error) {
	if previous != "email" && previous != "sms" && previous != "totp" {
		return time.Time{}, interfaces.ErrFactorEnrollmentIneligible
	}
	return r.createFactorEnrollment(ctx, s, id, managementID, method, secret, previous)
}

func (r *PostgresAuthAccountReader) createFactorEnrollment(ctx context.Context, s interfaces.AuthSession, id, managementID uuid.UUID, method, secret, previous string) (time.Time, error) {
	if r.verificationCrypto == nil || id == uuid.Nil || s.ID == "" || (method != "email" && method != "totp" && method != "sms") {
		return time.Time{}, errors.New("invalid enrollment dependency or input")
	}
	tx, err := r.primary.BeginTx(ctx, nil)
	if err != nil {
		return time.Time{}, err
	}
	defer tx.Rollback()
	contact, err := lockFactorEnrollment(ctx, tx, s, method, previous)
	if err != nil {
		return time.Time{}, err
	}
	var now time.Time
	if err := tx.QueryRowContext(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
		return time.Time{}, err
	}
	if !now.Before(s.ExpiresAt) {
		return time.Time{}, interfaces.ErrFactorEnrollmentIneligible
	}
	if previous != "none" {
		if err := applyManagementAuthorization(ctx, tx, s, managementID, previous, method); err != nil {
			return time.Time{}, err
		}
	}
	var count, failures int64
	var cooling bool
	err = tx.QueryRowContext(ctx, `SELECT count(*) FILTER(WHERE created_at >= $2), COALESCE(sum(attempts) FILTER(WHERE last_failed_at >= $2),0), COALESCE(bool_or(method IN ('email','sms') AND created_at>$3),false) FROM auth_factor_enrollments WHERE user_id=$1`, s.UserID, now.Add(-15*time.Minute), now.Add(-r.authTiming.EmailCooldown())).Scan(&count, &failures, &cooling)
	if err != nil {
		return time.Time{}, err
	}
	if count >= 5 || failures >= 10 || ((method == "email" || method == "sms") && cooling) {
		return time.Time{}, interfaces.ErrSecondFactorLimit
	}
	if _, err := tx.ExecContext(ctx, `WITH old AS (UPDATE verification_challenges SET status='superseded' WHERE user_id=$1 AND purpose IN ('email_factor_enrollment','sms_factor_enrollment') AND status='active' RETURNING id) UPDATE notification_outbox SET status='cancelled',encrypted_payload=NULL,lease_token=NULL,lease_until=NULL,updated_at=clock_timestamp(),last_error_code='challenge_inactive' WHERE challenge_id IN (SELECT id FROM old) AND status IN ('pending','processing')`, s.UserID); err != nil {
		return time.Time{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE auth_factor_enrollments SET consumed=true,encrypted_secret=NULL WHERE user_id=$1 AND NOT consumed`, s.UserID); err != nil {
		return time.Time{}, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM auth_factor_enrollments WHERE user_id=$1 AND expires_at<$2 AND (last_failed_at IS NULL OR last_failed_at<$2)`, s.UserID, now.Add(-24*time.Hour)); err != nil {
		return time.Time{}, err
	}
	var encrypted []byte
	if method == "totp" {
		encrypted, err = r.verificationCrypto.EncryptEnrollmentSecret(id, s.UserID, secret)
		if err != nil {
			return time.Time{}, err
		}
	}
	expires := now.Add(5 * time.Minute)
	if _, err := tx.ExecContext(ctx, `INSERT INTO auth_factor_enrollments(id,user_id,auth_version,session_id,method,encrypted_secret,created_at,expires_at,previous_method) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)`, id, s.UserID, s.AuthVersion, s.ID, method, encrypted, now, expires, previous); err != nil {
		return time.Time{}, err
	}
	if method == "sms" {
		if err := r.reserveFactorSMS(ctx, contact); err != nil {
			return time.Time{}, err
		}
	}
	if method == "email" || method == "sms" {
		code, err := security.GenerateOTP()
		if err != nil {
			return time.Time{}, err
		}
		outbox, err := uuid.NewRandom()
		if err != nil {
			return time.Time{}, err
		}
		binding := security.OTPBinding{ChallengeID: id, UserID: s.UserID, Channel: method, Contact: contact, Purpose: contactEnrollmentPurpose(method)}
		mac, err := r.verificationCrypto.CodeMAC(binding, code)
		if err != nil {
			return time.Time{}, err
		}
		payload, err := r.verificationCrypto.EncryptOTP(outbox, binding, code)
		if err != nil {
			return time.Time{}, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO verification_challenges(id,user_id,channel,contact,purpose,code_mac,created_at,expires_at,max_attempts) VALUES($1,$2,$8,$3,$4,$5,$6,$7,5)`, id, s.UserID, contact, binding.Purpose, mac, now, expires, method); err != nil {
			return time.Time{}, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO notification_outbox(id,challenge_id,event_type,encrypted_payload,max_attempts,next_attempt_at,created_at,updated_at,expires_at) VALUES($1,$2,'send_verification_code',$3,$4,$5,$5,$5,$6)`, outbox, id, payload, domain.NotificationMaxAttempts, now, expires); err != nil {
			return time.Time{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return time.Time{}, err
	}
	return expires, nil
}

func (r *PostgresAuthAccountReader) CompleteFactorEnrollment(ctx context.Context, s interfaces.AuthSession, id uuid.UUID, code string, verify func(string, time.Time) (int64, []string, error)) error {
	if r.verificationCrypto == nil || verify == nil {
		return errors.New("enrollment unavailable")
	}
	tx, err := r.primary.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Lock User before the enrollment row, as in issuance.
	if _, err := lockPasswordAccount(ctx, tx, s.UserID); err != nil {
		return err
	}
	var expectedContact string
	var version int64
	var sid, method, previous string
	var encrypted []byte
	var expires, now time.Time
	var consumed bool
	var attempts int
	err = tx.QueryRowContext(ctx, `SELECT auth_version,session_id,method,encrypted_secret,expires_at,clock_timestamp(),consumed,attempts,previous_method FROM auth_factor_enrollments WHERE id=$1 AND user_id=$2 FOR UPDATE`, id, s.UserID).Scan(&version, &sid, &method, &encrypted, &expires, &now, &consumed, &attempts, &previous)
	if errors.Is(err, sql.ErrNoRows) {
		return interfaces.ErrSecondFactorRejected
	}
	if err != nil {
		return err
	}
	if consumed || version != s.AuthVersion || sid != s.ID || !now.Before(expires) || !now.Before(s.ExpiresAt) {
		return interfaces.ErrSecondFactorRejected
	}
	expectedContact, err = lockFactorEnrollment(ctx, tx, s, method, previous)
	if err != nil {
		return err
	}
	var failures int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(sum(attempts),0) FROM auth_factor_enrollments WHERE user_id=$1 AND last_failed_at >= $2`, s.UserID, now.Add(-15*time.Minute)).Scan(&failures); err != nil {
		return err
	}
	if attempts >= 5 || failures >= 10 {
		return interfaces.ErrSecondFactorLimit
	}
	var valid bool
	var secret string
	var step int64
	var hashes []string
	switch method {
	case "email", "sms":

		var mac []byte
		var contact, status string
		var n int
		var otpExpires time.Time
		err := tx.QueryRowContext(ctx, `SELECT code_mac,contact,status,attempt_count,expires_at FROM verification_challenges WHERE id=$1 AND user_id=$2 AND channel=$3 AND purpose=$4 FOR UPDATE`, id, s.UserID, method, contactEnrollmentPurpose(method)).Scan(&mac, &contact, &status, &n, &otpExpires)
		if errors.Is(err, sql.ErrNoRows) {
			return interfaces.ErrSecondFactorRejected
		}
		if err != nil {
			return err
		}
		if contact != expectedContact || status != "active" || n != attempts || !now.Before(otpExpires) {
			return interfaces.ErrSecondFactorRejected
		}
		binding := security.OTPBinding{ChallengeID: id, UserID: s.UserID, Channel: method, Contact: expectedContact, Purpose: contactEnrollmentPurpose(method)}
		valid = r.verificationCrypto.VerifyOTP(binding, code, mac)
	case "totp":
		secret, err = r.verificationCrypto.DecryptEnrollmentSecret(id, s.UserID, encrypted)
		if err != nil {
			return err
		}
		step, hashes, err = verify(secret, now)
		if err != nil {
			return err
		}
		valid = step >= 0 && len(hashes) == 10
	default:
		return interfaces.ErrSecondFactorRejected
	}
	if !valid {
		locked := attempts+1 >= 5 || failures+1 >= 10
		if _, err := tx.ExecContext(ctx, `UPDATE auth_factor_enrollments SET attempts=attempts+1,last_failed_at=clock_timestamp(),consumed=$2,encrypted_secret=CASE WHEN $2 THEN NULL ELSE encrypted_secret END WHERE id=$1`, id, locked); err != nil {
			return err
		}
		if method == "email" || method == "sms" {
			if _, err := tx.ExecContext(ctx, `UPDATE verification_challenges SET attempt_count=attempt_count+1,status=CASE WHEN $2 THEN 'locked' ELSE status END WHERE id=$1`, id, locked); err != nil {
				return err
			}
			if locked {
				if err := cancelContactFactorDelivery(ctx, tx, id); err != nil {
					return err
				}
			}
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		if locked {
			return interfaces.ErrSecondFactorLimit
		}
		return interfaces.ErrSecondFactorRejected
	}
	// Recheck the deadline after bcrypt generation, before mutating account state.
	if err := tx.QueryRowContext(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
		return err
	}
	if !now.Before(expires) || !now.Before(s.ExpiresAt) {
		return interfaces.ErrSecondFactorRejected
	}
	if previous != "none" && !(previous == "totp" && method == "totp") {
		if err := removeFactor(ctx, tx, s.UserID, previous); err != nil {
			return err
		}
	}
	if method == "email" || method == "sms" {
		if _, err := tx.ExecContext(ctx, `UPDATE verification_challenges SET status='consumed',consumed_at=clock_timestamp() WHERE id=$1`, id); err != nil {
			return err
		}
		if err := cancelContactFactorDelivery(ctx, tx, id); err != nil {
			return err
		}
		if method == "sms" {
			if _, err := tx.ExecContext(ctx, `INSERT INTO auth_sms_second_factor(user_id) VALUES($1)`, s.UserID); err != nil {
				return err
			}
		} else if _, err := tx.ExecContext(ctx, `INSERT INTO auth_email_second_factor(user_id) VALUES($1)`, s.UserID); err != nil {
			return err
		}
	} else {
		encryptedSecret, err := r.totpKeys.Encrypt(s.UserID, secret)
		if err != nil {
			return err
		}
		data, err := json.Marshal(hashes)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE "User" SET two_factor_enabled=true,two_factor_secret=$2,last_totp_step=$3,backup_codes=ARRAY(SELECT jsonb_array_elements_text($4::jsonb)) WHERE id=$1`, s.UserID, encryptedSecret, step, string(data)); err != nil {
			return err
		}
	}
	// The legacy secret-change trigger may reset the step for a TOTP-to-TOTP replacement.
	if method == "totp" {
		if _, err := tx.ExecContext(ctx, `UPDATE "User" SET last_totp_step=$2 WHERE id=$1`, s.UserID, step); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE auth_factor_enrollments SET consumed=true,encrypted_secret=NULL WHERE id=$1`, id); err != nil {
		return err
	}
	return tx.Commit()
}

func contactEnrollmentPurpose(method string) string {
	if method == "sms" {
		return string(domain.VerificationPurposeSMSEnrollment)
	}
	return string(domain.VerificationPurposeEmailEnrollment)
}
