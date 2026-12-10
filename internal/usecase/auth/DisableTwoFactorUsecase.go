package auth

import (
	"context"
	"log/slog"

	"github.com/Neratus/geoguide/internal/domain"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
	usecase_errors "github.com/Neratus/geoguide/internal/usecase"
)

// Deprecated: disabling a factor requires fresh authentication and factor proof.
type DisableTwoFactorUseCase struct{}

func NewDisableTwoFactorUseCase(_ interfaces.UserRepository, _ *slog.Logger) *DisableTwoFactorUseCase {
	return &DisableTwoFactorUseCase{}
}

func (uc *DisableTwoFactorUseCase) Execute(context.Context, domain.UserID) error {
	return usecase_errors.ErrFactorManagementUnavailable
}
