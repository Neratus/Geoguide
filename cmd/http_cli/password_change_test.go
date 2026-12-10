package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPasswordChangeCLI(t *testing.T) {
	proof := strings.Repeat("q", 43)
	for _, mode := range []string{"due", "due_after_2fa", "voluntary"} {
		t.Run(mode, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				switch r.URL.Path {
				case "/api/v1/auth/login":
					switch mode {
					case "due":
						fmt.Fprintf(w, `{"requiresPasswordChange":true,"passwordChangeProof":%q}`, proof)
					case "due_after_2fa":
						fmt.Fprint(w, `{"requiresTwoFactor":true,"challengeId":"login-challenge"}`)
					default:
						fmt.Fprint(w, `{"token":"test-bearer"}`)
					}
				case "/api/v1/auth/2fa/verify":
					fmt.Fprintf(w, `{"requiresPasswordChange":true,"passwordChangeProof":%q}`, proof)
				case "/api/v1/auth/password/change/start":
					if r.Header.Get("Authorization") != "Bearer test-bearer" {
						t.Error("missing bearer")
					}
					fmt.Fprint(w, `{"requiresTwoFactor":true,"challengeId":"change-challenge"}`)
				case "/api/v1/auth/password/change/verify":
					if r.Header.Get("Authorization") != "Bearer test-bearer" {
						t.Error("missing bearer")
					}
					fmt.Fprintf(w, `{"passwordChangeProof":%q}`, proof)
				case "/api/v1/auth/password/change":
					want := ""
					if mode == "voluntary" {
						want = "Bearer test-bearer"
					}
					if r.Header.Get("Authorization") != want {
						t.Error("incorrect bearer for intent")
					}
					var body map[string]string
					if json.NewDecoder(r.Body).Decode(&body) != nil || body["passwordChangeProof"] != proof || body["newPassword"] != "test-new-password" {
						t.Error("wrong completion payload")
					}
					w.WriteHeader(http.StatusNoContent)
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()
			c := NewHTTPCLI(server.URL)
			output := captureOutput(t, func() {
				c.cmdLogin([]string{"test-user", "test-old-password"})
				if mode == "due_after_2fa" {
					c.cmdVerify2FA([]string{"login-challenge", "012345"})
				}
				if mode == "voluntary" {
					c.cmdPasswordChangeStart([]string{"test-old-password"})
					c.cmdPasswordChangeVerify([]string{"012345"})
				}
				if c.passwordProof != proof {
					t.Error("proof not retained in memory")
				}
				c.cmdState()
				c.cmdPasswordChange([]string{"test-new-password"})
			})
			if c.passwordProof != "" || c.passwordChallenge != "" || c.token != "" {
				t.Fatal("state not cleared")
			}
			for _, secret := range []string{proof, "test-bearer", "test-new-password", "test-old-password", "012345", "change-challenge"} {
				if strings.Contains(output, secret) {
					t.Fatal("secret exposed")
				}
			}
			expected := 2
			if mode == "due_after_2fa" {
				expected = 3
			}
			if mode == "voluntary" {
				expected = 4
			}
			if calls != expected {
				t.Fatal("unexpected number of requests")
			}
		})
	}
}
