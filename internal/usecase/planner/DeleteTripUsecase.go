package planner

import (
	"context"
	"log/slog"

	"github.com/Neratus/geoguide/internal/delivery/dto"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
	usecase_errors "github.com/Neratus/geoguide/internal/usecase"
	"github.com/google/uuid"
)

type DeleteTripUseCase struct {
	tripRepo interfaces.TripRepository
	logger   *slog.Logger
}

func NewDeleteTripUseCase(
	tripRepo interfaces.TripRepository,
	logger *slog.Logger,
) *DeleteTripUseCase {
	return &DeleteTripUseCase{
		tripRepo: tripRepo,
		logger:   logger,
	}
}

func (uc *DeleteTripUseCase) Execute(ctx context.Context, req dto.DeleteTripRequest) error {
	uc.logger.Info("deleting trip", "trip_id", req.TripID)

	if req.UserID == uuid.Nil {
		return usecase_errors.ErrTripNotFound
	}
	if owned, ok := uc.tripRepo.(interfaces.OwnedTripMutations); ok {
		allowed, err := owned.DeleteOwnedTrip(ctx, req.TripID, req.UserID)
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

	if err := uc.tripRepo.Delete(ctx, req.TripID); err != nil {
		uc.logger.Error("failed to delete trip", "error", err)
		return err
	}

	uc.logger.Info("trip deleted successfully")
	return nil
}
