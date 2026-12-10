package delivery

import (
	"net/http"

	"github.com/Neratus/geoguide/internal/delivery/dto"
	"github.com/Neratus/geoguide/internal/usecase/auth"
	"github.com/labstack/echo/v4"
)

func loginHTTP(c echo.Context, uc *auth.LoginUseCase) error {
	if err := prepareAuthJSON(c); err != nil {
		return err
	}
	var req dto.LoginUserRequest
	if err := decodeAuthJSON(c, &req); err != nil {
		return err
	}
	res, err := uc.ExecuteResult(c.Request().Context(), req, "", c.Request().UserAgent())
	if err != nil {
		return authHTTPError(c, err)
	}
	if res.RequiresTwoFactor {
		return c.JSON(http.StatusOK, map[string]interface{}{"requiresTwoFactor": true, "challengeId": res.ChallengeID, "secondFactorMethod": res.SecondFactorMethod})
	}
	if res.RequiresPasswordChange {
		return duePasswordResponse(c, res.PasswordChangeProof, res.PasswordChangeExpiresAt)
	}
	if err := setRefreshCookie(c, res.RefreshToken, res.SessionExpiresAt); err != nil {
		return err
	}
	return c.JSON(http.StatusOK, map[string]interface{}{"id": res.ID, "username": res.Username, "email": res.Email, "token": res.Token, "requiresTwoFactor": false, "accessExpiresAt": res.AccessExpiresAt, "sessionExpiresAt": res.SessionExpiresAt})
}
