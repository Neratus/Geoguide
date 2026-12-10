package security

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// Synthetic test keys, not deployment credentials.
func testTOTPKey(b byte) string {
	return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{b}, 32))
}

func TestTOTPKeyringRoundTripAndBinding(t *testing.T) {
	ring, err := newTOTPKeyring("old", "old:"+testTOTPKey(1), nil)
	if err != nil {
		t.Fatal(err)
	}
	user := uuid.New()
	const secret = "JBSWY3DPEHPK3PXP"
	first, err := ring.Encrypt(user, secret)
	if err != nil {
		t.Fatal(err)
	}
	second, err := ring.Encrypt(user, secret)
	if err != nil {
		t.Fatal(err)
	}
	if first == second || first == secret || !strings.HasPrefix(first, "totp:v1:old:") {
		t.Fatal("invalid encrypted envelope or repeated nonce")
	}
	got, err := ring.Decrypt(user, first)
	if err != nil || got != secret {
		t.Fatal("round trip failed")
	}
	if _, err := ring.Decrypt(uuid.New(), first); err == nil {
		t.Fatal("cross-user ciphertext accepted")
	}
	if _, err := ring.Decrypt(user, secret); err == nil {
		t.Fatal("plaintext accepted during authentication")
	}
	parts := strings.Split(first, ":")
	raw, err := base64.RawURLEncoding.DecodeString(parts[3])
	if err != nil {
		t.Fatal(err)
	}
	raw[len(raw)-1] ^= 1
	parts[3] = base64.RawURLEncoding.EncodeToString(raw)
	if _, err := ring.Decrypt(user, strings.Join(parts, ":")); err == nil {
		t.Fatal("tampered ciphertext accepted")
	}
}

func TestTOTPKeyringRotation(t *testing.T) {
	old, err := newTOTPKeyring("old", "old:"+testTOTPKey(1), nil)
	if err != nil {
		t.Fatal(err)
	}
	both, err := newTOTPKeyring("new", "old:"+testTOTPKey(1)+",new:"+testTOTPKey(2), nil)
	if err != nil {
		t.Fatal(err)
	}
	newOnly, err := newTOTPKeyring("new", "new:"+testTOTPKey(2), nil)
	if err != nil {
		t.Fatal(err)
	}
	id := uuid.New()
	const secret = "JBSWY3DPEHPK3PXP"
	stored, err := old.Encrypt(id, secret)
	if err != nil {
		t.Fatal(err)
	}
	migrated, err := both.Rekey(id, stored)
	if err != nil || !strings.HasPrefix(migrated, "totp:v1:new:") {
		t.Fatal("rotation failed")
	}
	if got, err := newOnly.Decrypt(id, migrated); err != nil || got != secret {
		t.Fatal("rotated secret failed to decrypt")
	}
	if _, err := newOnly.Decrypt(id, stored); err == nil {
		t.Fatal("unknown old key accepted")
	}
	if got, err := both.Rekey(id, migrated); err != nil || got != migrated {
		t.Fatal("active-key rekey is not idempotent")
	}
	if got, err := both.Rekey(id, secret); err != nil || !strings.HasPrefix(got, "totp:v1:new:") {
		t.Fatal("legacy conversion failed")
	}
	if _, err := both.Rekey(id, "totp:v1:unknown:invalid"); err == nil {
		t.Fatal("malformed envelope accepted as plaintext")
	}
}

func TestTOTPKeyringRejectsInvalidConfiguration(t *testing.T) {
	for _, tc := range []struct{ active, keys string }{
		{"", ""}, {"unknown", "old:" + testTOTPKey(1)}, {"old", "old:AAAA"},
		{"old", "old:" + testTOTPKey(1) + ",old:" + testTOTPKey(2)},
		{"old", "old:" + testTOTPKey(1) + ",new:" + testTOTPKey(1)},
	} {
		if _, err := newTOTPKeyring(tc.active, tc.keys, nil); err == nil {
			t.Fatal("invalid keyring accepted")
		}
	}
	if _, err := newTOTPKeyring("old", "old:"+testTOTPKey(1), [][]byte{bytes.Repeat([]byte{1}, 32)}); err == nil {
		t.Fatal("key reuse accepted")
	}
}
