package security

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"encoding/base32"
	"encoding/base64"
	"errors"
	"os"
	"regexp"
	"strings"

	"github.com/google/uuid"
)

const (
	TOTPKeysEnv        = "GEOGUIDE_AUTH_TOTP_KEYS"
	TOTPActiveKeyEnv   = "GEOGUIDE_AUTH_TOTP_ACTIVE_KEY"
	totpEnvelopePrefix = "totp:v1:"
)

var ErrTOTPSecret = errors.New("TOTP secret encryption or key configuration invalid")
var totpKeyID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)

// TOTPKeyring is immutable after construction. The active key encrypts new
// secrets; all configured keys may decrypt existing envelopes.
type TOTPKeyring struct {
	active string
	keys   map[string]cipher.AEAD
}

// LoadTOTPKeyring requires independent 256-bit keys. The environment format is
// id:standard-base64[,id:standard-base64]. Never include input in errors.
func LoadTOTPKeyring(jwt, otp, outbox, rate string) (*TOTPKeyring, error) {
	forbidden := [][]byte{[]byte(jwt)}
	for _, value := range []string{otp, outbox, rate} {
		if key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(value)); err == nil {
			forbidden = append(forbidden, key)
		}
	}
	return newTOTPKeyring(os.Getenv(TOTPActiveKeyEnv), os.Getenv(TOTPKeysEnv), forbidden)
}

func newTOTPKeyring(active, encoded string, forbidden [][]byte) (*TOTPKeyring, error) {
	if !totpKeyID.MatchString(active) || len(encoded) > 4096 {
		return nil, ErrTOTPSecret
	}
	ring := &TOTPKeyring{active: active, keys: make(map[string]cipher.AEAD)}
	for _, entry := range strings.Split(encoded, ",") {
		id, value, ok := strings.Cut(entry, ":")
		if !ok || !totpKeyID.MatchString(id) || ring.keys[id] != nil {
			return nil, ErrTOTPSecret
		}
		key, err := base64.StdEncoding.Strict().DecodeString(value)
		if err != nil || len(key) != 32 {
			return nil, ErrTOTPSecret
		}
		for _, other := range forbidden {
			if hmac.Equal(key, other) || hmac.Equal([]byte(value), other) {
				return nil, ErrTOTPSecret
			}
		}
		forbidden = append(forbidden, key, []byte(value))
		block, err := aes.NewCipher(key)
		if err != nil {
			return nil, ErrTOTPSecret
		}
		aead, err := cipher.NewGCM(block)
		if err != nil {
			return nil, ErrTOTPSecret
		}
		ring.keys[id] = aead
	}
	if ring.keys[active] == nil {
		return nil, ErrTOTPSecret
	}
	return ring, nil
}

func normalizeTOTPSecret(secret string) (string, error) {
	secret = strings.TrimRight(strings.ToUpper(strings.TrimSpace(secret)), "=")
	if len(secret) > 256 {
		return "", ErrTOTPSecret
	}
	raw, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	if err != nil || len(raw) < 10 || base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw) != secret {
		return "", ErrTOTPSecret
	}
	return secret, nil
}

func totpAAD(user uuid.UUID, id string) []byte {
	aad := []byte("geoguide:totp-secret:v1:" + id + ":")
	return append(aad, user[:]...)
}

func (k *TOTPKeyring) Encrypt(user uuid.UUID, secret string) (string, error) {
	if k == nil || user == uuid.Nil {
		return "", ErrTOTPSecret
	}
	secret, err := normalizeTOTPSecret(secret)
	if err != nil {
		return "", err
	}
	aead := k.keys[k.active]
	if aead == nil {
		return "", ErrTOTPSecret
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", ErrTOTPSecret
	}
	payload := aead.Seal(nonce, nonce, []byte(secret), totpAAD(user, k.active))
	return totpEnvelopePrefix + k.active + ":" + base64.RawURLEncoding.EncodeToString(payload), nil
}

func (k *TOTPKeyring) Decrypt(user uuid.UUID, envelope string) (string, error) {
	if k == nil || user == uuid.Nil || len(envelope) > 512 || !strings.HasPrefix(envelope, totpEnvelopePrefix) {
		return "", ErrTOTPSecret
	}
	id, encoded, ok := strings.Cut(strings.TrimPrefix(envelope, totpEnvelopePrefix), ":")
	aead := k.keys[id]
	if !ok || aead == nil {
		return "", ErrTOTPSecret
	}
	payload, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil || len(payload) < aead.NonceSize()+aead.Overhead() {
		return "", ErrTOTPSecret
	}
	n := aead.NonceSize()
	raw, err := aead.Open(nil, payload[:n], payload[n:], totpAAD(user, id))
	if err != nil {
		return "", ErrTOTPSecret
	}
	return normalizeTOTPSecret(string(raw))
}

// Rekey is maintenance-only. Normal authentication never accepts plaintext.
// A malformed or unknown encrypted envelope must not fall back to plaintext.
func (k *TOTPKeyring) Rekey(user uuid.UUID, stored string) (string, error) {
	if k == nil {
		return "", ErrTOTPSecret
	}
	if strings.HasPrefix(stored, "totp:") {
		secret, err := k.Decrypt(user, stored)
		if err != nil {
			return "", err
		}
		if strings.HasPrefix(stored, totpEnvelopePrefix+k.active+":") {
			return stored, nil
		}
		return k.Encrypt(user, secret)
	}
	return k.Encrypt(user, stored)
}
