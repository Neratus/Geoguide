package authsession

import (
	"context"
	"errors"
	"time"

	"github.com/Neratus/geoguide/internal/domain/interfaces"
	"github.com/Neratus/geoguide/internal/pkg/jwt"
	"github.com/Neratus/geoguide/internal/pkg/security"
	"github.com/google/uuid"
)

const RefreshTTL = 7 * 24 * time.Hour

var ErrUnauthorized = errors.New("session authorization rejected")

type Tokens struct {
	AccessToken      string
	RefreshToken     string `json:"-"`
	AccessExpiresAt  time.Time
	SessionExpiresAt time.Time
}

type Service struct {
	sessions        interfaces.AuthSessionRepository
	accounts        interfaces.AuthAccountReader
	signer          *jwt.AccessSigner
	passwordPolicy  PasswordPolicy
	passwordChanges interfaces.PasswordChangeRepository
}

func New(sessions interfaces.AuthSessionRepository, accounts interfaces.AuthAccountReader, signer *jwt.AccessSigner) (*Service, error) {
	if sessions == nil || accounts == nil || signer == nil {
		return nil, errors.New("missing session service dependency")
	}
	return &Service{sessions: sessions, accounts: accounts, signer: signer}, nil
}

// NewWithPasswordPolicy is used when the transport supports restricted password change.
// Existing callers of New retain the disabled policy until that flow is wired.
func NewWithPasswordPolicy(sessions interfaces.AuthSessionRepository, accounts interfaces.AuthAccountReader, signer *jwt.AccessSigner, changes interfaces.PasswordChangeRepository, policy PasswordPolicy) (*Service, error) {
	s, err := New(sessions, accounts, signer)
	if err != nil {
		return nil, err
	}
	if changes == nil {
		return nil, errors.New("missing password change repository")
	}
	s.passwordChanges, s.passwordPolicy = changes, policy
	return s, nil
}

// Read the authoritative state before checking the password. Carry the version into a 2FA challenge if required.
func (s *Service) Account(ctx context.Context, id uuid.UUID) (interfaces.AuthAccountState, error) {
	return s.accounts.GetAuthAccount(ctx, id)
}

// Issue may only be called by trusted use cases after password verification and, where required, 2FA.
// verifiedVersion must come from the state associated with the completed authentication proof.
func (s *Service) Issue(ctx context.Context, id uuid.UUID, verifiedVersion int64, secondFactorVerified bool) (Tokens, error) {
	state, err := s.accounts.GetAuthAccount(ctx, id)
	if err != nil {
		return Tokens{}, err
	}
	if state.UserID != id || !eligible(state) || state.AuthVersion != verifiedVersion || (state.FactorMethod() != "none" && !secondFactorVerified) {
		return Tokens{}, ErrUnauthorized
	}
	if s.passwordPolicy.Due(state.PasswordChangedAt, time.Now()) {
		return Tokens{}, ErrPasswordChangeRequired
	}
	sid, err := security.NewSessionID()
	if err != nil {
		return Tokens{}, err
	}
	session := interfaces.AuthSession{ID: sid, UserID: id, Role: state.Role, AuthVersion: state.AuthVersion, ExpiresAt: time.Now().UTC().Add(RefreshTTL).Truncate(time.Second)}
	tokens, digest, err := s.makeTokens(session)
	if err != nil {
		return Tokens{}, err
	}
	if err := s.sessions.CreateAuthSession(ctx, session, digest); err != nil {
		return Tokens{}, err
	}
	return tokens, nil
}

func (s *Service) Refresh(ctx context.Context, refreshToken string) (Tokens, error) {
	sid, oldDigest, err := security.ParseRefreshToken(refreshToken)
	if err != nil {
		return Tokens{}, ErrUnauthorized
	}
	session, err := s.sessions.GetAuthSession(ctx, sid)
	if err != nil {
		return Tokens{}, err
	}
	if err := s.checkAccount(ctx, session); err != nil {
		return Tokens{}, err
	}
	tokens, newDigest, err := s.makeTokens(session)
	if err != nil {
		return Tokens{}, err
	}
	if err := s.sessions.RotateAuthSession(ctx, sid, oldDigest, newDigest); err != nil {
		return Tokens{}, err
	}
	return tokens, nil
}

func (s *Service) Authenticate(ctx context.Context, raw string) (interfaces.AuthSession, error) {
	claims, err := s.signer.Parse(raw)
	if err != nil {
		return interfaces.AuthSession{}, ErrUnauthorized
	}
	session, err := s.sessions.GetAuthSession(ctx, claims.SessionID)
	if err != nil {
		return interfaces.AuthSession{}, err
	}
	if session.UserID.String() != claims.Subject || session.Role != claims.Role || session.AuthVersion != claims.AuthVersion {
		return interfaces.AuthSession{}, ErrUnauthorized
	}
	if err := s.checkAccount(ctx, session); err != nil {
		return interfaces.AuthSession{}, err
	}
	return session, nil
}

func (s *Service) Logout(ctx context.Context, accessToken string) error {
	claims, err := s.signer.Parse(accessToken)
	if err != nil {
		return ErrUnauthorized
	}
	// Revocation is idempotent and does not depend on PostgreSQL availability.
	return s.sessions.RevokeAuthSession(ctx, claims.SessionID)
}

func (s *Service) checkAccount(ctx context.Context, session interfaces.AuthSession) error {
	if !session.ExpiresAt.After(time.Now()) {
		return ErrUnauthorized
	}
	state, err := s.accounts.GetAuthAccount(ctx, session.UserID)
	if err != nil {
		return err
	}
	if !eligible(state) || state.UserID != session.UserID || state.Role != session.Role || state.AuthVersion != session.AuthVersion {
		return ErrUnauthorized
	}
	if s.passwordPolicy.Due(state.PasswordChangedAt, time.Now()) {
		return ErrPasswordChangeRequired
	}
	return nil
}

func eligible(state interfaces.AuthAccountState) bool {
	return state.UserID != uuid.Nil && state.EmailVerified && !state.Blocked && state.AuthVersion > 0 && state.MeetsFactorPolicy()
}

func (s *Service) makeTokens(session interfaces.AuthSession) (Tokens, string, error) {
	refresh, err := security.NewRefreshToken(session.ID)
	if err != nil {
		return Tokens{}, "", err
	}
	_, digest, err := security.ParseRefreshToken(refresh)
	if err != nil {
		return Tokens{}, "", err
	}
	access, expires, err := s.signer.Sign(session.UserID, session.ID, session.Role, session.AuthVersion, session.ExpiresAt)
	if err != nil {
		return Tokens{}, "", err
	}
	return Tokens{AccessToken: access, RefreshToken: refresh, AccessExpiresAt: expires, SessionExpiresAt: session.ExpiresAt}, digest, nil
}

// LogoutWithRefresh is used by a CSRF-protected HTTP logout when the access token has expired.
func (s *Service) LogoutWithRefresh(ctx context.Context, token string) error {
	sid, digest, err := security.ParseRefreshToken(token)
	if err != nil {
		return ErrUnauthorized
	}
	return s.sessions.RevokeByRefreshDigest(ctx, sid, digest)
}
