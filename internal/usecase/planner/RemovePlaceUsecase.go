package planner

import (
	"context"
	"log/slog"

	"github.com/Neratus/geoguide/internal/delivery/dto"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
	usecase_errors "github.com/Neratus/geoguide/internal/usecase"
	"github.com/google/uuid"
)

type RemovePlaceFromTripUseCase struct {
	tripRepo interfaces.TripRepository
	logger   *slog.Logger
}

func NewRemovePlaceFromTripUseCase(
	tripRepo interfaces.TripRepository,
	logger *slog.Logger,
) *RemovePlaceFromTripUseCase {
	return &RemovePlaceFromTripUseCase{
		tripRepo: tripRepo,
		logger:   logger,
	}
}

func (uc *RemovePlaceFromTripUseCase) Execute(ctx context.Context, req dto.RemovePlaceFromTripRequest) error {
	uc.logger.Info("removing place from trip", "trip_id", req.TripID, "place_id", req.PlaceID)

	if req.UserID == uuid.Nil {
		return usecase_errors.ErrTripNotFound
	}
	if owned, ok := uc.tripRepo.(interfaces.OwnedTripMutations); ok {
		allowed, err := owned.RemovePlaceFromOwnedTrip(ctx, req.TripID, req.UserID, req.PlaceID)
		if err != nil {
			return err
		}
		if !allowed {
			return usecase_errors.ErrTripNotFound
		}
		return nil
	}
	// Legacy adapters and existing test doubles: enforce ownership before mutation.
	trip, err := uc.tripRepo.FindByID(ctx, req.TripID)
	if err != nil || trip == nil || trip.GetUserID() != req.UserID {
		return usecase_errors.ErrTripNotFound
	}

	if err := uc.tripRepo.RemovePlace(ctx, req.TripID, req.PlaceID); err != nil {
		uc.logger.Error("failed to remove place from trip", "error", err)
		return err
	}

	uc.logger.Info("place removed from trip successfully")
	return nil
}
