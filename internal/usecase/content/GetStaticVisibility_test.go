package content

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/Neratus/geoguide/internal/domain"
	"github.com/Neratus/geoguide/internal/mocks"
	usecase_errors "github.com/Neratus/geoguide/internal/usecase"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestGetStaticPagePublicationVisibility(t *testing.T) {
	ctx := context.Background()
	repo := mocks.NewMockStaticPageRepo()
	uc := NewGetStaticPageByIDUseCase(repo, slog.New(slog.NewTextHandler(io.Discard, nil)))
	now := time.Now()
	for _, tc := range []struct {
		name        string
		published   bool
		publishedAt *time.Time
	}{
		{"draft", false, nil},
		{"unpublished_with_date", false, &now},
		{"published", true, &now},
		{"published_without_date", true, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page := domain.NewStaticPageFromDB(uuid.Nil, tc.name, "title", "content", "", "", "", now, tc.publishedAt, tc.published)
			require.NoError(t, repo.Save(ctx, page, nil))
			resp, err := uc.Execute(ctx, GetStaticPageByIDRequest{ID: page.GetId()})
			if !tc.published {
				require.ErrorIs(t, err, usecase_errors.ErrStaticPageNotFound)
				require.Nil(t, resp)
				return
			}
			require.NoError(t, err)
			require.True(t, resp.IsPublished)
			require.Equal(t, "content", resp.Content)
			if tc.publishedAt == nil {
				require.Empty(t, resp.PublishedAt)
			} else {
				require.Equal(t, now.Format("2006-01-02 15:04:05"), resp.PublishedAt)
			}
		})
	}
	resp, err := uc.Execute(ctx, GetStaticPageByIDRequest{ID: uuid.New()})
	require.ErrorIs(t, err, usecase_errors.ErrStaticPageNotFound)
	require.Nil(t, resp)
}
