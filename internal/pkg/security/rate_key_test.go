package security

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"
)

func TestAuthRateKey(t *testing.T) {
	enc := func(value byte) string { return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{value}, 32)) }
	key, err := NewAuthRateKey(enc(1), enc(2), enc(3))
	if err != nil {
		t.Fatal(err)
	}
	email := "test@example.com"
	first := key.Key("register", email)
	if first != key.Key("register", email) || strings.Contains(first, email) || first == key.Key("verify", email) || first == key.Key("register", "other@example.com") {
		t.Fatal("invalid rate key separation")
	}
	if _, err := NewAuthRateKey(enc(1), enc(1), enc(3)); err == nil {
		t.Fatal("reused key accepted")
	}
	if _, err := NewAuthRateKey("invalid", enc(2), enc(3)); err == nil {
		t.Fatal("invalid key accepted")
	}
}
