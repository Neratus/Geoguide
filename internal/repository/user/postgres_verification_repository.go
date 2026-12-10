package user_repo

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Neratus/geoguide/internal/domain"
	"github.com/Neratus/geoguide/internal/domain/interfaces"

	postgreSQL "github.com/Neratus/geoguide/internal/repository/postgres/sqlc"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

var (
	_ interfaces.VerificationRepository = (*PostgresUserRepo)(nil)
	_ interfaces.VerificationTx         = (*postgresVerificationTx)(nil)
)

type postgresVerificationTx struct {
	queries *postgreSQL.Queries
	db      pgx.Tx
}

type verificationTxBeginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

func (r *PostgresUserRepo) WithinVerificationTx(
	ctx context.Context,
	fn func(interfaces.VerificationTx) error,
) error {
	beginner, ok := r.Pool.(verificationTxBeginner)

	if !ok {
		return errors.New(
			"postgres pool does not support transactions",
		)
	}

	tx, err := beginner.Begin(ctx)
	if err != nil {
		return fmt.Errorf(
			"begin verification transaction: %w",
			err,
		)
	}

	defer func() {
		rollbackCtx, cancel := context.WithTimeout(
			context.Background(),
			5*time.Second,
		)
		defer cancel()

		_ = tx.Rollback(rollbackCtx)
	}()

	repository := &postgresVerificationTx{
		queries: r.Queries.WithTx(tx),
		db:      tx,
	}

	if err := fn(repository); err != nil {
		return err
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf(
			"commit verification transaction: %w",
			err,
		)
	}

	return nil
}

func verificationUUID(id uuid.UUID) pgtype.UUID {
	return pgtype.UUID{
		Bytes: [16]byte(id),
		Valid: id != uuid.Nil,
	}
}

func verificationTimestamp(
	value time.Time,
) pgtype.Timestamptz {
	return pgtype.Timestamptz{
		Time:  value,
		Valid: true,
	}
}

func mapVerificationChallenge(
	row postgreSQL.VerificationChallenge,
) *domain.VerificationChallenge {
	var consumedAt *time.Time

	if row.ConsumedAt.Valid {
		value := row.ConsumedAt.Time
		consumedAt = &value
	}

	return &domain.VerificationChallenge{
		ID: uuid.UUID(row.ID.Bytes),

		UserID: domain.UserID(
			uuid.UUID(row.UserID.Bytes),
		),

		Channel: domain.VerificationChannel(
			row.Channel,
		),

		Contact: row.Contact,

		Purpose: domain.VerificationPurpose(
			row.Purpose,
		),

		CodeMAC: row.CodeMac,

		AttemptCount: int(row.AttemptCount),
		MaxAttempts:  int(row.MaxAttempts),

		Status: domain.VerificationStatus(
			row.Status,
		),

		CreatedAt:  row.CreatedAt.Time,
		ExpiresAt:  row.ExpiresAt.Time,
		ConsumedAt: consumedAt,
	}
}

func requireOneVerificationRow(
	affected int64,
	err error,
) error {
	if err != nil {
		return err
	}

	if affected != 1 {
		return fmt.Errorf(
			"unexpected affected verification rows: %d",
			affected,
		)
	}

	return nil
}

func (r *postgresVerificationTx) InsertUser(
	ctx context.Context,
	user *domain.User,
) (domain.UserID, error) {
	params := toSaveUserParams(user)

	id, err := r.queries.SaveUser(
		ctx,
		params,
	)

	if err != nil {
		var pgErr *pgconn.PgError

		if errors.As(err, &pgErr) &&
			pgErr.Code == "23505" {
			return domain.UserID(uuid.Nil),
				domain.ErrUserConflict
		}

		return domain.UserID(uuid.Nil), fmt.Errorf(
			"insert registration user: %w",
			err,
		)
	}

	return domain.FromPgUUID(id), nil
}

func (r *postgresVerificationTx) LockUser(
	ctx context.Context,
	userID domain.UserID,
) (*interfaces.VerificationUser, error) {
	row, err := r.queries.LockVerificationUser(
		ctx,
		verificationUUID(uuid.UUID(userID)),
	)

	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf(
			"lock verification user: %w",
			err,
		)
	}

	return &interfaces.VerificationUser{
		Email:         row.Email,
		PasswordHash:  row.PasswordHash,
		EmailVerified: row.EmailVerified,
		IsBlocked:     row.IsBlocked,
	}, nil
}

func (r *postgresVerificationTx) InsertChallenge(
	ctx context.Context,
	challenge *domain.VerificationChallenge,
) error {
	return r.queries.InsertVerificationChallenge(
		ctx,
		postgreSQL.InsertVerificationChallengeParams{
			ID: verificationUUID(challenge.ID),

			UserID: verificationUUID(
				uuid.UUID(challenge.UserID),
			),

			Channel: string(challenge.Channel),
			Contact: challenge.Contact,
			Purpose: string(challenge.Purpose),

			CodeMac: challenge.CodeMAC,

			MaxAttempts: int32(
				challenge.MaxAttempts,
			),

			CreatedAt: verificationTimestamp(
				challenge.CreatedAt,
			),

			ExpiresAt: verificationTimestamp(
				challenge.ExpiresAt,
			),
		},
	)
}

func (r *postgresVerificationTx) GetChallenge(
	ctx context.Context,
	challengeID uuid.UUID,
) (*domain.VerificationChallenge, error) {
	row, err := r.queries.GetVerificationChallenge(
		ctx,
		verificationUUID(challengeID),
	)

	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf(
			"get verification challenge: %w",
			err,
		)
	}

	return mapVerificationChallenge(row), nil
}

func (r *postgresVerificationTx) GetLatestEmailChallenge(
	ctx context.Context,
	userID domain.UserID,
) (*domain.VerificationChallenge, error) {
	row, err := r.queries.GetLatestEmailChallenge(
		ctx,
		verificationUUID(uuid.UUID(userID)),
	)

	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf(
			"get latest email challenge: %w",
			err,
		)
	}

	return mapVerificationChallenge(row), nil
}

func (r *postgresVerificationTx) GetEmailStats(
	ctx context.Context,
	userID domain.UserID,
	windowSince time.Time,
	cooldownSince time.Time,
) (interfaces.VerificationStats, error) {
	row, err := r.queries.GetEmailVerificationStats(
		ctx,
		postgreSQL.GetEmailVerificationStatsParams{
			UserID: verificationUUID(
				uuid.UUID(userID),
			),

			WindowSince: verificationTimestamp(
				windowSince,
			),

			CooldownSince: verificationTimestamp(
				cooldownSince,
			),
		},
	)

	if err != nil {
		return interfaces.VerificationStats{},
			fmt.Errorf(
				"get email verification stats: %w",
				err,
			)
	}

	return interfaces.VerificationStats{
		Issued:      row.Issued,
		Attempts:    row.Attempts,
		CoolingDown: row.CoolingDown,
	}, nil
}

func (r *postgresVerificationTx) RecordFailure(
	ctx context.Context,
	challengeID uuid.UUID,
) error {
	affected, err := r.queries.RecordVerificationFailure(
		ctx,
		verificationUUID(challengeID),
	)

	return requireOneVerificationRow(
		affected,
		err,
	)
}

func (r *postgresVerificationTx) FinishChallenge(
	ctx context.Context,
	challengeID uuid.UUID,
	status domain.VerificationStatus,
) error {
	affected, err := r.queries.FinishVerificationChallenge(
		ctx,
		postgreSQL.FinishVerificationChallengeParams{
			ChallengeID: verificationUUID(
				challengeID,
			),
			NewStatus: string(status),
		},
	)

	return requireOneVerificationRow(
		affected,
		err,
	)
}

func (r *postgresVerificationTx) MarkEmailVerified(
	ctx context.Context,
	userID domain.UserID,
	contact string,
) error {
	affected, err := r.queries.MarkUserEmailVerified(
		ctx,
		postgreSQL.MarkUserEmailVerifiedParams{
			UserID: verificationUUID(
				uuid.UUID(userID),
			),
			Contact: contact,
		},
	)

	return requireOneVerificationRow(
		affected,
		err,
	)
}

func (r *postgresVerificationTx) InsertNotification(
	ctx context.Context,
	notification *domain.OutboxNotification,
) error {
	return r.queries.InsertVerificationNotification(
		ctx,
		postgreSQL.InsertVerificationNotificationParams{
			ID: verificationUUID(
				notification.ID,
			),

			ChallengeID: verificationUUID(
				notification.ChallengeID,
			),

			EventType: notification.EventType,

			EncryptedPayload: notification.EncryptedPayload,

			MaxAttempts: int32(
				notification.MaxAttempts,
			),

			CreatedAt: verificationTimestamp(
				notification.CreatedAt,
			),

			ExpiresAt: verificationTimestamp(
				notification.ExpiresAt,
			),
		},
	)
}

func (r *postgresVerificationTx) CancelNotification(
	ctx context.Context,
	challengeID uuid.UUID,
) error {
	return r.queries.CancelVerificationNotification(
		ctx,
		verificationUUID(challengeID),
	)
}
