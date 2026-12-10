package auth

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/Neratus/geoguide/internal/delivery/dto"
	"github.com/Neratus/geoguide/internal/domain"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
	usecase_errors "github.com/Neratus/geoguide/internal/usecase"
	"github.com/google/uuid"
)

type UpdateUserProfileUseCase struct {
	userRepo    interfaces.UserRepository
	sessionRepo interfaces.SessionRepository
	logger      *slog.Logger
}

func NewUpdateUserProfileUseCase(
	userRepo interfaces.UserRepository,
	sessionRepo interfaces.SessionRepository,
	logger *slog.Logger,
) *UpdateUserProfileUseCase {
	return &UpdateUserProfileUseCase{
		userRepo:    userRepo,
		sessionRepo: sessionRepo,
		logger:      logger,
	}
}

func (uc *UpdateUserProfileUseCase) Execute(ctx context.Context, req dto.UpdateUserProfileRequest) (*dto.UpdateUserProfileResponse, error) {

	var userID uuid.UUID
	if err := uc.sessionRepo.Get(ctx, req.Token, &userID); err != nil {
		uc.logger.Warn("invalid or expired session")
		return nil, usecase_errors.ErrInvalidSession
	}

	user, err := uc.userRepo.FindByID(ctx, userID)
	if err != nil || user == nil {
		uc.logger.Warn("user not found", "user_id", userID)
		return nil, usecase_errors.ErrUserNotFound
	}

	if user.IsBlocked() {
		uc.logger.Warn("user is blocked", "user_id", userID)
		return nil, usecase_errors.ErrUserBlocked
	}

	if req.Username != nil {
		normalized, err := domain.NormalizeUsername(*req.Username)
		if err != nil {
			return nil, err
		}
		req.Username = &normalized
	}
	if req.Phone != nil && user.IsPhoneVerified() && *req.Phone != user.GetPhone() {
		return nil, ErrVerifiedPhoneChange
	}
	profiles, ok := uc.userRepo.(interfaces.ProfileRepository)
	if !ok {
		return nil, usecase_errors.ErrLoginUnavailable
	}
	patch := interfaces.ProfilePatch{Username: req.Username, Phone: req.Phone, BirthDate: req.BirthDate, CountryOfResidence: req.CountryOfResidence, AvatarURL: req.AvatarURL, FavoriteCategories: req.FavoriteCategories}
	if err := profiles.UpdateProfile(ctx, userID, patch); err != nil {
		if errors.Is(err, domain.ErrUserConflict) {
			return nil, usecase_errors.ErrUsernameAlreadyExists
		}
		uc.logger.Error("profile update failed")
		return nil, usecase_errors.ErrLoginUnavailable
	}
	user, err = uc.userRepo.FindByID(ctx, userID)
	if err != nil {
		return nil, usecase_errors.ErrLoginUnavailable
	}
	if user == nil {
		return nil, usecase_errors.ErrUserNotFound
	}
	var birthDate string
	if date := user.GetBirthDate(); date != nil {
		birthDate = date.Format("2006-01-02")
	}

	uc.logger.Info("user profile updated successfully", "user_id", userID)

	return &dto.UpdateUserProfileResponse{
		ID:                 user.GetId(),
		Username:           user.GetUsername(),
		Email:              user.GetEmail(),
		Phone:              user.GetPhone(),
		RegisteredAt:       user.GetRegisteredAt().Format(time.RFC3339),
		BirthDate:          birthDate,
		CountryOfResidence: user.GetCountryOfResidence(),
		AvatarURL:          user.GetAvatarUrl(),
		FavoriteCategories: user.GetFavoriteCategories(),
		IsBlocked:          user.IsBlocked(),
	}, nil
}
