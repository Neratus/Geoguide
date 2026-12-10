package user_repo

import (
	"context"
	"database/sql"

	"github.com/Neratus/geoguide/internal/domain/interfaces"
	"github.com/google/uuid"
)

func removeFactor(ctx context.Context, tx *sql.Tx, uid uuid.UUID, method string) error {
	var query string
	switch method {
	case "email":
		query = `DELETE FROM auth_email_second_factor WHERE user_id=$1`
	case "sms":
		query = `DELETE FROM auth_sms_second_factor WHERE user_id=$1`
	case "totp":
		query = `UPDATE "User" SET two_factor_enabled=false,two_factor_secret=NULL,last_totp_step=-1,backup_codes=NULL WHERE id=$1 AND role='USER' AND two_factor_enabled`
	default:
		return interfaces.ErrFactorEnrollmentIneligible
	}
	result, err := tx.ExecContext(ctx, query, uid)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return interfaces.ErrFactorEnrollmentIneligible
	}
	return nil
}

// Called only after the management-scoped current factor was consumed. The original
// session version is rechecked under the account lock; a concurrent change fails closed.
func (r *PostgresAuthAccountReader) DisableFactor(ctx context.Context, s interfaces.AuthSession, managementID uuid.UUID, previous string) error {
	tx, err := r.primary.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	state, err := lockPasswordAccount(ctx, tx, s.UserID)
	if err != nil {
		return err
	}
	if state.Role != s.Role || state.AuthVersion != s.AuthVersion || state.FactorMethod() != previous || previous == "none" || !state.AllowsFactorTransition("none") {
		return interfaces.ErrFactorEnrollmentIneligible
	}
	var live bool
	if err := tx.QueryRowContext(ctx, `SELECT clock_timestamp()<$1`, s.ExpiresAt).Scan(&live); err != nil {
		return err
	}
	if !live {
		return interfaces.ErrFactorEnrollmentIneligible
	}
	if err := applyManagementAuthorization(ctx, tx, s, managementID, previous, "none"); err != nil {
		return err
	}
	if err := removeFactor(ctx, tx, s.UserID, previous); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE auth_factor_enrollments SET consumed=true,encrypted_secret=NULL WHERE user_id=$1 AND NOT consumed`, s.UserID); err != nil {
		return err
	}
	return tx.Commit()
}

// The User row is already locked. A superseded or merely consumed challenge is
// not proof of verification. Applying the verified authorization is transactional.
func applyManagementAuthorization(ctx context.Context, tx *sql.Tx, s interfaces.AuthSession, id uuid.UUID, previous, target string) error {
	if id == uuid.Nil {
		return interfaces.ErrSecondFactorRejected
	}
	result, err := tx.ExecContext(ctx, `UPDATE auth_second_factor_challenges SET management_applied=true
 WHERE id=$1 AND user_id=$2 AND auth_version=$3 AND session_id=$4 AND method=$5 AND management_target=$6
 AND purpose='factor_management' AND consumed AND management_verified_at IS NOT NULL AND NOT management_applied AND expires_at>clock_timestamp()`, id, s.UserID, s.AuthVersion, s.ID, previous, target)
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
	return nil
}
