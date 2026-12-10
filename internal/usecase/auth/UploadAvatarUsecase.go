package auth

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"

	"github.com/Neratus/geoguide/internal/domain"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
	usecase_errors "github.com/Neratus/geoguide/internal/usecase"
	"github.com/google/uuid"
)

type UploadAvatarUseCase struct {
	userRepo interfaces.UserRepository
	fileRepo interfaces.StaticPageRepository
	logger   *slog.Logger
}

func NewUploadAvatarUseCase(userRepo interfaces.UserRepository, fileRepo interfaces.StaticPageRepository, logger *slog.Logger) *UploadAvatarUseCase {
	return &UploadAvatarUseCase{
		userRepo: userRepo,
		fileRepo: fileRepo,
		logger:   logger,
	}
}

func (uc *UploadAvatarUseCase) Execute(ctx context.Context, userID domain.UserID, reader io.Reader, size int64, _ string, contentType string) (string, error) {
	uc.logger.Info("uploading avatar", "user_id", userID)

	const maxAvatarSize = 5 << 20
	ext := map[string]string{"image/jpeg": ".jpg", "image/png": ".png", "image/webp": ".webp"}[contentType]
	if ext == "" || size <= 0 || size > maxAvatarSize {
		return "", usecase_errors.ErrInvalidImageType
	}
	data, err := io.ReadAll(io.LimitReader(reader, maxAvatarSize+1))
	if err != nil {
		return "", err
	}
	if int64(len(data)) != size || len(data) > maxAvatarSize || http.DetectContentType(data) != contentType {
		return "", usecase_errors.ErrInvalidImageType
	}
	objectName := uuid.UUID(userID).String() + ext
	err = uc.fileRepo.UploadFile(ctx, objectName, bytes.NewReader(data), int64(len(data)), contentType)
	if err != nil {
		uc.logger.Error("failed to upload avatar", "error", err)
		return "", err
	}

	err = uc.userRepo.UpdateAvatar(ctx, userID, objectName)
	if err != nil {
		_ = uc.fileRepo.DeleteFile(ctx, objectName)
		return "", err
	}

	avatarURL, err := uc.fileRepo.GetFileURL(ctx, objectName)
	if err != nil {
		uc.logger.Warn("failed to generate avatar URL", "error", err)
	}

	return avatarURL, nil
}
