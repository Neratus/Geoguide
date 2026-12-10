package resolvers

import (
	"context"
	"github.com/Neratus/geoguide/internal/usecase/authsession"
	"testing"
)

func TestSessionMutationTransport(t *testing.T) {
	if _, err := beginSessionMutation(context.Background()); err == nil {
		t.Fatal("transport required")
	}
	tr := &SessionTransport{SetCookie: func(authsession.Tokens) error { return nil }, ClearCookie: func() {}}
	ctx := WithSessionTransport(context.Background(), tr)
	if _, err := beginSessionMutation(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := beginSessionMutation(ctx); err == nil {
		t.Fatal("duplicate session mutation accepted")
	}
}
