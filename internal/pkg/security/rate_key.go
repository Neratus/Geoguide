package security

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
)

type AuthRateKey struct{ key [32]byte }

func NewAuthRateKey(encoded, otpKey, outboxKey string) (*AuthRateKey, error) {
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil || len(key) != 32 {
		return nil, errors.New("invalid auth rate-limit key")
	}
	for _, other := range []string{otpKey, outboxKey} {
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(other))
		if err != nil || hmac.Equal(key, decoded) {
			return nil, errors.New("auth rate-limit key must be independent")
		}
	}
	result := &AuthRateKey{}
	copy(result.key[:], key)
	return result, nil
}

func (k *AuthRateKey) Key(operation, identifier string) string {
	mac := hmac.New(sha256.New, k.key[:])
	mac.Write([]byte(operation))
	mac.Write([]byte{0})
	mac.Write([]byte(identifier))
	return "rate:auth:" + operation + ":" + hex.EncodeToString(mac.Sum(nil))
}
