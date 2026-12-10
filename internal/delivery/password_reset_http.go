package delivery

import (
	"net/http"

	"github.com/Neratus/geoguide/internal/usecase/auth"
	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
)

func forgotPasswordHandler(uc *auth.PasswordResetUseCase) echo.HandlerFunc {
	return func(c echo.Context) error {
		c.Response().Header().Set("Cache-Control", "no-store")
		if err := prepareAuthJSON(c); err != nil {
			return err
		}
		var req struct {
			Email string `json:"email"`
		}
		if err := decodeAuthJSON(c, &req); err != nil {
			return err
		}
		id, err := uc.Request(c.Request().Context(), req.Email)
		if err != nil {
			return authHTTPError(c, err)
		}
		return c.JSON(http.StatusAccepted, map[string]interface{}{"message": "If the account is eligible, recovery instructions will be sent", "verificationId": id})
	}
}

func resetPasswordHandler(uc *auth.PasswordResetUseCase) echo.HandlerFunc {
	return func(c echo.Context) error {
		c.Response().Header().Set("Cache-Control", "no-store")
		if err := prepareAuthJSON(c); err != nil {
			return err
		}
		var req struct {
			VerificationID uuid.UUID `json:"verificationId"`
			Code           string    `json:"code"`
			NewPassword    string    `json:"newPassword"`
		}
		if err := decodeAuthJSON(c, &req); err != nil {
			return err
		}
		if err := uc.Reset(c.Request().Context(), req.VerificationID, req.Code, req.NewPassword); err != nil {
			return authHTTPError(c, err)
		}
		return c.JSON(http.StatusOK, map[string]string{"message": "Password reset successfully. Sign in again."})
	}
}
