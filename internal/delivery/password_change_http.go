package delivery

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/Neratus/geoguide/internal/usecase/auth"
	"github.com/Neratus/geoguide/internal/usecase/authsession"
	"github.com/labstack/echo/v4"
)

type passwordChangeOperations interface {
	Start(context.Context, string, string) (auth.PasswordChangeStart, error)
	VerifyFactor(context.Context, string, string, string) (authsession.PasswordChangeProof, error)
	Complete(context.Context, string, string, string) error
}

func (s *Server) ConfigurePasswordChange(uc *auth.PasswordChangeUseCase) { s.passwordChangeUC = uc }

func duePasswordResponse(c echo.Context, proof string, expires time.Time) error {
	// Remove an old refresh cookie, never issue a new credential for a due password.
	clearRefreshCookie(c)
	return c.JSON(http.StatusOK, map[string]interface{}{"requiresTwoFactor": false, "requiresPasswordChange": true, "passwordChangeProof": proof, "expiresAt": expires})
}

func passwordChangeBearer(c echo.Context, required bool) (string, error) {
	raw := c.Request().Header.Get("Authorization")
	if raw == "" && !required {
		return "", nil
	}
	parts := strings.Fields(raw)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return "", echo.NewHTTPError(http.StatusUnauthorized)
	}
	return parts[1], nil
}

func (s *Server) StartPasswordChange(c echo.Context) error {
	if err := prepareAuthJSON(c); err != nil {
		return err
	}
	bearer, err := passwordChangeBearer(c, true)
	if err != nil {
		return err
	}
	if s.passwordChangeUC == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable)
	}
	var req struct {
		CurrentPassword string `json:"currentPassword"`
	}
	if err := decodeAuthJSON(c, &req); err != nil {
		return err
	}
	result, err := s.passwordChangeUC.Start(c.Request().Context(), bearer, req.CurrentPassword)
	if err != nil {
		return authHTTPError(c, err)
	}
	if result.Proof != nil {
		return c.JSON(http.StatusOK, map[string]interface{}{"requiresTwoFactor": false, "passwordChangeProof": result.Proof.Secret, "expiresAt": result.Proof.ExpiresAt})
	}
	response := map[string]interface{}{"requiresTwoFactor": true, "challengeId": result.ChallengeID}
	if result.SecondFactorMethod != "" {
		response["secondFactorMethod"] = result.SecondFactorMethod
	}
	return c.JSON(http.StatusOK, response)
}

func (s *Server) VerifyPasswordChangeFactor(c echo.Context) error {
	if err := prepareAuthJSON(c); err != nil {
		return err
	}
	bearer, err := passwordChangeBearer(c, true)
	if err != nil {
		return err
	}
	if s.passwordChangeUC == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable)
	}
	var req struct {
		ChallengeID string `json:"challengeId"`
		Code        string `json:"code"`
	}
	if err := decodeAuthJSON(c, &req); err != nil {
		return err
	}
	if req.ChallengeID == "" || req.Code == "" {
		return echo.NewHTTPError(http.StatusBadRequest)
	}
	proof, err := s.passwordChangeUC.VerifyFactor(c.Request().Context(), bearer, req.ChallengeID, req.Code)
	if err != nil {
		return authHTTPError(c, err)
	}
	return c.JSON(http.StatusOK, map[string]interface{}{"requiresTwoFactor": false, "passwordChangeProof": proof.Secret, "expiresAt": proof.ExpiresAt})
}

func (s *Server) CompletePasswordChange(c echo.Context) error {
	if err := prepareAuthJSON(c); err != nil {
		return err
	}
	bearer, err := passwordChangeBearer(c, false)
	if err != nil {
		return err
	}
	if s.passwordChangeUC == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable)
	}
	var req struct {
		PasswordChangeProof string `json:"passwordChangeProof"`
		NewPassword         string `json:"newPassword"`
	}
	if err := decodeAuthJSON(c, &req); err != nil {
		return err
	}
	if err := s.passwordChangeUC.Complete(c.Request().Context(), bearer, req.PasswordChangeProof, req.NewPassword); err != nil {
		return authHTTPError(c, err)
	}
	clearRefreshCookie(c)
	return c.NoContent(http.StatusNoContent)
}
