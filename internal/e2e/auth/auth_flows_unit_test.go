package authbdd

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func syntheticResponse(t *testing.T, status int, body string) authResponse {
	t.Helper()
	r := authResponse{Status: status}
	if err := json.Unmarshal([]byte(body), &r.Body); err != nil {
		t.Fatal("invalid synthetic response")
	}
	return r
}

func TestFlowRejectContract(t *testing.T) {
	good := `{"error":"invalid identifier or password","code":"INVALID_CREDENTIALS"}`
	cases := []struct {
		name   string
		status int
		body   string
		valid  bool
	}{
		{"generic rejection", 401, good, true},
		{"server error", 503, good, false},
		{"success", 200, good, false},
		{"wrong error", 401, `{"error":"invalid identifier or password","code":"INVALID_SECOND_FACTOR"}`, false},
		{"identity disclosure", 401, `{"error":"invalid identifier or password","code":"INVALID_CREDENTIALS","id":"fixture"}`, false},
		{"unexpected challenge", 401, `{"error":"invalid identifier or password","code":"INVALID_CREDENTIALS","challengeId":"fixture"}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := syntheticResponse(t, tc.status, tc.body)
			if (r.rejectedWith("INVALID_CREDENTIALS") == nil) != tc.valid {
				t.Fatal("wrong rejection verdict")
			}
		})
	}
	r := syntheticResponse(t, 401, good)
	r.IssuedRefresh = true
	if r.rejectedWith("INVALID_CREDENTIALS") == nil {
		t.Fatal("rejection accepted with refresh issuance")
	}
}

func TestFlowDifferentOTP(t *testing.T) {
	for _, old := range []string{"000000", "999999", "001234"} {
		got, err := differentOTP(old)
		if err != nil || len(got) != 6 || got == old {
			t.Fatal("wrong OTP mutation")
		}
	}
	for _, bad := range []string{"", "12345", "abcd12"} {
		if _, err := differentOTP(bad); err == nil {
			t.Fatal("invalid OTP accepted")
		}
	}
}

func TestFlowRecoveryContract(t *testing.T) {
	good := `{"message":"If the account is eligible, recovery instructions will be sent","verificationId":"fixture-id"}`
	r := syntheticResponse(t, 202, good)
	if err := r.acceptedRecovery(); err != nil {
		t.Fatal(err)
	}
	r.Status = 200
	if r.acceptedRecovery() == nil {
		t.Fatal("wrong recovery status accepted")
	}
	r.Status = 202
	r.Body["eligible"] = json.RawMessage(`true`)
	if r.acceptedRecovery() == nil {
		t.Fatal("eligibility disclosure accepted")
	}
}

func TestFlowRevokedCredentialsAreSent(t *testing.T) {
	var profileCalls, refreshCalls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case authPath + "/profile":
			profileCalls++
			if r.Header.Get("Authorization") != "Bearer synthetic-access" {
				t.Error("saved access credential not sent")
			}
		case authPath + "/refresh":
			refreshCalls++
			c, err := r.Cookie(refreshName)
			if err != nil || c.Value != "synthetic-refresh" || r.Header.Get("X-GeoGuide-CSRF") != "1" {
				t.Error("saved refresh credential not sent with valid CSRF")
			}
			http.SetCookie(w, &http.Cookie{Name: refreshName, Path: authPath, MaxAge: -1})
		default:
			t.Error("unexpected request path")
		}
		w.WriteHeader(401)
		fmt.Fprint(w, `{"message":"revoked"}`)
	}))
	defer server.Close()
	c, err := newAuthClient(server.URL, "http://allowed")
	if err != nil {
		t.Fatal(err)
	}
	defer c.http.CloseIdleConnections()
	s := &scenarioState{}
	if err = s.assertRevoked(context.Background(), c, sessionCredentials{Access: "synthetic-access", Refresh: "synthetic-refresh"}); err != nil {
		t.Fatal(err)
	}
	if profileCalls != 1 || refreshCalls != 1 {
		t.Fatal("revocation assertion did not send both credentials")
	}
}
