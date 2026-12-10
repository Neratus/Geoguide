package auth

import (
	"context"
	"errors"
	"log/slog"

	"github.com/Neratus/geoguide/internal/delivery/dto"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
	usecase_errors "github.com/Neratus/geoguide/internal/usecase"
	"github.com/Neratus/geoguide/internal/usecase/authsession"
)

type LogoutUseCase struct {
	sessions *authsession.Service
	logger   *slog.Logger
}

func NewLogoutUseCase(sessions *authsession.Service, logger *slog.Logger) *LogoutUseCase {
	return &LogoutUseCase{sessions: sessions, logger: logger}
}

func (uc *LogoutUseCase) Execute(ctx context.Context, req dto.LogoutRequest) (*dto.LogoutResponse, error) {
	if err := uc.sessions.Logout(ctx, req.Token); err != nil {
		return nil, uc.logoutError(err)
	}
	return &dto.LogoutResponse{Success: true}, nil
}

func (uc *LogoutUseCase) ExecuteWithRefresh(ctx context.Context, token string) error {
	if err := uc.sessions.LogoutWithRefresh(ctx, token); err != nil {
		return uc.logoutError(err)
	}
	return nil
}

func (uc *LogoutUseCase) logoutError(err error) error {
	if errors.Is(err, authsession.ErrUnauthorized) || errors.Is(err, interfaces.ErrRefreshRejected) || errors.Is(err, interfaces.ErrAuthSessionMissing) {
		return usecase_errors.ErrInvalidSession
	}
	uc.logger.Warn("session revocation unavailable")
	return usecase_errors.ErrLoginUnavailable
}
