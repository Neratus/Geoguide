package user_repo

import (
	"context"
	"database/sql"
	"errors"

	"github.com/Neratus/geoguide/internal/pkg/security"
	"github.com/google/uuid"
)

// ConfigureTOTPKeys must run before serving requests. No hot mutation of keys.
func (r *PostgresAuthAccountReader) ConfigureTOTPKeys(keys *security.TOTPKeyring) { r.totpKeys = keys }
func (r *PostgresUserRepo) ConfigureTOTPKeys(keys *security.TOTPKeyring)          { r.totpKeys = keys }

// CheckTOTPSecrets refuses startup with legacy, corrupt or inaccessible secrets.
// A full streaming check is appropriate for the current small deployment.
func CheckTOTPSecrets(ctx context.Context, db *sql.DB, keys *security.TOTPKeyring) error {
	if db == nil || keys == nil {
		return security.ErrTOTPSecret
	}
	var guard bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='"User"'::regclass AND conname='user_totp_secret_envelope_check' AND contype='c')`).Scan(&guard); err != nil || !guard {
		return errors.New("TOTP storage migration is required")
	}
	rows, err := db.QueryContext(ctx, `SELECT id, COALESCE(two_factor_secret,'') FROM "User" WHERE two_factor_secret IS NOT NULL OR COALESCE(two_factor_enabled,false)`)
	if err != nil {
		return errors.New("cannot check TOTP storage")
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var stored string
		if err := rows.Scan(&id, &stored); err != nil {
			return errors.New("cannot read TOTP storage")
		}
		if _, err := keys.Decrypt(id, stored); err != nil {
			return errors.New("TOTP storage requires maintenance or a valid keyring")
		}
	}
	if rows.Err() != nil {
		return errors.New("cannot check TOTP storage")
	}
	return nil
}

// RekeyTOTPSecrets runs only in an explicitly stopped deployment. The table lock
// protects the conversion from concurrent writers; errors roll back the entire
// transaction. Existing triggers revoke sessions; restore the replay counter
// because re-encryption is not an actual authenticator replacement.
func RekeyTOTPSecrets(ctx context.Context, db *sql.DB, keys *security.TOTPKeyring) (int, error) {
	if db == nil || keys == nil {
		return 0, security.ErrTOTPSecret
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, errors.New("cannot begin TOTP maintenance")
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `LOCK TABLE "User" IN ACCESS EXCLUSIVE MODE`); err != nil {
		return 0, errors.New("cannot lock TOTP storage")
	}
	rows, err := tx.QueryContext(ctx, `SELECT id, COALESCE(two_factor_secret,''), last_totp_step FROM "User" WHERE two_factor_secret IS NOT NULL OR COALESCE(two_factor_enabled,false)`)
	if err != nil {
		return 0, errors.New("cannot read TOTP storage")
	}
	type update struct {
		id       uuid.UUID
		envelope string
		step     int64
	}
	var updates []update
	for rows.Next() {
		var item update
		var stored string
		if err := rows.Scan(&item.id, &stored, &item.step); err != nil {
			rows.Close()
			return 0, errors.New("cannot read TOTP storage")
		}
		item.envelope, err = keys.Rekey(item.id, stored)
		if err != nil {
			rows.Close()
			return 0, errors.New("TOTP conversion rejected; inspect legacy data or keyring securely")
		}
		if item.envelope != stored {
			updates = append(updates, item)
		}
	}
	rows.Close()
	if rows.Err() != nil {
		return 0, errors.New("cannot read TOTP storage")
	}
	for _, item := range updates {
		if _, err := tx.ExecContext(ctx, `UPDATE "User" SET two_factor_secret=$2 WHERE id=$1`, item.id, item.envelope); err != nil {
			return 0, errors.New("cannot update TOTP storage")
		}
		if _, err := tx.ExecContext(ctx, `UPDATE "User" SET last_totp_step=$2 WHERE id=$1`, item.id, item.step); err != nil {
			return 0, errors.New("cannot preserve TOTP replay state")
		}
	}
	if _, err := tx.ExecContext(ctx, `ALTER TABLE "User" VALIDATE CONSTRAINT user_totp_secret_envelope_check`); err != nil {
		return 0, errors.New("cannot validate encrypted TOTP storage")
	}
	if err := tx.Commit(); err != nil {
		return 0, errors.New("TOTP maintenance commit failed; verify before retrying")
	}
	return len(updates), nil
}
