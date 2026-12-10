package delivery

import (
	"net/http"

	"github.com/Neratus/geoguide/internal/delivery/dto"
	"github.com/Neratus/geoguide/internal/usecase/auth"
	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
)

func registrationResponse(c echo.Context, res *dto.RegisterUserResponse) error {
	return c.JSON(http.StatusCreated, map[string]interface{}{
		"id": uuid.UUID(res.ID), "username": res.Username, "email": res.Email, "message": res.Message,
		"verificationId": res.VerificationID, "expiresAt": res.ExpiresAt, "resendAfter": res.ResendAfter,
		"emailVerified": false, "deliveryStatus": "pending",
	})
}

func verifyEmailHTTP(c echo.Context, uc *auth.VerifyContactUseCase) error {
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
	if req.VerificationID == uuid.Nil {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid verification request")
	}
	if err := uc.Execute(c.Request().Context(), dto.VerifyContactRequest{VerificationID: req.VerificationID, Code: req.Code, NewPassword: req.NewPassword}); err != nil {
		return authHTTPError(c, err)
	}
	return c.JSON(http.StatusOK, map[string]interface{}{"message": "verified successfully", "emailVerified": true})
}

func resendVerificationHandler(uc *auth.ResendVerificationUseCase) echo.HandlerFunc {
	return func(c echo.Context) error {
		if err := prepareAuthJSON(c); err != nil {
			return err
		}
		var req struct {
			VerificationID uuid.UUID `json:"verificationId"`
		}
		if err := decodeAuthJSON(c, &req); err != nil {
			return err
		}
		if req.VerificationID == uuid.Nil {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid verification request")
		}
		issue, err := uc.Execute(c.Request().Context(), req.VerificationID)
		if err != nil {
			return authHTTPError(c, err)
		}
		return c.JSON(http.StatusAccepted, map[string]interface{}{"verificationId": issue.VerificationID, "expiresAt": issue.ExpiresAt, "resendAfter": issue.ResendAfter, "deliveryStatus": "pending"})
	}
}
