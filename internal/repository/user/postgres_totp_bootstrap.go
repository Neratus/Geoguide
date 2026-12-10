package user_repo

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
)

// EnrollInitialTOTP is only used by the trusted local enrollment workflow.
// A password, role, email or factor change increments auth_version and rejects stale enrollment.
func (r *PostgresAuthAccountReader) EnrollInitialTOTP(ctx context.Context, id uuid.UUID, version int64, secret string, step int64, backups []string) error {
	if id == uuid.Nil || version <= 0 || secret == "" || step < 0 || len(backups) != 10 {
		return errors.New("invalid initial TOTP enrollment")
	}
	encrypted, err := r.totpKeys.Encrypt(id, secret)
	if err != nil {
		return err
	}
	data, err := json.Marshal(backups)
	if err != nil {
		return errors.New("invalid backup codes")
	}
	result, err := r.primary.ExecContext(ctx, `UPDATE "User" SET two_factor_enabled=true, two_factor_secret=$3,
   last_totp_step=$4, backup_codes=ARRAY(SELECT jsonb_array_elements_text($5::jsonb))
   WHERE id=$1 AND auth_version=$2 AND role IN ('USER','MODERATOR','ANALYST')
     AND COALESCE(email_verified,false) AND NOT COALESCE(is_blocked,false)
     AND NOT COALESCE(two_factor_enabled,false)
     AND NOT EXISTS (SELECT 1 FROM auth_email_second_factor e WHERE e.user_id="User".id)
 AND NOT EXISTS (SELECT 1 FROM auth_sms_second_factor f WHERE f.user_id="User".id)
     AND $4 BETWEEN floor(extract(epoch from clock_timestamp())/30)::bigint-1
                AND floor(extract(epoch from clock_timestamp())/30)::bigint+1`, id, version, encrypted, step, string(data))
	if err != nil {
		return errors.New("TOTP enrollment could not be completed")
	}
	n, err := result.RowsAffected()
	if err != nil || n != 1 {
		return errors.New("TOTP enrollment rejected; sign in or restart enrollment")
	}
	return nil
}
