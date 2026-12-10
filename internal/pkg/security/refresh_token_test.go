package security

import (
	"strings"
	"testing"
)

func TestRefreshTokenRoundTrip(t *testing.T) {
	sid, err := NewSessionID()
	if err != nil {
		t.Fatal(err)
	}
	first, err := NewRefreshToken(sid)
	if err != nil {
		t.Fatal(err)
	}
	second, err := NewRefreshToken(sid)
	if err != nil {
		t.Fatal(err)
	}
	got, digest, err := ParseRefreshToken(first)
	if err != nil || got != sid || len(digest) != 64 {
		t.Fatal("invalid round trip")
	}
	_, secondDigest, err := ParseRefreshToken(second)
	if err != nil || first == second || digest == secondDigest {
		t.Fatal("duplicate refresh credential")
	}
}

func TestRefreshTokenRejectsMalformed(t *testing.T) {
	sid, err := NewSessionID()
	if err != nil {
		t.Fatal(err)
	}
	token, err := NewRefreshToken(sid)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", sid, token + "=", token + "\n", strings.Replace(token, ".", ":", 1), strings.Repeat("a", 66), "!" + token[1:]} {
		if _, _, err := ParseRefreshToken(bad); err == nil {
			t.Error("malformed credential accepted")
		}
	}
}
