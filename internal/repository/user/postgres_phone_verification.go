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

var _ interfaces.PhoneVerificationTx = (*postgresVerificationTx)(nil)

func (r *postgresVerificationTx) LockPhoneAccount(ctx context.Context, id domain.UserID) (*interfaces.PhoneAccount, error) {
	var a interfaces.PhoneAccount
	err := r.db.QueryRow(ctx, `SELECT COALESCE(phone,''),COALESCE(phone_verified,false),COALESCE(email_verified,false),COALESCE(is_blocked,false),auth_version, EXISTS (SELECT 1 FROM auth_sms_second_factor f WHERE f.user_id="User".id) FROM "User" WHERE id=$1 FOR UPDATE`, verificationUUID(uuid.UUID(id))).Scan(&a.Phone, &a.Verified, &a.EmailVerified, &a.Blocked, &a.AuthVersion, &a.SMSFactorEnabled)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}
func (r *postgresVerificationTx) GetLatestPhoneChallenge(ctx context.Context, id domain.UserID) (*domain.VerificationChallenge, error) {
	var challenge pgtype.UUID
	err := r.db.QueryRow(ctx, `SELECT id FROM verification_challenges WHERE user_id=$1 AND purpose='phone_verification' ORDER BY created_at DESC,id DESC LIMIT 1`, verificationUUID(uuid.UUID(id))).Scan(&challenge)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return r.GetChallenge(ctx, uuid.UUID(challenge.Bytes))
}
func (r *postgresVerificationTx) GetPhoneStats(ctx context.Context, id domain.UserID, since, cooldown time.Time) (interfaces.VerificationStats, error) {
	var stats interfaces.VerificationStats
	err := r.db.QueryRow(ctx, `SELECT COUNT(*),COALESCE(SUM(attempt_count),0),COALESCE(BOOL_OR(created_at>$3),false) FROM verification_challenges WHERE user_id=$1 AND purpose='phone_verification' AND created_at >= $2`, verificationUUID(uuid.UUID(id)), since, cooldown).Scan(&stats.Issued, &stats.Attempts, &stats.CoolingDown)
	return stats, err
}
func (r *postgresVerificationTx) BindPhoneChallenge(ctx context.Context, id uuid.UUID, version int64, sid string) error {
	tag, err := r.db.Exec(ctx, `UPDATE verification_challenges SET phone_auth_version=$2,phone_session_id=$3 WHERE id=$1 AND purpose='phone_verification' AND phone_auth_version IS NULL`, verificationUUID(id), version, sid)
	return requireOneVerificationRow(tag.RowsAffected(), err)
}
func (r *postgresVerificationTx) GetPhoneBinding(ctx context.Context, id uuid.UUID) (int64, string, error) {
	var version int64
	var sid string
	err := r.db.QueryRow(ctx, `SELECT COALESCE(phone_auth_version,0),COALESCE(phone_session_id,'') FROM verification_challenges WHERE id=$1 AND purpose='phone_verification'`, verificationUUID(id)).Scan(&version, &sid)
	return version, sid, err
}
func (r *postgresVerificationTx) SetVerifiedPhone(ctx context.Context, id domain.UserID, version int64, phone string) error {
	tag, err := r.db.Exec(ctx, `UPDATE "User" SET phone=$3,phone_verified=true WHERE id=$1 AND auth_version=$2 AND COALESCE(email_verified,false) AND NOT COALESCE(is_blocked,false)`, verificationUUID(uuid.UUID(id)), version, phone)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "user_verified_phone_unique" {
		return domain.ErrUserConflict
	}
	return requireOneVerificationRow(tag.RowsAffected(), err)
}
