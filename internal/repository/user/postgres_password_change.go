package user_repo

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/Neratus/geoguide/internal/domain/interfaces"
	"github.com/google/uuid"
)

var _ interfaces.PasswordChangeRepository = (*PostgresAuthAccountReader)(nil)

func lockPasswordAccount(ctx context.Context, tx *sql.Tx, id uuid.UUID) (interfaces.AuthAccountState, error) {
	state := interfaces.AuthAccountState{UserID: id}
	var changed sql.NullTime
	err := tx.QueryRowContext(ctx, `SELECT role,auth_version,password_hash,password_changed_at,
        COALESCE(email_verified,false),COALESCE(is_blocked,false),COALESCE(two_factor_enabled,false),
        EXISTS (SELECT 1 FROM auth_email_second_factor e WHERE e.user_id="User".id),
        EXISTS (SELECT 1 FROM auth_sms_second_factor f WHERE f.user_id="User".id), COALESCE(phone_verified,false)
        FROM "User" WHERE id=$1 FOR UPDATE`, id).Scan(&state.Role, &state.AuthVersion, &state.PasswordHash, &changed, &state.EmailVerified, &state.Blocked, &state.TwoFactorEnabled, &state.EmailSecondFactorEnabled, &state.SMSSecondFactorEnabled, &state.PhoneVerified)
	if errors.Is(err, sql.ErrNoRows) {
		return interfaces.AuthAccountState{}, interfaces.ErrPasswordChangeProof
	}
	if err != nil {
		return interfaces.AuthAccountState{}, err
	}
	if changed.Valid {
		state.PasswordChangedAt = changed.Time.UTC()
	}
	return state, nil
}

func (r *PostgresAuthAccountReader) CreatePasswordChange(ctx context.Context, digest [32]byte, b interfaces.PasswordChangeBinding, validate func(interfaces.AuthAccountState, time.Time) error) (time.Time, error) {
	tx, err := r.primary.BeginTx(ctx, nil)
	if err != nil {
		return time.Time{}, err
	}
	defer tx.Rollback()
	state, err := lockPasswordAccount(ctx, tx, b.UserID)
	if err != nil {
		return time.Time{}, err
	}
	if state.AuthVersion != b.AuthVersion || !state.EmailVerified || state.Blocked {
		return time.Time{}, interfaces.ErrPasswordChangeProof
	}
	var now time.Time
	if err := tx.QueryRowContext(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
		return time.Time{}, err
	}
	if err := validate(state, now); err != nil {
		return time.Time{}, err
	}
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM auth_password_change_proofs WHERE user_id=$1 AND created_at >= $2`, b.UserID, now.Add(-15*time.Minute)).Scan(&count); err != nil {
		return time.Time{}, err
	}
	if count >= 5 {
		return time.Time{}, interfaces.ErrPasswordChangeLimit
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM auth_password_change_proofs WHERE user_id=$1 AND expires_at <= $2`, b.UserID, now.Add(-15*time.Minute)); err != nil {
		return time.Time{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE auth_password_change_proofs SET consumed=true WHERE user_id=$1 AND intent=$2 AND NOT consumed`, b.UserID, b.Intent); err != nil {
		return time.Time{}, err
	}
	expires := now.Add(5 * time.Minute)
	if _, err := tx.ExecContext(ctx, `INSERT INTO auth_password_change_proofs(digest,user_id,auth_version,intent,session_id,created_at,expires_at) VALUES($1,$2,$3,$4,NULLIF($5,''),$6,$7)`, digest[:], b.UserID, b.AuthVersion, b.Intent, b.SessionID, now, expires); err != nil {
		return time.Time{}, err
	}
	if err := tx.Commit(); err != nil {
		return time.Time{}, err
	}
	return expires, nil
}

func (r *PostgresAuthAccountReader) CompletePasswordChange(ctx context.Context, digest [32]byte, session *interfaces.AuthSession, replace func(interfaces.AuthAccountState, interfaces.PasswordChangeIntent, time.Time) (string, error)) error {
	tx, err := r.primary.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var id uuid.UUID
	err = tx.QueryRowContext(ctx, `SELECT user_id FROM auth_password_change_proofs WHERE digest=$1`, digest[:]).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return interfaces.ErrPasswordChangeProof
	}
	if err != nil {
		return err
	}
	state, err := lockPasswordAccount(ctx, tx, id)
	if err != nil {
		return err
	}
	var version int64
	var intent interfaces.PasswordChangeIntent
	var sid sql.NullString
	var consumed bool
	var expires, now time.Time
	err = tx.QueryRowContext(ctx, `SELECT auth_version,intent,session_id,consumed,expires_at,clock_timestamp() FROM auth_password_change_proofs WHERE digest=$1 AND user_id=$2 FOR UPDATE`, digest[:], id).Scan(&version, &intent, &sid, &consumed, &expires, &now)
	if errors.Is(err, sql.ErrNoRows) {
		return interfaces.ErrPasswordChangeProof
	}
	if err != nil {
		return err
	}
	if consumed || !now.Before(expires) || state.AuthVersion != version || !state.EmailVerified || state.Blocked {
		return interfaces.ErrPasswordChangeProof
	}
	switch intent {
	case interfaces.PasswordChangeDue:
		if sid.Valid || session != nil {
			return interfaces.ErrPasswordChangeProof
		}
	case interfaces.PasswordChangeVoluntary:
		if !sid.Valid || session == nil || sid.String != session.ID || id != session.UserID || version != session.AuthVersion || !now.Before(session.ExpiresAt) {
			return interfaces.ErrPasswordChangeProof
		}
	default:
		return interfaces.ErrPasswordChangeProof
	}
	hash, err := replace(state, intent, now)
	if err != nil {
		return err
	}
	// Recheck expiry after bcrypt. A rollback leaves both the proof and password unchanged.
	result, err := tx.ExecContext(ctx, `UPDATE auth_password_change_proofs SET consumed=true WHERE digest=$1 AND NOT consumed AND expires_at>clock_timestamp()`, digest[:])
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return interfaces.ErrPasswordChangeProof
	}
	result, err = tx.ExecContext(ctx, `UPDATE "User" SET password_hash=$3 WHERE id=$1 AND auth_version=$2`, id, version, hash)
	if err != nil {
		return err
	}
	n, err = result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return interfaces.ErrPasswordChangeProof
	}
	return tx.Commit()
}
