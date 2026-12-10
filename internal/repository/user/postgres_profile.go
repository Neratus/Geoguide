package user_repo

import (
	"context"
	"errors"

	"github.com/Neratus/geoguide/internal/domain"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
	"github.com/jackc/pgx/v5/pgconn"
)

var _ interfaces.ProfileRepository = (*PostgresUserRepo)(nil)

func (r *PostgresUserRepo) UpdateProfile(ctx context.Context, id domain.UserID, p interfaces.ProfilePatch) error {
	tag, err := r.Pool.Exec(ctx, `-- UpdateProfileFields
 UPDATE "User" SET username=COALESCE($2::varchar,username),
 phone=COALESCE($3::varchar,phone),
 phone_verified=CASE WHEN $3::varchar IS NOT NULL AND phone IS DISTINCT FROM $3 THEN false ELSE phone_verified END,
 birth_date=COALESCE($4::date,birth_date), country_of_residence=COALESCE($5::varchar,country_of_residence),
 avatar_url=COALESCE($6::varchar,avatar_url), favorite_categories=COALESCE($7::text[],favorite_categories)
 WHERE id=$1 AND NOT COALESCE(is_blocked,false)
 AND ($3::varchar IS NULL OR phone IS NOT DISTINCT FROM $3::varchar OR NOT COALESCE(phone_verified,false))`, domain.ToPgUUID(id), p.Username, p.Phone, p.BirthDate, p.CountryOfResidence, p.AvatarURL, p.FavoriteCategories)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return domain.ErrUserConflict
		}
		return err
	}
	if tag.RowsAffected() != 1 {
		return errors.New("profile update rejected")
	}
	return nil
}
