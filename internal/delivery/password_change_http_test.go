package delivery

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Neratus/geoguide/internal/domain/interfaces"
	"github.com/Neratus/geoguide/internal/usecase/auth"
	"github.com/Neratus/geoguide/internal/usecase/authsession"
	"github.com/labstack/echo/v4"
)

type passwordChangeTransportStub struct {
	proof               authsession.PasswordChangeProof
	challenge           string
	bearer, value, code string
	calls               int
	err                 error
}

func (s *passwordChangeTransportStub) Start(_ context.Context, bearer, password string) (auth.PasswordChangeStart, error) {
	s.calls++
	s.bearer, s.value = bearer, password
	if s.challenge != "" {
		return auth.PasswordChangeStart{ChallengeID: s.challenge}, s.err
	}
	return auth.PasswordChangeStart{Proof: &s.proof}, s.err
}
func (s *passwordChangeTransportStub) VerifyFactor(_ context.Context, bearer, challenge, code string) (authsession.PasswordChangeProof, error) {
	s.calls++
	s.bearer, s.value, s.code = bearer, challenge, code
	return s.proof, s.err
}
func (s *passwordChangeTransportStub) Complete(_ context.Context, bearer, proof, password string) error {
	s.calls++
	s.bearer, s.value, s.code = bearer, proof, password
	return s.err
}

func passwordChangeTestContext(t *testing.T, path, body, bearer, origin string) (echo.Context, *httptest.ResponseRecorder) {
	t.Helper()
	p, err := NewSessionHTTPPolicy("http://localhost", "false")
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", bearer)
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	rec := httptest.NewRecorder()
	e := echo.New()
	c := e.NewContext(req, rec)
	c.Set(sessionPolicyKey, p)
	return c, rec
}

func TestPasswordChangeHTTPContinuation(t *testing.T) {
	proof := authsession.PasswordChangeProof{Secret: strings.Repeat("a", 43), ExpiresAt: time.Now().Add(5 * time.Minute)}
	c, rec := passwordChangeTestContext(t, "/api/v1/auth/login", "{}", "", "")
	if err := duePasswordResponse(c, proof.Secret, proof.ExpiresAt); err != nil {
		t.Fatal(err)
	}
	var result map[string]interface{}
	if json.Unmarshal(rec.Body.Bytes(), &result) != nil {
		t.Fatal("invalid response")
	}
	if rec.Code != 200 || result["requiresPasswordChange"] != true || result["passwordChangeProof"] != proof.Secret || result["requiresTwoFactor"] != false {
		t.Fatal("missing due continuation")
	}
	if _, ok := result["token"]; ok {
		t.Fatal("due response must not contain access token")
	}
	if _, ok := result["refreshToken"]; ok {
		t.Fatal("due response must not contain refresh token")
	}
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == refreshCookieName && (cookie.Value != "" || cookie.MaxAge >= 0) {
			t.Fatal("issued a refresh cookie")
		}
	}
	if !sessionRejected(authsession.ErrPasswordChangeRequired) {
		t.Fatal("expired password must reject refresh")
	}
}

func TestPasswordChangeHTTPDispatch(t *testing.T) {
	proof := authsession.PasswordChangeProof{Secret: strings.Repeat("a", 43), ExpiresAt: time.Now().Add(5 * time.Minute)}
	stub := &passwordChangeTransportStub{proof: proof, challenge: "challenge"}
	srv := &Server{passwordChangeUC: stub}
	c, rec := passwordChangeTestContext(t, "/api/v1/auth/password/change/start", `{"currentPassword":"test-current-password"}`, "Bearer test-access", "http://localhost")
	if err := srv.StartPasswordChange(c); err != nil {
		t.Fatal(err)
	}
	if rec.Code != 200 || stub.calls != 1 || stub.bearer != "test-access" || stub.value != "test-current-password" || strings.Contains(rec.Body.String(), "passwordChangeProof") {
		t.Fatal("incorrect challenge continuation")
	}
	c, rec = passwordChangeTestContext(t, "/api/v1/auth/password/change/verify", `{"challengeId":"challenge","code":"012345"}`, "Bearer test-access", "http://localhost")
	if err := srv.VerifyPasswordChangeFactor(c); err != nil {
		t.Fatal(err)
	}
	if rec.Code != 200 || stub.calls != 2 || stub.bearer != "test-access" || stub.value != "challenge" || stub.code != "012345" || !strings.Contains(rec.Body.String(), "passwordChangeProof") || len(rec.Result().Cookies()) != 0 {
		t.Fatal("incorrect proof continuation")
	}
	body := `{"passwordChangeProof":"` + proof.Secret + `","newPassword":"test-new-password"}`
	for _, header := range []string{"", "Bearer test-access"} {
		c, rec = passwordChangeTestContext(t, "/api/v1/auth/password/change", body, header, "http://localhost")
		if err := srv.CompletePasswordChange(c); err != nil {
			t.Fatal(err)
		}
		if rec.Code != 204 || rec.Body.Len() != 0 || stub.bearer != strings.TrimPrefix(header, "Bearer ") || stub.value != proof.Secret || stub.code != "test-new-password" {
			t.Fatal("incorrect completion")
		}
		cookies := rec.Result().Cookies()
		if len(cookies) != 1 || cookies[0].Name != refreshCookieName || cookies[0].MaxAge >= 0 || cookies[0].Value != "" {
			t.Fatal("refresh cookie must be deleted")
		}
	}
	stub.err = interfaces.ErrPasswordChangeProof
	c, rec = passwordChangeTestContext(t, "/api/v1/auth/password/change", body, "", "")
	if err := srv.CompletePasswordChange(c); err != nil {
		t.Fatal(err)
	}
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "INVALID_PASSWORD_CHANGE_PROOF") || len(rec.Result().Cookies()) != 0 {
		t.Fatal("incorrect invalid-proof response")
	}
}

func TestPasswordChangeHTTPRejectsInvalidRequests(t *testing.T) {
	stub := &passwordChangeTransportStub{}
	srv := &Server{passwordChangeUC: stub}
	for _, tc := range []struct {
		header, origin, body string
		handler              echo.HandlerFunc
		status               int
	}{
		{"", "", `{"currentPassword":"test"}`, srv.StartPasswordChange, 401},
		{"Basic x", "", `{}`, srv.CompletePasswordChange, 401},
		{"", "https://evil.example", `{}`, srv.CompletePasswordChange, 403},
		{"", "", `{"passwordChangeProof":"test","newPassword":"test","userId":"injected"}`, srv.CompletePasswordChange, 400},
	} {
		c, _ := passwordChangeTestContext(t, "/api/v1/auth/password/change", tc.body, tc.header, tc.origin)
		err := tc.handler(c)
		he, ok := err.(*echo.HTTPError)
		if !ok || he.Code != tc.status {
			t.Fatalf("expected HTTP %d", tc.status)
		}
	}
	if stub.calls != 0 {
		t.Fatal("rejected requests reached use case")
	}
}
