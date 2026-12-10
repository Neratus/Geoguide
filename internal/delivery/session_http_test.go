package delivery

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/labstack/echo/v4"
)

func TestSessionHTTPPolicy(t *testing.T) {
	for _, tc := range []struct {
		origin, secure string
		valid          bool
	}{
		{"http://localhost", "false", true},
		{"https://guide.example", "true", true},
		{"http://guide.example", "false", false},
		{"https://guide.example", "false", false},
		{"http://localhost", "true", false},
		{"https://guide.example/path", "true", false},
		{"*", "true", false},
		{"", "true", false},
	} {
		_, err := NewSessionHTTPPolicy(tc.origin, tc.secure)
		if (err == nil) != tc.valid {
			t.Errorf("unexpected result for %q / %q: %v", tc.origin, tc.secure, err)
		}
	}
}

func TestSessionCSRFCookie(t *testing.T) {
	p, err := NewSessionHTTPPolicy("https://guide.example", "true")
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/refresh", nil)
	rec := httptest.NewRecorder()
	c := echo.New().NewContext(req, rec)
	c.Set(sessionPolicyKey, p)
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set("X-GeoGuide-CSRF", "1")
	if checkAuthOrigin(c, true) == nil {
		t.Fatal("untrusted origin accepted")
	}
	req.Header.Set("Origin", "https://guide.example")
	req.Header.Del("X-GeoGuide-CSRF")
	if checkAuthOrigin(c, true) == nil {
		t.Fatal("missing CSRF header accepted")
	}
	req.Header.Set("X-GeoGuide-CSRF", "1")
	if err := checkAuthOrigin(c, true); err != nil {
		t.Fatal(err)
	}
	if err := setRefreshCookie(c, "test-refresh-token", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].HttpOnly || !cookies[0].Secure || cookies[0].SameSite != http.SameSiteStrictMode || cookies[0].Path != refreshCookiePath || cookies[0].Domain != "" {
		t.Fatal("incorrect refresh cookie settings")
	}
}

func TestAPICachePolicy(t *testing.T) {
	p, err := NewSessionHTTPPolicy("https://guide.example", "true")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/v1/auth/login", "/api/v1/trips", "/api/v1/places", "/api/v2/graphql", "/health", "/assets/index.js"} {
		rec := httptest.NewRecorder()
		c := echo.New().NewContext(httptest.NewRequest(http.MethodGet, path, nil), rec)
		if err := p.middleware(func(c echo.Context) error { return c.NoContent(http.StatusOK) })(c); err != nil {
			t.Fatal(err)
		}
		want := ""
		if len(path) >= 5 && path[:5] == "/api/" {
			want = "no-store"
		}
		if got := rec.Header().Get("Cache-Control"); got != want {
			t.Errorf("%s: cache policy %q, want %q", path, got, want)
		}
	}
}
