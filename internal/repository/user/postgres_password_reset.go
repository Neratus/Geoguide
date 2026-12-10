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

var _ interfaces.PasswordResetTx = (*postgresVerificationTx)(nil)

func (r *postgresVerificationTx) FindResetUserID(ctx context.Context, email string) (domain.UserID, error) {
	var id pgtype.UUID
	err := r.db.QueryRow(ctx, `SELECT id FROM "User" WHERE lower(btrim(email)) = $1`, email).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.UserID(uuid.Nil), nil
	}
	return domain.UserID(uuid.UUID(id.Bytes)), err
}

func (r *postgresVerificationTx) LockResetAccount(ctx context.Context, id domain.UserID) (*interfaces.PasswordResetAccount, error) {
	account := interfaces.PasswordResetAccount{ID: id}
	err := r.db.QueryRow(ctx, `SELECT email, COALESCE(email_verified,false), COALESCE(is_blocked,false), auth_version, (role='USER' AND NOT COALESCE(two_factor_enabled,false) AND NOT COALESCE(phone_verified,false) AND NOT EXISTS (SELECT 1 FROM auth_email_second_factor e WHERE e.user_id="User".id) AND NOT EXISTS (SELECT 1 FROM auth_sms_second_factor f WHERE f.user_id="User".id)) FROM "User" WHERE id=$1 FOR UPDATE`, verificationUUID(uuid.UUID(id))).Scan(&account.Email, &account.EmailVerified, &account.IsBlocked, &account.AuthVersion, &account.CanActivate)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &account, nil
}

func (r *postgresVerificationTx) GetLatestResetChallenge(ctx context.Context, id domain.UserID) (*domain.VerificationChallenge, error) {
	var challengeID pgtype.UUID
	err := r.db.QueryRow(ctx, `SELECT id FROM verification_challenges WHERE user_id=$1 AND purpose='password_reset' ORDER BY created_at DESC,id DESC LIMIT 1`, verificationUUID(uuid.UUID(id))).Scan(&challengeID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return r.GetChallenge(ctx, uuid.UUID(challengeID.Bytes))
}

func (r *postgresVerificationTx) GetResetStats(ctx context.Context, id domain.UserID, windowSince, cooldownSince time.Time) (interfaces.VerificationStats, error) {
	var stats interfaces.VerificationStats
	err := r.db.QueryRow(ctx, `SELECT COUNT(*), COALESCE(SUM(attempt_count),0), COALESCE(BOOL_OR(created_at>$3),false)
 FROM verification_challenges WHERE user_id=$1 AND purpose='password_reset' AND created_at >= $2`, verificationUUID(uuid.UUID(id)), windowSince, cooldownSince).Scan(&stats.Issued, &stats.Attempts, &stats.CoolingDown)
	return stats, err
}

func (r *postgresVerificationTx) BindResetVersion(ctx context.Context, id uuid.UUID, version int64) error {
	tag, err := r.db.Exec(ctx, `UPDATE verification_challenges SET reset_auth_version=$2 WHERE id=$1 AND purpose='password_reset' AND reset_auth_version IS NULL`, verificationUUID(id), version)
	return requireOneVerificationRow(tag.RowsAffected(), err)
}

func (r *postgresVerificationTx) GetResetVersion(ctx context.Context, id uuid.UUID) (int64, error) {
	var version int64
	err := r.db.QueryRow(ctx, `SELECT COALESCE(reset_auth_version,0) FROM verification_challenges WHERE id=$1 AND purpose='password_reset'`, verificationUUID(id)).Scan(&version)
	return version, err
}

func (r *postgresVerificationTx) SetResetPassword(ctx context.Context, account interfaces.PasswordResetAccount, hash string) error {
	// The auth_version trigger invalidates all existing sessions and 2FA login challenges.
	tag, err := r.db.Exec(ctx, `UPDATE "User" SET password_hash=$4, email_verified=true WHERE id=$1 AND auth_version=$2 AND email=$3 AND NOT COALESCE(is_blocked,false) AND (COALESCE(email_verified,false) OR (role='USER' AND NOT COALESCE(two_factor_enabled,false) AND NOT COALESCE(phone_verified,false) AND NOT EXISTS (SELECT 1 FROM auth_email_second_factor e WHERE e.user_id="User".id) AND NOT EXISTS (SELECT 1 FROM auth_sms_second_factor f WHERE f.user_id="User".id)))`, verificationUUID(uuid.UUID(account.ID)), account.AuthVersion, account.Email, hash)
	return requireOneVerificationRow(tag.RowsAffected(), err)
}
