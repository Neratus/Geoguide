package delivery

import (
	"bytes"
	"context"
	"database/sql"
	"io"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/99designs/gqlgen/graphql/playground"
	api "github.com/Neratus/geoguide/internal/delivery/gen/openapi"
	deliverygraphql "github.com/Neratus/geoguide/internal/delivery/graphql"
	"github.com/Neratus/geoguide/internal/delivery/graphql/resolvers"
	"github.com/Neratus/geoguide/internal/delivery/middleware"
	"github.com/Neratus/geoguide/internal/usecase/authsession"
	"github.com/labstack/echo/v4"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/renderer/html"

	_ "github.com/jackc/pgx/v5/stdlib"
)

func NewRouter(srv *Server, gqlResolver *resolvers.Resolver, sessions *authsession.Service) *echo.Echo {
	if srv.authPolicy == nil || srv.refreshHandler == nil || srv.resendHandler == nil || srv.forgotHandler == nil || srv.resetHandler == nil || srv.profileUsers == nil {
		panic("ConfigureAuth must be called before NewRouter")
	}
	e := echo.New()

	e.Use(middleware.LoggerEcho)
	e.Use(srv.authPolicy.middleware)
	e.Use(srv.authPolicy.cors)
	installAuthErrorHandler(e)
	e.Use(middleware.JWTAuthEcho(sessions))

	api.RegisterHandlers(e, srv)
	for _, route := range publicReadRoutes(srv) {
		e.HEAD(route.path, route.handler)
	}

	e.GET("/health", func(c echo.Context) error {
		return c.String(http.StatusOK, "alive\n")
	})

	e.GET("/ready", func(c echo.Context) error {
		ctx, cancel := context.WithTimeout(
			c.Request().Context(),
			3*time.Second,
		)
		defer cancel()

		db, err := sql.Open("pgx", srv.cfg.PostgresConnString())
		if err != nil {
			return c.String(http.StatusServiceUnavailable, "not ready\n")
		}
		defer db.Close()

		if err := db.PingContext(ctx); err != nil {
			return c.String(http.StatusServiceUnavailable, "not ready\n")
		}

		redisAddress := net.JoinHostPort(
			readinessEnvOr("REDIS_HOST", "localhost"),
			readinessEnvOr("REDIS_PORT", "6379"),
		)

		if !probeRedisForReadiness(ctx, redisAddress) {
			return c.String(http.StatusServiceUnavailable, "not ready\n")
		}

		storageAddress := readinessEnvOr(
			"S3_ENDPOINT",
			"localhost:8333",
		)

		conn, err := (&net.Dialer{
			Timeout: time.Second,
		}).DialContext(ctx, "tcp", storageAddress)

		if err != nil {
			return c.String(http.StatusServiceUnavailable, "not ready\n")
		}
		_ = conn.Close()

		return c.String(http.StatusOK, "ready\n")
	})

	e.POST("/api/v1/auth/avatar", srv.UploadAvatar)

	gqlHandler := deliverygraphql.NewHandler(gqlResolver)
	e.GET("/api/v2/graphql", graphqlHTTP(gqlHandler))
	e.POST("/api/v2/graphql", graphqlHTTP(gqlHandler))
	e.GET("/api/v2/playground", echo.WrapHandler(
		playground.Handler("GeoGuide GraphQL", "/api/v2/graphql"),
	))

	e.File("/openapi.yaml", "api/openapi/openapi.yaml")
	e.GET("/swagger", func(c echo.Context) error {
		html := `<!DOCTYPE html>
<html lang="ru">
<head>
    <meta charset="utf-8" />
    <meta name="viewport" content="width=device-width, initial-scale=1" />
    <title>GeoGuide API Documentation</title>
    <link rel="stylesheet" href="https://unpkg.com/swagger-ui-dist@5/swagger-ui.css" />
    <style>
        body { margin: 0; padding: 0; }
    </style>
</head>
<body>
    <div id="swagger-ui"></div>
    <script src="https://unpkg.com/swagger-ui-dist@5/swagger-ui-bundle.js" crossorigin></script>
    <script>
        window.onload = () => {
            window.ui = SwaggerUIBundle({
                url: '/openapi.yaml',
                dom_id: '#swagger-ui',
                persistAuthorization: false,
                deepLinking: true,
            });
        };
    </script>
</body>
</html>`
		return c.HTML(http.StatusOK, html)
	})

	e.GET("/api/v1/docs", func(c echo.Context) error {
		html := `<!DOCTYPE html>
<html lang="ru">
<head>
    <meta charset="utf-8" />
    <meta name="viewport" content="width=device-width, initial-scale=1" />
    <title>GeoGuide API v1 Documentation</title>
    <link rel="stylesheet" href="https://unpkg.com/swagger-ui-dist@5/swagger-ui.css" />
    <style>
        body { margin: 0; padding: 0; }
    </style>
</head>
<body>
    <div id="swagger-ui"></div>
    <script src="https://unpkg.com/swagger-ui-dist@5/swagger-ui-bundle.js" crossorigin></script>
    <script>
        window.onload = () => {
            window.ui = SwaggerUIBundle({
                url: '/openapi.yaml',
                dom_id: '#swagger-ui',
                persistAuthorization: false,
                deepLinking: true,
            });
        };
    </script>
</body>
</html>`
		return c.HTML(http.StatusOK, html)
	})

	e.GET("/documentation", func(c echo.Context) error {
		mdContent, err := os.ReadFile("doc/readme.md")
		if err != nil {
			return c.String(http.StatusInternalServerError, "Failed to read readme.md")
		}

		md := goldmark.New(
			goldmark.WithExtensions(extension.GFM),
			goldmark.WithRendererOptions(
				html.WithUnsafe(),
			),
		)
		var htmlBuf bytes.Buffer
		if err := md.Convert(mdContent, &htmlBuf); err != nil {
			return c.String(http.StatusInternalServerError, "Failed to convert markdown")
		}

		fullHTML := `<!DOCTYPE html>
<html lang="ru">
<head>
    <meta charset="UTF-8">
    <meta name="viewport" content="width=device-width, initial-scale=1.0">
    <base href="/documentation-assets/">
    <title>GeoGuide — Документация проекта</title>
    <style>
        body {
            font-family: 'Segoe UI', Tahoma, Geneva, Verdana, sans-serif;
            line-height: 1.6;
            color: #333;
            max-width: 900px;
            margin: 0 auto;
            padding: 40px 20px;
            background: #f9f9f9;
        }
        .container {
            background: #fff;
            padding: 40px;
            border-radius: 12px;
            box-shadow: 0 4px 6px rgba(0,0,0,0.1);
        }
        h1, h2, h3, h4 {
            color: #2c3e50;
            margin-top: 1.5em;
            margin-bottom: 0.5em;
        }
        h1 {
            font-size: 2.5em;
            border-bottom: 3px solid #667eea;
            padding-bottom: 10px;
        }
        h2 {
            font-size: 1.8em;
            border-bottom: 2px solid #eee;
            padding-bottom: 8px;
        }
        code {
            background: #f4f4f4;
            padding: 2px 6px;
            border-radius: 4px;
            font-family: 'Courier New', monospace;
            font-size: 0.9em;
        }
        pre {
            background: #2d2d2d;
            color: #f8f8f2;
            padding: 15px;
            border-radius: 8px;
            overflow-x: auto;
        }
        pre code {
            background: transparent;
            color: inherit;
        }
        table {
            border-collapse: collapse;
            width: 100%;
            margin: 20px 0;
        }
        th, td {
            border: 1px solid #ddd;
            padding: 12px;
            text-align: left;
        }
        th {
            background: #667eea;
            color: #fff;
        }
        tr:nth-child(even) {
            background: #f9f9f9;
        }
        a {
            color: #667eea;
            text-decoration: none;
        }
        a:hover {
            text-decoration: underline;
        }
        blockquote {
            border-left: 4px solid #667eea;
            margin: 20px 0;
            padding: 10px 20px;
            background: #f4f4f4;
        }
        img {
            max-width: 100%;
            height: auto;
            border-radius: 8px;
            margin: 20px 0;
        }
        .back-link {
            display: inline-block;
            margin-top: 30px;
            padding: 10px 20px;
            background: #667eea;
            color: #fff;
            border-radius: 6px;
            text-decoration: none;
        }
        .back-link:hover {
            background: #764ba2;
            text-decoration: none;
        }
    </style>
</head>
<body>
    <div class="container">
        ` + htmlBuf.String() + `
        <a href="/" class="back-link">← Вернуться на главную</a>
    </div>
</body>
</html>`

		c.Response().Header().Set("Cache-Control", "no-store")
		return c.HTML(http.StatusOK, fullHTML)
	})

	return e
}

func readinessEnvOr(key, fallback string) string {
	value := os.Getenv(key)
	if value == "" {
		return fallback
	}
	return value
}

func probeRedisForReadiness(ctx context.Context, address string) bool {
	conn, err := (&net.Dialer{
		Timeout: time.Second,
	}).DialContext(ctx, "tcp", address)

	if err != nil {
		return false
	}
	defer conn.Close()

	if err := conn.SetDeadline(
		time.Now().Add(1500 * time.Millisecond),
	); err != nil {
		return false
	}

	if _, err := conn.Write(
		[]byte("*1\r\n$4\r\nPING\r\n"),
	); err != nil {
		return false
	}

	reply := make([]byte, 7)
	if _, err := io.ReadFull(conn, reply); err != nil {
		return false
	}

	return string(reply) == "+PONG\r\n"
}
