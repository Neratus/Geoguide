package user_repo

import (
	"context"
	"errors"
	"time"

	"github.com/Neratus/geoguide/internal/domain"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

var _ interfaces.ContactChangeTx = (*postgresVerificationTx)(nil)

func (r *postgresVerificationTx) LockContactAccount(ctx context.Context, s interfaces.AuthSession) (*interfaces.ContactChangeAccount, error) {
	var a interfaces.ContactChangeAccount
	err := r.db.QueryRow(ctx, `SELECT email,COALESCE(phone,''),COALESCE(phone_verified,false),role, CASE WHEN COALESCE(two_factor_enabled,false) THEN 'totp' WHEN EXISTS(SELECT 1 FROM auth_sms_second_factor f WHERE f.user_id="User".id) THEN 'sms' WHEN EXISTS(SELECT 1 FROM auth_email_second_factor f WHERE f.user_id="User".id) THEN 'email' ELSE 'none' END FROM "User" WHERE id=$1 AND auth_version=$2 AND role=$3 AND COALESCE(email_verified,false) AND NOT COALESCE(is_blocked,false) AND clock_timestamp()<$4 AND (role='USER' OR (role IN ('MODERATOR','ANALYST') AND COALESCE(two_factor_enabled,false))) FOR UPDATE`, verificationUUID(s.UserID), s.AuthVersion, s.Role, s.ExpiresAt).Scan(&a.Email, &a.Phone, &a.PhoneVerified, &a.Role, &a.Method)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, interfaces.ErrAuthSessionMissing
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}
func (r *postgresVerificationTx) ApplyContactIntent(ctx context.Context, s interfaces.AuthSession, id uuid.UUID, target, contact, method string) error {
	tag, err := r.db.Exec(ctx, `UPDATE auth_second_factor_challenges SET management_applied=true WHERE id=$1 AND user_id=$2 AND auth_version=$3 AND session_id=$4 AND purpose='factor_management' AND management_target=$5 AND management_contact=$6 AND method=$7 AND consumed AND management_verified_at IS NOT NULL AND NOT management_applied AND expires_at>clock_timestamp()`, verificationUUID(id), verificationUUID(s.UserID), s.AuthVersion, s.ID, target, contact, method)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return interfaces.ErrSecondFactorRejected
	}
	return nil
}
func (r *postgresVerificationTx) LatestContactChallenge(ctx context.Context, id domain.UserID, purpose domain.VerificationPurpose) (*domain.VerificationChallenge, error) {
	var c pgtype.UUID
	err := r.db.QueryRow(ctx, `SELECT id FROM verification_challenges WHERE user_id=$1 AND purpose=$2 ORDER BY created_at DESC,id DESC LIMIT 1`, verificationUUID(uuid.UUID(id)), string(purpose)).Scan(&c)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return r.GetChallenge(ctx, uuid.UUID(c.Bytes))
}
func (r *postgresVerificationTx) ContactStats(ctx context.Context, id domain.UserID, since, cooldown time.Time) (interfaces.VerificationStats, error) {
	var stats interfaces.VerificationStats
	err := r.db.QueryRow(ctx, `SELECT COUNT(*),COALESCE(SUM(attempt_count),0),COALESCE(BOOL_OR(created_at>$3),false) FROM verification_challenges WHERE user_id=$1 AND purpose IN ('email_contact_change','sms_contact_change') AND created_at >= $2`, verificationUUID(uuid.UUID(id)), since, cooldown).Scan(&stats.Issued, &stats.Attempts, &stats.CoolingDown)
	return stats, err
}
func (r *postgresVerificationTx) BindContactChallenge(ctx context.Context, id uuid.UUID, s interfaces.AuthSession) error {
	tag, err := r.db.Exec(ctx, `UPDATE verification_challenges SET contact_auth_version=$2,contact_session_id=$3 WHERE id=$1 AND user_id=$4 AND purpose IN ('email_contact_change','sms_contact_change') AND contact_auth_version IS NULL`, verificationUUID(id), s.AuthVersion, s.ID, verificationUUID(s.UserID))
	return requireOneVerificationRow(tag.RowsAffected(), err)
}
func (r *postgresVerificationTx) CheckContactBinding(ctx context.Context, id uuid.UUID, s interfaces.AuthSession) (bool, error) {
	var ok bool
	err := r.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM verification_challenges WHERE id=$1 AND user_id=$2 AND contact_auth_version=$3 AND contact_session_id=$4 AND purpose IN ('email_contact_change','sms_contact_change'))`, verificationUUID(id), verificationUUID(s.UserID), s.AuthVersion, s.ID).Scan(&ok)
	return ok, err
}
func (r *postgresVerificationTx) SetVerifiedContact(ctx context.Context, s interfaces.AuthSession, kind, contact, method string) error {
	// User lock held, proof consumed. SMS guard remains intact: remove and restore
	// the factor within this transaction; other transactions never see a downgrade.
	id := verificationUUID(s.UserID)
	var enrolledAt time.Time
	if kind == "phone" && method == "sms" {
		if err := r.db.QueryRow(ctx, `DELETE FROM auth_sms_second_factor WHERE user_id=$1 RETURNING enabled_at`, id).Scan(&enrolledAt); err != nil {
			return err
		}
	}
	query := `UPDATE "User" SET email=$2,email_verified=true,auth_version=auth_version+1 WHERE id=$1`
	if kind == "phone" {
		query = `UPDATE "User" SET phone=$2,phone_verified=true,auth_version=auth_version+1 WHERE id=$1`
	} else if kind != "email" {
		return interfaces.ErrSecondFactorRejected
	}
	tag, err := r.db.Exec(ctx, query, id, contact)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return domain.ErrUserConflict
	}
	if err := requireOneVerificationRow(tag.RowsAffected(), err); err != nil {
		return err
	}
	if kind == "phone" && method == "sms" {
		if _, err := r.db.Exec(ctx, `INSERT INTO auth_sms_second_factor(user_id,enabled_at) VALUES($1,$2)`, id, enrolledAt); err != nil {
			return err
		}
	}
	// New version invalidates all other bound proofs; proactively cancel contact deliveries.
	_, err = r.db.Exec(ctx, `WITH superseded AS (UPDATE verification_challenges SET status='superseded' WHERE user_id=$1 AND purpose IN ('email_contact_change','sms_contact_change') AND status='active' RETURNING id) UPDATE notification_outbox SET status='cancelled',encrypted_payload=NULL,lease_token=NULL,lease_until=NULL,updated_at=clock_timestamp(),last_error_code='challenge_inactive' WHERE challenge_id IN (SELECT id FROM superseded) AND status IN ('pending','processing')`, id)
	return err
}
