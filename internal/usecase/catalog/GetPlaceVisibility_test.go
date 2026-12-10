package catalog

import (
	"context"
	"testing"
	"time"

	"github.com/Neratus/geoguide/internal/delivery/dto"
	"github.com/Neratus/geoguide/internal/domain"
	"github.com/Neratus/geoguide/internal/mocks"
	"github.com/Neratus/geoguide/internal/mocks/builders"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestGetPlaceReturnsOnlyApprovedReviews(t *testing.T) {
	ctx := context.Background()
	places := mocks.NewMockPlaceRepository()
	place := builders.NewPlaceBuilder().Build()
	require.NoError(t, places.Save(ctx, place))
	now := time.Now()
	uid := domain.UserID(uuid.New())
	approved := domain.NewReviewFromDB(domain.ReviewID(uuid.New()), 5, "approved", now, now, true, true, "", uid, place.GetId(), uuid.Nil, "")
	pending := domain.NewReviewFromDB(domain.ReviewID(uuid.New()), 4, "pending", now, now, false, false, "", uid, place.GetId(), uuid.Nil, "")
	rejected := domain.NewReviewFromDB(domain.ReviewID(uuid.New()), 3, "rejected", now, now, true, false, "", uid, place.GetId(), uuid.Nil, "")
	for _, review := range []*domain.Review{approved, pending, rejected} {
		require.NoError(t, places.SaveReview(ctx, review))
	}
	uc := NewGetPlaceUseCase(places, mocks.NewMockUserRepository(), mocks.NewMockStaticPageRepo(), newTestLogger())
	resp, err := uc.Execute(ctx, dto.GetPlaceRequest{ID: place.GetId()})
	require.NoError(t, err)
	require.Len(t, resp.Reviews, 1)
	require.Equal(t, approved.GetId(), resp.Reviews[0].ID)
}
