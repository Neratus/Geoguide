package user_repo

import (
	"context"
	"encoding/json"
	"time"

	"github.com/Neratus/geoguide/internal/domain/interfaces"
	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
)

// RegenerateBackupCodes does not change the authenticator or reset its replay counter.
func (r *PostgresAuthAccountReader) RegenerateBackupCodes(ctx context.Context, s interfaces.AuthSession, managementID uuid.UUID, hashes []string) error {
	if len(hashes) != 10 {
		return interfaces.ErrSecondFactorRejected
	}
	data, err := json.Marshal(hashes)
	if err != nil {
		return err
	}
	tx, err := r.primary.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	state, err := lockPasswordAccount(ctx, tx, s.UserID)
	if err != nil {
		return err
	}
	if state.Role != s.Role || state.AuthVersion != s.AuthVersion || !state.AllowsFactorTransition("backup_codes") {
		return interfaces.ErrFactorEnrollmentIneligible
	}
	var live bool
	if err := tx.QueryRowContext(ctx, `SELECT clock_timestamp()<$1`, s.ExpiresAt).Scan(&live); err != nil {
		return err
	}
	if !live {
		return interfaces.ErrSecondFactorRejected
	}
	if err := applyManagementAuthorization(ctx, tx, s, managementID, "totp", "backup_codes"); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE "User" SET backup_codes=ARRAY(SELECT jsonb_array_elements_text($2::jsonb)),auth_version=auth_version+1 WHERE id=$1`, s.UserID, string(data)); err != nil {
		return err
	}
	return tx.Commit()
}

// RecoverTOTP is exclusively called by the trusted local recovery workflow after
// password verification. The still-unused backup code is verified under the User
// lock, and the entire old set is replaced atomically with the authenticator.
func (r *PostgresAuthAccountReader) RecoverTOTP(ctx context.Context, id uuid.UUID, version int64, backup, secret string, step int64, expires time.Time, hashes []string) error {
	if id == uuid.Nil || version <= 0 || secret == "" || step < 0 || len(backup) != 8 || len(hashes) != 10 {
		return interfaces.ErrSecondFactorRejected
	}
	data, err := json.Marshal(hashes)
	if err != nil {
		return err
	}
	tx, err := r.primary.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	state, err := lockPasswordAccount(ctx, tx, id)
	if err != nil {
		return err
	}
	if state.AuthVersion != version || !state.AllowsFactorTransition("backup_codes") || state.EmailSecondFactorEnabled || state.SMSSecondFactorEnabled {
		return interfaces.ErrFactorEnrollmentIneligible
	}
	var raw []byte
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(array_to_json(backup_codes),'[]'::json) FROM "User" WHERE id=$1`, id).Scan(&raw); err != nil {
		return err
	}
	var previous []string
	if err := json.Unmarshal(raw, &previous); err != nil {
		return err
	}
	valid := false
	for _, hash := range previous {
		if bcrypt.CompareHashAndPassword([]byte(hash), []byte(backup)) == nil {
			valid = true
		}
	}
	if !valid {
		return interfaces.ErrSecondFactorRejected
	}
	encrypted, err := r.totpKeys.Encrypt(id, secret)
	if err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `UPDATE "User" SET two_factor_secret=$2,backup_codes=ARRAY(SELECT jsonb_array_elements_text($3::jsonb)),auth_version=auth_version+1
 WHERE id=$1 AND clock_timestamp()<$4 AND $5 BETWEEN floor(extract(epoch from clock_timestamp())/30)::bigint-1 AND floor(extract(epoch from clock_timestamp())/30)::bigint+1`, id, encrypted, string(data), expires, step)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return interfaces.ErrSecondFactorRejected
	}
	// Secret-change trigger resets last_totp_step; persist the just-used new step.
	if _, err := tx.ExecContext(ctx, `UPDATE "User" SET last_totp_step=$2 WHERE id=$1`, id, step); err != nil {
		return err
	}
	return tx.Commit()
}
