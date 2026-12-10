package delivery

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestReadOnlyRouterGuard(t *testing.T) {
	e := NewReadOnlyRouter(nil, nil, nil, nil, func(context.Context) error { return nil })
	for _, tc := range []struct {
		method, path, auth string
		status             int
	}{
		{"POST", "/api/v1/auth/register", "", 403},
		{"POST", "/api/v2/graphql", "", 403},
		{"PATCH", "/api/v1/auth/profile", "", 403},
		{"DELETE", "/api/v1/trips/123", "", 403},
		{"GET", "/api/v1/auth/profile", "", 404},
		{"GET", "/api/v1/countries", "Bearer invalid", 403},
		{"GET", "/health", "", 200},
		{"HEAD", "/health", "", 200},
		{"GET", "/ready", "", 200},
	} {
		t.Run(tc.method+tc.path+tc.auth, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			if tc.auth != "" {
				req.Header.Set("Authorization", tc.auth)
			}
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, req)
			if rec.Code != tc.status {
				t.Fatalf("status=%d want %d body=%s", rec.Code, tc.status, rec.Body.String())
			}
			if rec.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("missing no-store")
			}
			if tc.status == 403 && !strings.Contains(rec.Body.String(), "READ_ONLY_INSTANCE") {
				t.Fatal("missing read-only error")
			}
		})
	}
}
func TestReadOnlyReadinessFailure(t *testing.T) {
	e := NewReadOnlyRouter(nil, nil, nil, nil, func(context.Context) error { return errors.New("unavailable") })
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ready", nil))
	if rec.Code != 503 {
		t.Fatalf("status=%d", rec.Code)
	}
}
func TestInstanceHeaders(t *testing.T) {
	t.Setenv("GEOGUIDE_INSTANCE", "web5-ro1")
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	req.Header.Set("X-GeoGuide-Instance", "forged")
	WithInstance(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }), "ro").ServeHTTP(rec, req)
	if rec.Header().Get("X-GeoGuide-Instance") != "web5-ro1" || rec.Header().Get("X-GeoGuide-Role") != "ro" {
		t.Fatal("invalid instance labels")
	}
}
