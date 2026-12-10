package security

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
)

var ErrInvalidRefreshToken = errors.New("invalid refresh token")

func NewSessionID() (string, error) {
	return randomTokenPart(16)
}

func NewRefreshToken(sessionID string) (string, error) {
	if !validTokenPart(sessionID, 16) {
		return "", ErrInvalidRefreshToken
	}
	secret, err := randomTokenPart(32)
	if err != nil {
		return "", err
	}
	return sessionID + "." + secret, nil
}

func ParseRefreshToken(token string) (string, string, error) {
	if len(token) != 66 {
		return "", "", ErrInvalidRefreshToken
	}
	sid, secret, ok := strings.Cut(token, ".")
	if !ok || !validTokenPart(sid, 16) || !validTokenPart(secret, 32) {
		return "", "", ErrInvalidRefreshToken
	}
	digest := sha256.Sum256([]byte(token))
	return sid, hex.EncodeToString(digest[:]), nil
}

func ValidSessionID(id string) bool { return validTokenPart(id, 16) }

func randomTokenPart(size int) (string, error) {
	b := make([]byte, size)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func validTokenPart(value string, size int) bool {
	if len(value) != base64.RawURLEncoding.EncodedLen(size) {
		return false
	}
	decoded, err := base64.RawURLEncoding.Strict().DecodeString(value)
	return err == nil && len(decoded) == size && base64.RawURLEncoding.EncodeToString(decoded) == value
}
