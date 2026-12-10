package authcontract

import (
	"errors"
	usecase_errors "github.com/Neratus/geoguide/internal/usecase"
	"github.com/Neratus/geoguide/internal/usecase/auth"
	"github.com/google/uuid"
	"testing"
	"time"
)

func TestPublicAuthErrors(t *testing.T) {
	for _, tt := range []struct {
		err    error
		status int
		code   string
	}{
		{usecase_errors.ErrInvalidCredentials, 401, "INVALID_CREDENTIALS"},
		{usecase_errors.ErrUserAlreadyExists, 409, "ACCOUNT_CONFLICT"},
		{usecase_errors.ErrTooManyAttempts, 429, "RATE_LIMITED"},
		{errors.New("private database details"), 503, "AUTH_UNAVAILABLE"},
	} {
		p := Public(tt.err)
		if p.Status != tt.status || p.Code != tt.code || p.Message == "private database details" {
			t.Fatalf("unexpected public error: %#v", p)
		}
	}
	issue := &auth.VerificationIssue{VerificationID: uuid.New(), ExpiresAt: time.Now().Add(time.Minute)}
	p := Public(&auth.VerificationRequiredError{Issue: issue})
	if p.Status != 403 || p.VerificationID == nil || *p.VerificationID != issue.VerificationID {
		t.Fatal("missing verification metadata")
	}
}
