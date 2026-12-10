package delivery

import (
	"net/http"

	"github.com/Neratus/geoguide/internal/usecase/auth"
	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
)

func (s *Server) ConfigureFactorEnrollment(uc *auth.FactorEnrollmentUseCase) {
	s.factorEnrollmentUC = uc
}
func (s *Server) StartFactorEnrollment(c echo.Context) error {
	if err := prepareAuthJSON(c); err != nil {
		return err
	}
	bearer, err := passwordChangeBearer(c, true)
	if err != nil {
		return err
	}
	if s.factorEnrollmentUC == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable)
	}
	var req struct {
		CurrentPassword string `json:"currentPassword"`
		Method          string `json:"method"`
	}
	if err := decodeAuthJSON(c, &req); err != nil {
		return err
	}
	result, err := s.factorEnrollmentUC.Start(c.Request().Context(), bearer, req.CurrentPassword, req.Method)
	if err != nil {
		return authHTTPError(c, err)
	}
	return c.JSON(http.StatusOK, result)
}
func (s *Server) CompleteFactorEnrollment(c echo.Context) error {
	if err := prepareAuthJSON(c); err != nil {
		return err
	}
	bearer, err := passwordChangeBearer(c, true)
	if err != nil {
		return err
	}
	if s.factorEnrollmentUC == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable)
	}
	var req struct {
		ChallengeID uuid.UUID `json:"challengeId"`
		Code        string    `json:"code"`
	}
	if err := decodeAuthJSON(c, &req); err != nil {
		return err
	}
	codes, err := s.factorEnrollmentUC.Complete(c.Request().Context(), bearer, req.ChallengeID, req.Code)
	if err != nil {
		return authHTTPError(c, err)
	}
	clearRefreshCookie(c)
	return c.JSON(http.StatusOK, map[string]any{"backupCodes": codes})
}

func (s *Server) GetFactorStatus(c echo.Context) error {
	c.Response().Header().Set("Cache-Control", "no-store")
	bearer, err := passwordChangeBearer(c, true)
	if err != nil {
		return err
	}
	if s.factorEnrollmentUC == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable)
	}
	method, required, phone, err := s.factorEnrollmentUC.Status(c.Request().Context(), bearer)
	if err != nil {
		return authHTTPError(c, err)
	}
	return c.JSON(http.StatusOK, map[string]any{"method": method, "totpRequired": required, "phoneVerified": phone})
}

func (s *Server) VerifyCurrentFactor(c echo.Context) error {
	if err := prepareAuthJSON(c); err != nil {
		return err
	}
	bearer, err := passwordChangeBearer(c, true)
	if err != nil {
		return err
	}
	if s.factorEnrollmentUC == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable)
	}
	var req struct {
		ChallengeID uuid.UUID `json:"challengeId"`
		Method      string    `json:"method"`
		Code        string    `json:"code"`
	}
	if err := decodeAuthJSON(c, &req); err != nil {
		return err
	}
	result, err := s.factorEnrollmentUC.VerifyCurrent(c.Request().Context(), bearer, req.ChallengeID, req.Method, req.Code)
	if err != nil {
		return authHTTPError(c, err)
	}
	if result.Completed {
		clearRefreshCookie(c)
		return c.JSON(http.StatusOK, map[string]any{"completed": true, "backupCodes": result.BackupCodes})
	}
	return c.JSON(http.StatusOK, map[string]any{"completed": false, "enrollment": result})
}
