package middleware

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/Neratus/geoguide/internal/domain"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
	"github.com/Neratus/geoguide/internal/usecase/authsession"
	"github.com/labstack/echo/v4"
)

type contextKey string

const (
	UserIDKey      contextKey = "userID"
	IsModeratorKey contextKey = "isModerator"
	RoleKey        contextKey = "role"
	RawTokenKey    contextKey = "rawToken"
)

func JWTAuthEcho(sessions *authsession.Service) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			req := c.Request()
			if publicWithoutAuthentication(req) {
				return next(c)
			}
			optional := req.URL.Path == "/api/v2/graphql" || publicCatalog(req)
			raw := req.Header.Get("Authorization")
			if raw == "" && optional {
				return next(c)
			}
			parts := strings.Fields(raw)
			if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
				return echo.NewHTTPError(http.StatusUnauthorized, "missing or invalid authorization")
			}
			session, err := sessions.Authenticate(req.Context(), parts[1])
			if errors.Is(err, authsession.ErrPasswordChangeRequired) || errors.Is(err, authsession.ErrUnauthorized) || errors.Is(err, interfaces.ErrAuthSessionMissing) {
				return echo.NewHTTPError(http.StatusUnauthorized, "invalid or expired session")
			}
			if err != nil {
				return echo.NewHTTPError(http.StatusServiceUnavailable, "authentication temporarily unavailable")
			}
			ctx := context.WithValue(req.Context(), UserIDKey, domain.UserID(session.UserID))
			ctx = context.WithValue(ctx, IsModeratorKey, session.Role == domain.UserRoleModerator)
			ctx = context.WithValue(ctx, RoleKey, session.Role)
			ctx = context.WithValue(ctx, RawTokenKey, parts[1])
			c.SetRequest(req.WithContext(ctx))
			return next(c)
		}
	}
}

func publicWithoutAuthentication(req *http.Request) bool {
	if req.Method == http.MethodPost {
		switch req.URL.Path {
		case "/api/v1/auth/register", "/api/v1/auth/login", "/api/v1/auth/verify", "/api/v1/auth/verify/resend", "/api/v1/auth/2fa/verify", "/api/v1/auth/refresh", "/api/v1/auth/logout", "/api/v1/auth/password/forgot", "/api/v1/auth/password/reset", "/api/v1/auth/password/change":
			return true
		}
	}
	if req.Method == http.MethodGet || req.Method == http.MethodHead {
		switch req.URL.Path {
		case "/health", "/ready", "/openapi.yaml", "/swagger", "/api/v1/docs", "/documentation", "/api/v2/playground":
			return true
		}
	}
	return false
}

func publicCatalog(req *http.Request) bool {
	if req.Method != http.MethodGet && req.Method != http.MethodHead {
		return false
	}
	for _, prefix := range []string{"/api/v1/countries", "/api/v1/cities", "/api/v1/places", "/api/v1/files", "/api/v1/holidays", "/api/v2/countries", "/api/v2/cities", "/api/v2/places", "/api/v2/files", "/api/v2/holidays"} {
		if req.URL.Path == prefix || strings.HasPrefix(req.URL.Path, prefix+"/") {
			return true
		}
	}
	return false
}

func LoggerEcho(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		start := time.Now()
		err := next(c)
		duration := time.Since(start)

		status := c.Response().Status
		if status == 0 {
			status = http.StatusOK
		}

		slog.Info("request",
			"method", c.Request().Method,
			"path", c.Request().URL.Path,
			"status", status,
			"duration_ms", duration.Milliseconds(),
			"remote_addr", c.Request().RemoteAddr,
		)

		return err
	}
}

func CORSEcho(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		c.Response().Header().Set("Access-Control-Allow-Origin", "*")
		c.Response().Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, PATCH, OPTIONS")
		c.Response().Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")

		if c.Request().Method == http.MethodOptions {
			return c.NoContent(http.StatusNoContent)
		}

		return next(c)
	}
}
