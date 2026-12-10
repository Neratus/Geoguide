package delivery

import (
	"net/http"

	"github.com/Neratus/geoguide/internal/usecase/auth"
	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
)

func contactIssueResponse(issue *auth.VerificationIssue) map[string]any {
	return map[string]any{"verificationId": issue.VerificationID, "expiresAt": issue.ExpiresAt, "resendAfter": issue.ResendAfter, "deliveryStatus": "pending"}
}
func (s *Server) StartContactChange(c echo.Context) error {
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
		Kind            string `json:"kind"`
		Contact         string `json:"contact"`
		CurrentPassword string `json:"currentPassword"`
	}
	if err := decodeAuthJSON(c, &req); err != nil {
		return err
	}
	result, err := s.phoneVerificationUC.StartContact(c.Request().Context(), bearer, req.Kind, req.Contact, req.CurrentPassword)
	if err != nil {
		return authHTTPError(c, err)
	}
	if result.Issue != nil {
		return c.JSON(http.StatusOK, map[string]any{"requiresCurrentFactor": false, "verification": contactIssueResponse(result.Issue)})
	}
	return c.JSON(http.StatusOK, map[string]any{"requiresCurrentFactor": true, "challengeId": result.ChallengeID, "currentFactorMethod": result.CurrentFactorMethod, "expiresAt": result.ExpiresAt})
}
func (s *Server) VerifyContactChangeCurrent(c echo.Context) error {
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
		Kind        string    `json:"kind"`
		Contact     string    `json:"contact"`
		ChallengeID uuid.UUID `json:"challengeId"`
		Code        string    `json:"code"`
	}
	if err := decodeAuthJSON(c, &req); err != nil {
		return err
	}
	issue, err := s.phoneVerificationUC.VerifyContactCurrent(c.Request().Context(), bearer, req.Kind, req.Contact, req.ChallengeID, req.Code)
	if err != nil {
		return authHTTPError(c, err)
	}
	return c.JSON(http.StatusAccepted, contactIssueResponse(issue))
}
func (s *Server) CompleteContactChange(c echo.Context) error {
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
	if err := s.phoneVerificationUC.CompleteContact(c.Request().Context(), bearer, req.VerificationID, req.Code); err != nil {
		return authHTTPError(c, err)
	}
	clearRefreshCookie(c)
	return c.NoContent(http.StatusNoContent)
}
