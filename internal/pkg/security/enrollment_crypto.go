package security

import (
	"crypto/rand"
	"errors"

	"github.com/google/uuid"
)

// Separate AAD namespace from notification payloads. Pending secrets are bound
// to the enrollment and account; the existing outbox key must remain available.
func enrollmentAAD(id, user uuid.UUID) []byte {
	aad := []byte("geoguide:totp-enrollment:v1")
	aad = append(aad, id[:]...)
	return append(aad, user[:]...)
}

func (c *VerificationCrypto) EncryptEnrollmentSecret(id, user uuid.UUID, secret string) ([]byte, error) {
	if id == uuid.Nil || user == uuid.Nil || len(secret) != 32 {
		return nil, errors.New("invalid enrollment secret")
	}
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	encrypted := c.aead.Seal(nil, nonce, []byte(secret), enrollmentAAD(id, user))
	return append(nonce, encrypted...), nil
}

func (c *VerificationCrypto) DecryptEnrollmentSecret(id, user uuid.UUID, encrypted []byte) (string, error) {
	n := c.aead.NonceSize()
	if len(encrypted) != n+32+c.aead.Overhead() {
		return "", ErrInvalidEncryptedPayload
	}
	raw, err := c.aead.Open(nil, encrypted[:n], encrypted[n:], enrollmentAAD(id, user))
	if err != nil {
		return "", ErrInvalidEncryptedPayload
	}
	return string(raw), nil
}
