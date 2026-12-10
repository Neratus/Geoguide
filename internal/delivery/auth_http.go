package delivery

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/Neratus/geoguide/internal/delivery/authcontract"
	"github.com/Neratus/geoguide/internal/delivery/graphql/resolvers"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
	"github.com/Neratus/geoguide/internal/usecase/auth"
	"github.com/Neratus/geoguide/internal/usecase/authsession"
	"github.com/labstack/echo/v4"
)

func authHTTPError(c echo.Context, err error) error {
	public := authcontract.Public(err)
	return c.JSON(public.Status, public)
}

func prepareAuthJSON(c echo.Context) error {
	if err := checkAuthOrigin(c, false); err != nil {
		return err
	}
	if err := requireAuthJSON(c); err != nil {
		return err
	}
	c.Request().Body = http.MaxBytesReader(c.Response(), c.Request().Body, 4096)
	return nil
}

func decodeAuthJSON(c echo.Context, target any) error {
	d := json.NewDecoder(c.Request().Body)
	var raw json.RawMessage
	if err := d.Decode(&raw); err != nil {
		return authDecodeError(err)
	}
	if len(raw) == 0 || raw[0] != '{' {
		return authDecodeError(nil)
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		return authDecodeError(err)
	}
	d = json.NewDecoder(strings.NewReader(string(raw)))
	d.DisallowUnknownFields()
	if err := d.Decode(target); err != nil {
		return authDecodeError(err)
	}
	return nil
}

func authDecodeError(err error) error {
	var large *http.MaxBytesError
	if errors.As(err, &large) {
		return echo.NewHTTPError(http.StatusRequestEntityTooLarge, "request too large")
	}
	return echo.NewHTTPError(http.StatusBadRequest, "invalid JSON request")
}

func installAuthErrorHandler(e *echo.Echo) {
	fallback := e.HTTPErrorHandler
	e.HTTPErrorHandler = func(err error, c echo.Context) {
		path := c.Request().URL.Path
		if !strings.HasPrefix(path, "/api/v1/auth/") && path != "/api/v2/graphql" {
			fallback(err, c)
			return
		}
		if c.Response().Committed {
			return
		}
		status := http.StatusInternalServerError
		var he *echo.HTTPError
		if errors.As(err, &he) {
			status = he.Code
		}
		codes := map[int]string{400: "INVALID_INPUT", 401: "INVALID_SESSION", 403: "FORBIDDEN", 404: "NOT_FOUND", 405: "METHOD_NOT_ALLOWED", 413: "REQUEST_TOO_LARGE", 415: "UNSUPPORTED_MEDIA_TYPE", 429: "RATE_LIMITED", 503: "AUTH_UNAVAILABLE"}
		code := codes[status]
		if code == "" {
			code = "INTERNAL_ERROR"
		}
		_ = c.JSON(status, authcontract.Error{Status: status, Message: http.StatusText(status), Code: code})
	}
}

// ConfigureAuth installs dependencies before generated routes are registered.
func (s *Server) ConfigureAuth(sessions *authsession.Service, policy *SessionHTTPPolicy, resend *auth.ResendVerificationUseCase, reset *auth.PasswordResetUseCase, users interfaces.UserRepository) {
	s.authPolicy = policy
	s.refreshHandler = refreshSessionHandler(sessions)
	s.resendHandler = resendVerificationHandler(resend)
	s.forgotHandler = forgotPasswordHandler(reset)
	s.resetHandler = resetPasswordHandler(reset)
	s.profileUsers = users
}

func (s *Server) RefreshSession(c echo.Context) error     { return s.refreshHandler(c) }
func (s *Server) ResendVerification(c echo.Context) error { return s.resendHandler(c) }
func (s *Server) ForgotPassword(c echo.Context) error     { return s.forgotHandler(c) }
func (s *Server) ResetPassword(c echo.Context) error      { return s.resetHandler(c) }

func graphqlHTTP(next http.Handler) echo.HandlerFunc {
	return func(c echo.Context) error {
		if c.Request().Method == http.MethodPost {
			if err := checkAuthOrigin(c, false); err != nil {
				return err
			}
			if err := requireAuthJSON(c); err != nil {
				return err
			}
			c.Request().Body = http.MaxBytesReader(c.Response(), c.Request().Body, 64<<10)
			transport := &resolvers.SessionTransport{
				SetCookie: func(tokens authsession.Tokens) error {
					return setRefreshCookie(c, tokens.RefreshToken, tokens.SessionExpiresAt)
				},
				ClearCookie: func() { clearRefreshCookie(c) },
				UserAgent:   c.Request().UserAgent(),
			}
			c.SetRequest(c.Request().WithContext(resolvers.WithSessionTransport(c.Request().Context(), transport)))
		}
		next.ServeHTTP(c.Response(), c.Request())
		return nil
	}
}
