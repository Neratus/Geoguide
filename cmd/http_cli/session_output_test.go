package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func captureOutput(t *testing.T, run func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	previous := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = previous }()
	run()
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestSessionOutputDoesNotExposeToken(t *testing.T) {
	const sentinel = "test-access-token-not-a-real-credential"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/auth/login", "/api/v1/auth/2fa/verify":
			fmt.Fprintf(w, `{"id":"test-id","username":"test-user","token":%q}`, sentinel)
		case "/api/v1/auth/logout":
			if r.Header.Get("Authorization") != "Bearer "+sentinel {
				t.Error("session token not sent to logout")
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	c := NewHTTPCLI(server.URL)
	out := captureOutput(t, func() {
		c.cmdLogin([]string{"test-user", "unused-test-password"})
		c.cmdState()
		c.cmdVerify2FA([]string{"test-challenge", "000000"})
	})
	if strings.Contains(out, sentinel) || !strings.Contains(out, "(set)") || c.token != sentinel {
		t.Fatal("session output or stored state is incorrect")
	}
	captureOutput(t, c.cmdLogout)
	if c.token != "" {
		t.Fatal("logout did not clear session")
	}
}

func TestInvalidAuthResponseDoesNotExposeBody(t *testing.T) {
	const sentinel = "test-secret-not-a-real-credential"
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"malformed", http.StatusOK, `{"token":"` + sentinel + `"`},
		{"http_error", http.StatusBadRequest, `{"error":"` + sentinel + `"}`},
		{"missing_token", http.StatusOK, `{"unexpected":"` + sentinel + `"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(tc.status); fmt.Fprint(w, tc.body) }))
			defer server.Close()
			c := NewHTTPCLI(server.URL)
			out := captureOutput(t, func() {
				c.cmdLogin([]string{"test-user", "unused-test-password"})
				c.cmdVerify2FA([]string{"test-challenge", "000000"})
			})
			if strings.Contains(out, sentinel) || c.token != "" || !strings.Contains(out, "Error:") {
				t.Fatal("invalid authentication response exposed data or created a session")
			}
		})
	}
}
