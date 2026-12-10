package trip_repo

import (
	"context"

	"github.com/Neratus/geoguide/internal/domain"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
)

var _ interfaces.OwnedTripMutations = (*PostgresTripRepo)(nil)

func (r *PostgresTripRepo) DeleteOwnedTrip(ctx context.Context, tripID domain.TripID, userID domain.UserID) (bool, error) {
	tag, err := r.Pool.Exec(ctx, `DELETE FROM "Trip" WHERE id=$1 AND user_id=$2`, domain.ToPgUUID(tripID), domain.ToPgUUID(userID))
	return err == nil && tag.RowsAffected() == 1, err
}

func (r *PostgresTripRepo) RemovePlaceFromOwnedTrip(ctx context.Context, tripID domain.TripID, userID domain.UserID, placeID domain.PlaceID) (bool, error) {
	// Lock the parent for the ownership check; removing an already absent place is idempotent for its owner.
	var owned bool
	err := r.Pool.QueryRow(ctx, `WITH owned AS (
  SELECT id FROM "Trip" WHERE id=$1 AND user_id=$2 FOR UPDATE
 ), removed AS (
  DELETE FROM "TripPlace" WHERE trip_id IN (SELECT id FROM owned) AND place_id=$3
 ) SELECT EXISTS (SELECT 1 FROM owned)`, domain.ToPgUUID(tripID), domain.ToPgUUID(userID), domain.ToPgUUID(placeID)).Scan(&owned)
	return owned, err
}
