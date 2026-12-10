package delivery

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	api "github.com/Neratus/geoguide/internal/delivery/gen/openapi"
	"github.com/labstack/echo/v4"
)

func TestDecodeAuthJSON(t *testing.T) {
	for _, tt := range []struct {
		body  string
		valid bool
	}{
		{`{"identifier":"test"}`, true},
		{`{"identifier":"test","unknown":true}`, false},
		{`{"identifier":"test"} {}`, false},
		{`null`, false},
		{`[]`, false},
	} {
		e := echo.New()
		c := e.NewContext(httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(tt.body)), httptest.NewRecorder())
		var req struct {
			Identifier string `json:"identifier"`
		}
		if err := decodeAuthJSON(c, &req); (err == nil) != tt.valid {
			t.Errorf("body %q: %v", tt.body, err)
		}
	}
}

func TestAuthCORSPolicy(t *testing.T) {
	p, err := NewSessionHTTPPolicy("http://localhost", "false")
	if err != nil {
		t.Fatal(err)
	}
	for _, origin := range []string{"http://localhost", "https://untrusted.example"} {
		e := echo.New()
		e.Use(p.cors)
		e.POST("/api/v1/auth/refresh", func(c echo.Context) error { return c.NoContent(http.StatusOK) })
		req := httptest.NewRequest(http.MethodOptions, "/api/v1/auth/refresh", nil)
		req.Header.Set("Origin", origin)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if origin == "http://localhost" {
			if rec.Code != 204 || rec.Header().Get("Access-Control-Allow-Origin") != origin || rec.Header().Get("Access-Control-Allow-Credentials") != "true" {
				t.Fatal("allowed origin rejected")
			}
		} else if rec.Code != 403 || rec.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Fatal("untrusted origin accepted")
		}
	}
}

func TestRegisterJSONWithoutPassword(t *testing.T) {
	for _, tt := range []struct {
		body  string
		valid bool
	}{
		{`{"username":"traveller","email":"traveller@example.com"}`, true},
		{`{"username":"traveller","email":"traveller@example.com","password":"legacy password"}`, false},
	} {
		e := echo.New()
		c := e.NewContext(httptest.NewRequest(http.MethodPost, "/api/v1/auth/register", strings.NewReader(tt.body)), httptest.NewRecorder())
		var req api.RegisterUserRequest
		if err := decodeAuthJSON(c, &req); (err == nil) != tt.valid {
			t.Errorf("unexpected registration JSON result: %v", err)
		}
	}
}
