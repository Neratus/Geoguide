package delivery

import (
	"net/http"

	"github.com/Neratus/geoguide/internal/usecase/auth"
	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
)

func (s *Server) ConfigurePhoneVerification(uc *auth.PhoneVerificationUseCase) {
	s.phoneVerificationUC = uc
}

func (s *Server) StartPhoneVerification(c echo.Context) error {
	if err := prepareAuthJSON(c); err != nil {
		return err
	}
	bearer, err := passwordChangeBearer(c, true)
	if err != nil {
		return err
	}
	if s.phoneVerificationUC == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable)
	}
	var req struct {
		Phone string `json:"phone"`
	}
	if err := decodeAuthJSON(c, &req); err != nil {
		return err
	}
	issue, err := s.phoneVerificationUC.Start(c.Request().Context(), bearer, req.Phone)
	if err != nil {
		return authHTTPError(c, err)
	}
	return c.JSON(http.StatusAccepted, map[string]interface{}{"verificationId": issue.VerificationID, "expiresAt": issue.ExpiresAt, "resendAfter": issue.ResendAfter, "deliveryStatus": "pending"})
}
func (s *Server) VerifyPhone(c echo.Context) error {
	if err := prepareAuthJSON(c); err != nil {
		return err
	}
	bearer, err := passwordChangeBearer(c, true)
	if err != nil {
		return err
	}
	if s.phoneVerificationUC == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable)
	}
	var req struct {
		VerificationID uuid.UUID `json:"verificationId"`
		Code           string    `json:"code"`
	}
	if err := decodeAuthJSON(c, &req); err != nil {
		return err
	}
	if err := s.phoneVerificationUC.Verify(c.Request().Context(), bearer, req.VerificationID, req.Code); err != nil {
		return authHTTPError(c, err)
	}
	clearRefreshCookie(c)
	return c.NoContent(http.StatusNoContent)
}
