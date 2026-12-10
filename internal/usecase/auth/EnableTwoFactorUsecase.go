package auth

import (
	"context"
	"crypto/rand"
	"fmt"
	"log/slog"
	"math/big"

	"github.com/Neratus/geoguide/internal/delivery/dto"
	"github.com/Neratus/geoguide/internal/domain"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
	usecase_errors "github.com/Neratus/geoguide/internal/usecase"
)

// Deprecated: the old client-selected secret contract has no fresh authentication
// or server-side enrollment state. Keep signatures until the transport is replaced.
type EnableTwoFactorUseCase struct{}

func NewEnableTwoFactorUseCase(_ interfaces.UserRepository, _ *slog.Logger) *EnableTwoFactorUseCase {
	return &EnableTwoFactorUseCase{}
}

func (uc *EnableTwoFactorUseCase) GenerateSecret(context.Context, domain.UserID, string) (string, string, error) {
	return "", "", usecase_errors.ErrFactorManagementUnavailable
}

func (uc *EnableTwoFactorUseCase) VerifyAndEnable(context.Context, dto.EnableTwoFactorRequest) ([]string, error) {
	return nil, usecase_errors.ErrFactorManagementUnavailable
}

func generateBackupCodes(count int) ([]string, error) {
	codes := make([]string, 0, count)
	seen := make(map[string]bool, count)
	for len(codes) < count {
		n, err := rand.Int(rand.Reader, big.NewInt(100000000))
		if err != nil {
			return nil, fmt.Errorf("failed to generate backup code: %w", err)
		}
		code := fmt.Sprintf("%08d", n.Int64())
		if !seen[code] {
			seen[code] = true
			codes = append(codes, code)
		}
	}
	return codes, nil
}
