package user_repo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/Neratus/geoguide/internal/domain"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
	"github.com/google/uuid"
)

var _ interfaces.SecondFactorRepository = (*PostgresAuthAccountReader)(nil)

func (r *PostgresAuthAccountReader) CreateSecondFactor(ctx context.Context, uid uuid.UUID, version int64, sessionID string) (string, error) {
	purpose := "login"
	if sessionID != "" {
		purpose = "password_change"
	}
	return r.createScopedSecondFactor(ctx, uid, version, sessionID, purpose, "", "", nil)
}

func (r *PostgresAuthAccountReader) CreateManagementFactor(ctx context.Context, session interfaces.AuthSession, target string) (string, time.Time, error) {
	var expires time.Time
	id, err := r.createScopedSecondFactor(ctx, session.UserID, session.AuthVersion, session.ID, "factor_management", target, "", &expires)
	return id, expires, err
}

var _ interfaces.ContactManagementRepository = (*PostgresAuthAccountReader)(nil)

func validContactTarget(target string) bool {
	return target == "contact_email" || target == "contact_phone"
}

func (r *PostgresAuthAccountReader) CreateContactManagementFactor(ctx context.Context, s interfaces.AuthSession, target, contact string) (string, time.Time, error) {
	if !validContactTarget(target) || contact == "" || len(contact) > 254 {
		return "", time.Time{}, interfaces.ErrSecondFactorRejected
	}
	var expires time.Time
	id, err := r.createScopedSecondFactor(ctx, s.UserID, s.AuthVersion, s.ID, "factor_management", target, contact, &expires)
	return id, expires, err
}

func (r *PostgresAuthAccountReader) createScopedSecondFactor(ctx context.Context, uid uuid.UUID, version int64, sessionID, purpose, target, requestedContact string, expiry *time.Time) (string, error) {
	if purpose == "factor_management" && (sessionID == "" || !(validManagementTarget(target) && requestedContact == "" || validContactTarget(target) && requestedContact != "")) {
		return "", interfaces.ErrSecondFactorRejected
	}
	tx, err := r.primary.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var current int64
	var method, contact string
	err = tx.QueryRowContext(ctx, secondFactorAccountSQL, uid).Scan(&current, &method, &contact)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (current != version || method == "none")) {
		return "", interfaces.ErrSecondFactorRejected
	}
	if err != nil {
		return "", err
	}
	if purpose == "factor_management" {
		state, err := lockPasswordAccount(ctx, tx, uid)
		if err != nil {
			return "", err
		}
		allowed := state.AllowsFactorTransition(target)
		if validContactTarget(target) {
			allowed = state.EmailVerified && !state.Blocked && state.MeetsFactorPolicy() && state.FactorMethod() != "none" && (state.Role == domain.UserRoleUser || state.RequiresTOTP())
		}
		if state.AuthVersion != version || !allowed {
			return "", interfaces.ErrFactorEnrollmentIneligible
		}
	}
	var count int
	var failures int64
	var coolingDown bool
	err = tx.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE created_at >= clock_timestamp()-interval '15 minutes'), COALESCE(sum(attempts) FILTER (WHERE last_failed_at >= clock_timestamp()-interval '15 minutes'),0), COALESCE(bool_or(method IN ('email','sms') AND created_at > clock_timestamp()-$2::bigint*interval '1 millisecond'),false) FROM auth_second_factor_challenges WHERE user_id=$1 AND (created_at >= clock_timestamp()-interval '15 minutes' OR last_failed_at >= clock_timestamp()-interval '15 minutes')`, uid, r.authTiming.EmailCooldown().Milliseconds()).Scan(&count, &failures, &coolingDown)
	if err != nil {
		return "", err
	}
	if count >= 5 || failures >= 10 || ((method == "email" || method == "sms") && coolingDown) {
		return "", interfaces.ErrSecondFactorLimit
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM auth_second_factor_challenges WHERE user_id=$1 AND created_at < clock_timestamp()-interval '1 day'`, uid); err != nil {
		return "", err
	}
	if err := supersedeContactFactor(ctx, tx, uid, purpose); err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE auth_second_factor_challenges SET consumed=true WHERE user_id=$1 AND purpose=$2 AND NOT consumed`, uid, purpose); err != nil {
		return "", err
	}
	id, err := uuid.NewRandom()
	if err != nil {
		return "", err
	}
	var expires time.Time
	err = tx.QueryRowContext(ctx, `INSERT INTO auth_second_factor_challenges(id,user_id,auth_version,created_at,expires_at,purpose,session_id,method,management_target,management_contact) VALUES($1,$2,$3,clock_timestamp(),clock_timestamp()+interval '5 minutes',$4,NULLIF($5,''),$6,NULLIF($7,''),NULLIF($8,'')) RETURNING expires_at`, id, uid, version, purpose, sessionID, method, target, requestedContact).Scan(&expires)
	if err != nil {
		return "", err
	}
	if method == "sms" {
		if err := r.reserveFactorSMS(ctx, contact); err != nil {
			return "", err
		}
	}
	if method == "email" || method == "sms" {
		if err := r.issueContactFactor(ctx, tx, id, uid, contact, method, purpose); err != nil {
			return "", err
		}
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	if expiry != nil {
		*expiry = expires
	}
	return id.String(), nil
}

func (r *PostgresAuthAccountReader) CompleteSecondFactor(ctx context.Context, id uuid.UUID, session *interfaces.AuthSession, verify func(interfaces.SecondFactorProof) interfaces.SecondFactorResult) (uuid.UUID, int64, error) {
	uid, version, err := r.completeSecondFactor(ctx, id, session, "", "", verify)
	if errors.Is(err, sql.ErrNoRows) {
		err = interfaces.ErrSecondFactorRejected
	}
	return uid, version, err
}

func (r *PostgresAuthAccountReader) CompleteManagementFactor(ctx context.Context, id uuid.UUID, session interfaces.AuthSession, target string, verify func(interfaces.SecondFactorProof) interfaces.SecondFactorResult) (uuid.UUID, int64, error) {
	if !validManagementTarget(target) {
		return uuid.Nil, 0, interfaces.ErrSecondFactorRejected
	}
	uid, version, err := r.completeSecondFactor(ctx, id, &session, target, "", verify)
	if errors.Is(err, sql.ErrNoRows) {
		err = interfaces.ErrSecondFactorRejected
	}
	return uid, version, err
}

func validManagementTarget(target string) bool {
	return target == "none" || target == "email" || target == "sms" || target == "totp" || target == "backup_codes"
}

func (r *PostgresAuthAccountReader) CompleteContactManagementFactor(ctx context.Context, id uuid.UUID, s interfaces.AuthSession, target, contact string, verify func(interfaces.SecondFactorProof) interfaces.SecondFactorResult) (uuid.UUID, int64, error) {
	if !validContactTarget(target) || contact == "" {
		return uuid.Nil, 0, interfaces.ErrSecondFactorRejected
	}
	uid, version, err := r.completeSecondFactor(ctx, id, &s, target, contact, verify)
	if errors.Is(err, sql.ErrNoRows) {
		err = interfaces.ErrSecondFactorRejected
	}
	return uid, version, err
}

func (r *PostgresAuthAccountReader) completeSecondFactor(ctx context.Context, id uuid.UUID, session *interfaces.AuthSession, target, requestedContact string, verify func(interfaces.SecondFactorProof) interfaces.SecondFactorResult) (uuid.UUID, int64, error) {
	tx, err := r.primary.BeginTx(ctx, nil)
	if err != nil {
		return uuid.Nil, 0, err
	}
	defer tx.Rollback()
	var uid uuid.UUID
	if err := tx.QueryRowContext(ctx, `SELECT user_id FROM auth_second_factor_challenges WHERE id=$1`, id).Scan(&uid); err != nil {
		return uuid.Nil, 0, err
	}
	var version, lastStep int64
	var secret, currentMethod, contact string
	var backupJSON []byte
	err = tx.QueryRowContext(ctx, secondFactorAccountSQL, uid).Scan(&version, &currentMethod, &contact)
	if err != nil {
		return uuid.Nil, 0, err
	}
	if currentMethod == "none" {
		return uuid.Nil, 0, interfaces.ErrSecondFactorRejected
	}

	var expected int64
	var attempts int
	var consumed bool
	var purpose, method string
	var sid, managementTarget, managementContact sql.NullString
	var expires, now time.Time
	err = tx.QueryRowContext(ctx, `SELECT auth_version, attempts, consumed, expires_at, clock_timestamp(), purpose, session_id, method, management_target, management_contact FROM auth_second_factor_challenges WHERE id=$1 AND user_id=$2 FOR UPDATE`, id, uid).Scan(&expected, &attempts, &consumed, &expires, &now, &purpose, &sid, &method, &managementTarget, &managementContact)
	if err != nil {
		return uuid.Nil, 0, err
	}
	if consumed || expected != version || method != currentMethod || !now.Before(expires) || (validContactTarget(target) && (!managementContact.Valid || managementContact.String != requestedContact)) || (!validContactTarget(target) && managementContact.Valid) {
		return uuid.Nil, 0, interfaces.ErrSecondFactorRejected
	}
	if session == nil {
		if purpose != "login" || sid.Valid {
			return uuid.Nil, 0, interfaces.ErrSecondFactorRejected
		}
	} else if (target == "" && purpose != "password_change") || (target != "" && (purpose != "factor_management" || !managementTarget.Valid || managementTarget.String != target)) || !sid.Valid || sid.String != session.ID || uid != session.UserID || version != session.AuthVersion || !now.Before(session.ExpiresAt) {
		return uuid.Nil, 0, interfaces.ErrSecondFactorRejected
	}
	if attempts >= 5 {
		return uuid.Nil, 0, interfaces.ErrSecondFactorLimit
	}
	var total int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(sum(attempts),0) FROM auth_second_factor_challenges WHERE user_id=$1 AND last_failed_at >= clock_timestamp()-interval '15 minutes'`, uid).Scan(&total); err != nil {
		return uuid.Nil, 0, err
	}
	if total >= 10 {
		return uuid.Nil, 0, interfaces.ErrSecondFactorLimit
	}
	if method == "email" || method == "sms" {
		return r.completeContactFactor(ctx, tx, id, uid, version, contact, method, purpose, attempts, total, verify)
	}
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(two_factor_secret,''), COALESCE(array_to_json(backup_codes),'[]'::json), last_totp_step FROM "User" WHERE id=$1`, uid).Scan(&secret, &backupJSON, &lastStep); err != nil {
		return uuid.Nil, 0, err
	}
	secret, err = r.totpKeys.Decrypt(uid, secret)
	if err != nil {
		return uuid.Nil, 0, err
	}
	var backups []string
	if err := json.Unmarshal(backupJSON, &backups); err != nil {
		return uuid.Nil, 0, err
	}
	if target != "" {
		backups = nil
	}
	result := verify(interfaces.SecondFactorProof{Secret: secret, BackupCodes: backups, LastTOTPStep: lastStep, Now: now})
	if !result.Valid {
		if _, err := tx.ExecContext(ctx, `UPDATE auth_second_factor_challenges SET attempts=attempts+1,last_failed_at=clock_timestamp() WHERE id=$1`, id); err != nil {
			return uuid.Nil, 0, err
		}
		if err := tx.Commit(); err != nil {
			return uuid.Nil, 0, err
		}
		if attempts+1 >= 5 || total+1 >= 10 {
			return uuid.Nil, 0, interfaces.ErrSecondFactorLimit
		}
		return uuid.Nil, 0, interfaces.ErrSecondFactorRejected
	}
	if result.BackupIndex >= 0 && result.BackupIndex < len(backups) && result.TOTPStep == -1 {
		backups = append(backups[:result.BackupIndex], backups[result.BackupIndex+1:]...)
		data, err := json.Marshal(backups)
		if err != nil {
			return uuid.Nil, 0, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE "User" SET backup_codes=ARRAY(SELECT jsonb_array_elements_text($2::jsonb)) WHERE id=$1`, uid, string(data)); err != nil {
			return uuid.Nil, 0, err
		}
	} else if result.BackupIndex == -1 && result.TOTPStep > lastStep {
		if _, err := tx.ExecContext(ctx, `UPDATE "User" SET last_totp_step=$2 WHERE id=$1`, uid, result.TOTPStep); err != nil {
			return uuid.Nil, 0, err
		}
	} else {
		return uuid.Nil, 0, interfaces.ErrSecondFactorRejected
	}
	if _, err := tx.ExecContext(ctx, `UPDATE auth_second_factor_challenges SET consumed=true,management_verified_at=CASE WHEN purpose='factor_management' THEN clock_timestamp() ELSE NULL END WHERE id=$1`, id); err != nil {
		return uuid.Nil, 0, err
	}
	// Read the version after any trigger-driven changes before issuing a session.
	if err := tx.QueryRowContext(ctx, `SELECT auth_version FROM "User" WHERE id=$1`, uid).Scan(&version); err != nil {
		return uuid.Nil, 0, err
	}
	if err := tx.Commit(); err != nil {
		return uuid.Nil, 0, err
	}
	return uid, version, nil
}
