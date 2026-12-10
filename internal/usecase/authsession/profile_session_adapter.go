package authsession

import (
	"context"
	"encoding/json"

	"github.com/Neratus/geoguide/internal/domain"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
)

// ProfileSessionAdapter bridges the existing profile use cases until their
// token-based signatures are replaced with a trusted user ID. No legacy JWT is accepted.
type ProfileSessionAdapter struct {
	interfaces.SessionRepository
	Service *Service
}

func (a ProfileSessionAdapter) Get(ctx context.Context, token string, dest interface{}) error {
	session, err := a.Service.Authenticate(ctx, token)
	if err != nil {
		return err
	}
	if id, ok := dest.(*domain.UserID); ok {
		*id = domain.UserID(session.UserID)
		return nil
	}
	data, err := json.Marshal(session.UserID)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, dest)
}

func (a ProfileSessionAdapter) Exists(ctx context.Context, token string) bool {
	_, err := a.Service.Authenticate(ctx, token)
	return err == nil
}
