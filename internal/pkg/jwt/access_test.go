package jwt

import (
	"bytes"
	"github.com/Neratus/geoguide/internal/pkg/security"
	jwtlib "github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"testing"
	"time"
)

func TestAccessSigner(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 32)
	signer, err := NewAccessSigner(key)
	if err != nil {
		t.Fatal(err)
	}
	sid, err := security.NewSessionID()
	if err != nil {
		t.Fatal(err)
	}
	uid := uuid.New()
	token, expires, err := signer.Sign(uid, sid, "USER", 1, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	claims, err := signer.Parse(token)
	if err != nil || claims.Subject != uid.String() || claims.SessionID != sid || !claims.ExpiresAt.Time.Equal(expires) {
		t.Fatal("valid access token rejected")
	}
	wrong, _ := NewAccessSigner(bytes.Repeat([]byte{8}, 32))
	if _, err := wrong.Parse(token); err == nil {
		t.Fatal("wrong key accepted")
	}
	for _, mutate := range []func(*AccessClaims){
		func(c *AccessClaims) { c.Type = "refresh" }, func(c *AccessClaims) { c.Issuer = "other" },
		func(c *AccessClaims) { c.Audience = jwtlib.ClaimStrings{"other"} }, func(c *AccessClaims) { c.ExpiresAt = nil },
		func(c *AccessClaims) { c.AuthVersion = 0 }, func(c *AccessClaims) { c.ExpiresAt = jwtlib.NewNumericDate(time.Now().Add(-time.Minute)) },
	} {
		changed := *claims
		mutate(&changed)
		raw, err := jwtlib.NewWithClaims(jwtlib.SigningMethodHS256, changed).SignedString(key)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := signer.Parse(raw); err == nil {
			t.Fatal("invalid claims accepted")
		}
	}
	raw, err := jwtlib.NewWithClaims(jwtlib.SigningMethodHS384, claims).SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := signer.Parse(raw); err == nil {
		t.Fatal("wrong algorithm accepted")
	}
}
