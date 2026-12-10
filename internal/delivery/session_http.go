package delivery

import (
	"errors"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Neratus/geoguide/internal/delivery/dto"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
	usecase_errors "github.com/Neratus/geoguide/internal/usecase"
	"github.com/Neratus/geoguide/internal/usecase/auth"
	"github.com/Neratus/geoguide/internal/usecase/authsession"
	"github.com/labstack/echo/v4"
)

const refreshCookieName = "geoguide_refresh"
const refreshCookiePath = "/api/v1/auth"
const sessionPolicyKey = "geoguide.session.http.policy"

type SessionHTTPPolicy struct {
	origins map[string]bool
	secure  bool
}

func NewSessionHTTPPolicy(origins, secure string) (*SessionHTTPPolicy, error) {
	policy := &SessionHTTPPolicy{origins: map[string]bool{}, secure: true}
	if secure != "" {
		value, err := strconv.ParseBool(secure)
		if err != nil {
			return nil, errors.New("invalid secure cookie setting")
		}
		policy.secure = value
	}
	if origins == "" {
		return nil, errors.New("allowed origins required")
	}
	for _, origin := range strings.Split(origins, ",") {
		origin = strings.TrimSpace(origin)
		u, err := url.Parse(origin)
		if err != nil || u.Hostname() == "" || u.Opaque != "" || u.ForceQuery || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "https" && u.Scheme != "http") {
			return nil, errors.New("invalid auth origin")
		}
		if policy.secure && u.Scheme != "https" {
			return nil, errors.New("secure cookies require HTTPS origins")
		}
		if !policy.secure && u.Hostname() != "localhost" && u.Hostname() != "127.0.0.1" && u.Hostname() != "::1" {
			return nil, errors.New("insecure cookies allowed only for loopback development")
		}
		policy.origins[origin] = true
	}
	return policy, nil
}

func (p *SessionHTTPPolicy) middleware(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		c.Set(sessionPolicyKey, p)
		if strings.HasPrefix(c.Request().URL.Path, "/api/") {
			c.Response().Header().Set("Cache-Control", "no-store")
		}
		return next(c)
	}
}

func checkAuthOrigin(c echo.Context, cookieRequest bool) error {
	policy, ok := c.Get(sessionPolicyKey).(*SessionHTTPPolicy)
	if !ok {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "session HTTP policy unavailable")
	}
	if c.Request().Header.Get("Sec-Fetch-Site") == "cross-site" {
		return echo.NewHTTPError(http.StatusForbidden, "cross-site authentication request")
	}
	origin := c.Request().Header.Get("Origin")
	if origin == "" && !cookieRequest {
		return nil
	}
	if !policy.origins[origin] {
		return echo.NewHTTPError(http.StatusForbidden, "origin not allowed")
	}
	if cookieRequest && c.Request().Header.Get("X-GeoGuide-CSRF") != "1" {
		return echo.NewHTTPError(http.StatusForbidden, "missing CSRF header")
	}
	return nil
}

func requireAuthJSON(c echo.Context) error {
	contentType, _, err := mime.ParseMediaType(c.Request().Header.Get("Content-Type"))
	if err != nil || contentType != "application/json" {
		return echo.NewHTTPError(http.StatusUnsupportedMediaType, "application/json required")
	}
	return nil
}

func setRefreshCookie(c echo.Context, token string, expires time.Time) error {
	policy, ok := c.Get(sessionPolicyKey).(*SessionHTTPPolicy)
	if !ok || token == "" || !expires.After(time.Now()) {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "session cookie unavailable")
	}
	c.SetCookie(&http.Cookie{Name: refreshCookieName, Value: token, Path: refreshCookiePath, HttpOnly: true, Secure: policy.secure, SameSite: http.SameSiteStrictMode, Expires: expires, MaxAge: int(time.Until(expires).Seconds())})
	return nil
}

func clearRefreshCookie(c echo.Context) {
	policy, ok := c.Get(sessionPolicyKey).(*SessionHTTPPolicy)
	if !ok {
		return
	}
	c.SetCookie(&http.Cookie{Name: refreshCookieName, Value: "", Path: refreshCookiePath, HttpOnly: true, Secure: policy.secure, SameSite: http.SameSiteStrictMode, Expires: time.Unix(1, 0), MaxAge: -1})
}

func sessionRejected(err error) bool {
	return errors.Is(err, authsession.ErrPasswordChangeRequired) || errors.Is(err, authsession.ErrUnauthorized) || errors.Is(err, interfaces.ErrAuthSessionMissing) || errors.Is(err, interfaces.ErrRefreshRejected) || errors.Is(err, interfaces.ErrRefreshReused) || errors.Is(err, interfaces.ErrAuthSessionRotationLimit)
}

func sessionResponse(c echo.Context, tokens authsession.Tokens) error {
	if err := setRefreshCookie(c, tokens.RefreshToken, tokens.SessionExpiresAt); err != nil {
		return err
	}
	return c.JSON(http.StatusOK, map[string]interface{}{"token": tokens.AccessToken, "accessExpiresAt": tokens.AccessExpiresAt, "sessionExpiresAt": tokens.SessionExpiresAt})
}

func refreshSessionHandler(service *authsession.Service) echo.HandlerFunc {
	return func(c echo.Context) error {
		if err := checkAuthOrigin(c, true); err != nil {
			return err
		}
		cookie, err := c.Cookie(refreshCookieName)
		if err != nil {
			return echo.NewHTTPError(http.StatusUnauthorized, "missing refresh token")
		}
		tokens, err := service.Refresh(c.Request().Context(), cookie.Value)
		if sessionRejected(err) {
			clearRefreshCookie(c)
			return echo.NewHTTPError(http.StatusUnauthorized, "session expired or revoked")
		}
		if err != nil {
			return echo.NewHTTPError(http.StatusServiceUnavailable, "refresh temporarily unavailable")
		}
		return sessionResponse(c, tokens)
	}
}

func verifyTwoFactorHTTP(c echo.Context, uc *auth.VerifyTwoFactorLoginUseCase) error {
	if err := prepareAuthJSON(c); err != nil {
		return err
	}
	var req struct {
		ChallengeID string `json:"challengeId"`
		Code        string `json:"code"`
	}
	if err := decodeAuthJSON(c, &req); err != nil {
		return err
	}
	if req.ChallengeID == "" || req.Code == "" {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid second factor request")
	}
	result, err := uc.ExecuteResult(c.Request().Context(), dto.VerifyTwoFactorRequest{ChallengeID: req.ChallengeID, Code: req.Code})
	if err != nil {
		return authHTTPError(c, err)
	}
	if result.PasswordChange != nil {
		return duePasswordResponse(c, result.PasswordChange.Secret, result.PasswordChange.ExpiresAt)
	}
	return sessionResponse(c, result.Tokens)
}

func sessionLogoutHTTP(c echo.Context, uc *auth.LogoutUseCase) error {
	ctx := c.Request().Context()
	var err error
	cookie, cookieErr := c.Cookie(refreshCookieName)
	if cookieErr == nil {
		if err := checkAuthOrigin(c, true); err != nil {
			return err
		}
		err = uc.ExecuteWithRefresh(ctx, cookie.Value)
	} else {
		if err := checkAuthOrigin(c, false); err != nil {
			return err
		}
		parts := strings.Fields(c.Request().Header.Get("Authorization"))
		if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
			return echo.NewHTTPError(http.StatusUnauthorized, "missing session credential")
		}
		_, err = uc.Execute(ctx, dto.LogoutRequest{Token: parts[1]})
	}
	if errors.Is(err, usecase_errors.ErrInvalidSession) {
		clearRefreshCookie(c)
		return authHTTPError(c, err)
	}
	if err != nil {
		return authHTTPError(c, err)
	}
	clearRefreshCookie(c)
	return c.NoContent(http.StatusNoContent)
}

func (p *SessionHTTPPolicy) cors(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		origin := c.Request().Header.Get("Origin")
		if origin != "" {
			c.Response().Header().Add("Vary", "Origin")
			if p.origins[origin] {
				h := c.Response().Header()
				h.Set("Access-Control-Allow-Origin", origin)
				h.Set("Access-Control-Allow-Credentials", "true")
				h.Set("Access-Control-Allow-Methods", "GET, HEAD, POST, PATCH, PUT, DELETE, OPTIONS")
				h.Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-GeoGuide-CSRF")
			} else if c.Request().Method == http.MethodOptions {
				return echo.NewHTTPError(http.StatusForbidden, "origin not allowed")
			}
		}
		if c.Request().Method == http.MethodOptions {
			return c.NoContent(http.StatusNoContent)
		}
		return next(c)
	}
}
