package jwt

import (
	"errors"
	"time"

	"github.com/Neratus/geoguide/internal/pkg/security"
	jwtlib "github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

const AccessTTL = 15 * time.Minute
const accessIssuer = "geoguide"
const accessAudience = "geoguide-api"

var ErrInvalidAccessToken = errors.New("invalid access token")

type AccessClaims struct {
	SessionID   string `json:"sid"`
	Role        string `json:"role"`
	AuthVersion int64  `json:"auth_version"`
	Type        string `json:"type"`
	jwtlib.RegisteredClaims
}

type AccessSigner struct{ secret []byte }

func NewAccessSigner(secret []byte) (*AccessSigner, error) {
	if len(secret) < 32 {
		return nil, errors.New("JWT signing key must contain at least 32 bytes")
	}
	return &AccessSigner{secret: append([]byte(nil), secret...)}, nil
}

func validRole(role string) bool { return role == "USER" || role == "MODERATOR" || role == "ANALYST" }

func (s *AccessSigner) Sign(userID uuid.UUID, sessionID, role string, version int64, deadline time.Time) (string, time.Time, error) {
	now := time.Now().UTC().Truncate(time.Second)
	expires := now.Add(AccessTTL)
	if deadline.Before(expires) {
		expires = deadline.Truncate(time.Second)
	}
	if userID == uuid.Nil || !security.ValidSessionID(sessionID) || !validRole(role) || version < 1 || !expires.After(now) {
		return "", time.Time{}, ErrInvalidAccessToken
	}
	id, err := uuid.NewRandom()
	if err != nil {
		return "", time.Time{}, err
	}
	claims := AccessClaims{SessionID: sessionID, Role: role, AuthVersion: version, Type: "access", RegisteredClaims: jwtlib.RegisteredClaims{
		Issuer: accessIssuer, Audience: jwtlib.ClaimStrings{accessAudience}, Subject: userID.String(), ID: id.String(),
		IssuedAt: jwtlib.NewNumericDate(now), NotBefore: jwtlib.NewNumericDate(now), ExpiresAt: jwtlib.NewNumericDate(expires),
	}}
	signed, err := jwtlib.NewWithClaims(jwtlib.SigningMethodHS256, claims).SignedString(s.secret)
	return signed, expires, err
}

func (s *AccessSigner) Parse(raw string) (*AccessClaims, error) {
	if len(raw) == 0 || len(raw) > 4096 {
		return nil, ErrInvalidAccessToken
	}
	claims := &AccessClaims{}
	token, err := jwtlib.ParseWithClaims(raw, claims, func(t *jwtlib.Token) (interface{}, error) { return s.secret, nil },
		jwtlib.WithValidMethods([]string{"HS256"}), jwtlib.WithIssuer(accessIssuer), jwtlib.WithAudience(accessAudience),
		jwtlib.WithExpirationRequired(), jwtlib.WithIssuedAt())
	if err != nil || token == nil || !token.Valid {
		return nil, ErrInvalidAccessToken
	}
	uid, err := uuid.Parse(claims.Subject)
	jti, jtiErr := uuid.Parse(claims.ID)
	if err != nil || uid == uuid.Nil || jtiErr != nil || jti == uuid.Nil || claims.Type != "access" ||
		!security.ValidSessionID(claims.SessionID) || !validRole(claims.Role) || claims.AuthVersion < 1 ||
		claims.IssuedAt == nil || claims.NotBefore == nil || claims.ExpiresAt == nil ||
		!claims.NotBefore.Time.Equal(claims.IssuedAt.Time) || !claims.ExpiresAt.Time.After(claims.IssuedAt.Time) ||
		claims.ExpiresAt.Time.Sub(claims.IssuedAt.Time) > AccessTTL {
		return nil, ErrInvalidAccessToken
	}
	return claims, nil
}
