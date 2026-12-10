package auth

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/Neratus/geoguide/internal/mocks"
	"github.com/Neratus/geoguide/internal/mocks/builders"
	usecase_errors "github.com/Neratus/geoguide/internal/usecase"
	"github.com/stretchr/testify/require"
)

func TestAvatarRejectsMismatchedContent(t *testing.T) {
	ctx := context.Background()
	users := mocks.NewMockUserRepository()
	user := builders.NewUserBuilder().Build()
	require.NoError(t, users.Save(ctx, user))
	uc := NewUploadAvatarUseCase(users, mocks.NewMockStaticPageRepo(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	html := []byte("<html><script>test</script></html>")
	_, err := uc.Execute(ctx, user.GetId(), bytes.NewReader(html), int64(len(html)), "avatar.html", "image/png")
	require.ErrorIs(t, err, usecase_errors.ErrInvalidImageType)
	require.Zero(t, users.Calls.UpdateAvatar)
	// Content sniffing recognizes the PNG signature. This test is not a full decoder test.
	png := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}
	url, err := uc.Execute(ctx, user.GetId(), bytes.NewReader(png), int64(len(png)), "avatar.html", "image/png")
	require.NoError(t, err)
	require.Equal(t, user.GetId().String()+".png", url)
	_, err = uc.Execute(ctx, user.GetId(), bytes.NewReader(png), int64(len(png))+1, "avatar.png", "image/png")
	require.ErrorIs(t, err, usecase_errors.ErrInvalidImageType)
	require.Equal(t, 1, users.Calls.UpdateAvatar)
}
