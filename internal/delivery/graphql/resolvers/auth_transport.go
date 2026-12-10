package resolvers

import (
	"context"
	"errors"
	"sync"

	"github.com/Neratus/geoguide/internal/delivery/authcontract"
	"github.com/Neratus/geoguide/internal/usecase/authsession"
	"github.com/vektah/gqlparser/v2/gqlerror"
)

type sessionTransportKey struct{}

type SessionTransport struct {
	SetCookie   func(authsession.Tokens) error
	ClearCookie func()
	UserAgent   string
	mu          sync.Mutex
	used        bool
}

func WithSessionTransport(ctx context.Context, t *SessionTransport) context.Context {
	return context.WithValue(ctx, sessionTransportKey{}, t)
}

// Do not permit multiple cookie-changing mutations in one GraphQL operation.
func beginSessionMutation(ctx context.Context) (*SessionTransport, error) {
	t, ok := ctx.Value(sessionTransportKey{}).(*SessionTransport)
	if !ok || t == nil || t.SetCookie == nil || t.ClearCookie == nil {
		return nil, errors.New("session mutation requires JSON POST")
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.used {
		return nil, errors.New("only one session mutation per request")
	}
	t.used = true
	return t, nil
}

func graphAuthError(err error) error {
	public := authcontract.Public(err)
	extensions := map[string]interface{}{"code": public.Code, "httpStatus": public.Status}
	if public.VerificationID != nil {
		extensions["verificationId"] = public.VerificationID
		extensions["expiresAt"] = public.ExpiresAt
		extensions["resendAfter"] = public.ResendAfter
	}
	return &gqlerror.Error{Message: public.Message, Extensions: extensions}
}

func graphAccessError(code string) error {
	message := "forbidden"
	if code == "UNAUTHENTICATED" {
		message = "unauthenticated"
	}
	return &gqlerror.Error{Message: message, Extensions: map[string]interface{}{"code": code}}
}
