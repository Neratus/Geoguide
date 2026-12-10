package security

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
)

const verificationKeySize = 32

var (
	ErrInvalidVerificationKey  = errors.New("invalid verification key")
	ErrInvalidOTP              = errors.New("invalid verification code format")
	ErrInvalidOTPBinding       = errors.New("invalid verification code binding")
	ErrInvalidEncryptedPayload = errors.New("invalid encrypted verification payload")
)

type OTPBinding struct {
	ChallengeID uuid.UUID
	UserID      uuid.UUID

	Channel string
	Contact string
	Purpose string
}

type VerificationCrypto struct {
	macKey [verificationKeySize]byte
	aead   cipher.AEAD
}

func NewVerificationCrypto(
	macKey []byte,
	encryptionKey []byte,
) (*VerificationCrypto, error) {
	if len(macKey) != verificationKeySize ||
		len(encryptionKey) != verificationKeySize {
		return nil, ErrInvalidVerificationKey
	}

	if hmac.Equal(macKey, encryptionKey) {
		return nil, errors.New("verification keys must be different")
	}

	block, err := aes.NewCipher(encryptionKey)
	if err != nil {
		return nil, fmt.Errorf("initialize verification cipher: %w", err)
	}

	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("initialize verification GCM: %w", err)
	}

	result := &VerificationCrypto{aead: aead}
	copy(result.macKey[:], macKey)
	return result, nil
}

func NewVerificationCryptoFromBase64(
	macKeyBase64 string,
	encryptionKeyBase64 string,
) (*VerificationCrypto, error) {
	macKey, err := base64.StdEncoding.DecodeString(strings.TrimSpace(macKeyBase64))
	if err != nil {
		return nil, fmt.Errorf("invalid OTP HMAC key encoding: %w", ErrInvalidVerificationKey)
	}

	encryptionKey, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encryptionKeyBase64))
	if err != nil {
		return nil, fmt.Errorf("invalid outbox encryption key encoding: %w", ErrInvalidVerificationKey)
	}

	return NewVerificationCrypto(macKey, encryptionKey)
}

func appendField(dst []byte, field []byte) []byte {
	var length [4]byte

	binary.BigEndian.PutUint32(length[:], uint32(len(field)))

	dst = append(dst, length[:]...)
	dst = append(dst, field...)
	return dst
}

func encodeOTPBinding(
	binding OTPBinding,
) ([]byte, error) {
	if binding.ChallengeID == uuid.Nil ||
		binding.UserID == uuid.Nil ||
		binding.Channel == "" ||
		binding.Contact == "" ||
		binding.Purpose == "" ||
		len(binding.Channel) > 20 ||
		len(binding.Contact) > 255 ||
		len(binding.Purpose) > 50 {
		return nil, ErrInvalidOTPBinding
	}

	result := make([]byte, 0, 384)

	result = appendField(result, binding.ChallengeID[:])
	result = appendField(result, binding.UserID[:])
	result = appendField(result, []byte(binding.Channel))
	result = appendField(result, []byte(binding.Contact))

	result = appendField(result, []byte(binding.Purpose))

	return result, nil
}

func (c *VerificationCrypto) CodeMAC(
	binding OTPBinding,
	code string,
) ([]byte, error) {
	if !IsValidOTP(code) {
		return nil, ErrInvalidOTP
	}

	encodedBinding, err := encodeOTPBinding(binding)
	if err != nil {
		return nil, err
	}

	mac := hmac.New(sha256.New, c.macKey[:])

	mac.Write([]byte("geoguide:verification:hmac:v1"))
	mac.Write(encodedBinding)
	mac.Write([]byte(code))

	return mac.Sum(nil), nil
}

func (c *VerificationCrypto) VerifyOTP(
	binding OTPBinding,
	code string,
	expectedMAC []byte,
) bool {
	if len(expectedMAC) != sha256.Size {
		return false
	}

	actualMAC, err := c.CodeMAC(binding, code)
	if err != nil {
		return false
	}

	return hmac.Equal(actualMAC, expectedMAC)
}

func makeOutboxAAD(
	outboxID uuid.UUID,
	binding OTPBinding,
) ([]byte, error) {
	if outboxID == uuid.Nil {
		return nil, ErrInvalidOTPBinding
	}

	encodedBinding, err := encodeOTPBinding(binding)
	if err != nil {
		return nil, err
	}

	aad := []byte("geoguide:verification:outbox:v1")

	aad = appendField(aad, outboxID[:])
	aad = append(aad, encodedBinding...)

	return aad, nil
}

func (c *VerificationCrypto) EncryptOTP(
	outboxID uuid.UUID,
	binding OTPBinding,
	code string,
) ([]byte, error) {
	if !IsValidOTP(code) {
		return nil, ErrInvalidOTP
	}

	aad, err := makeOutboxAAD(outboxID, binding)
	if err != nil {
		return nil, err
	}

	nonce := make([]byte, c.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("generate encryption nonce: %w", err)
	}

	encrypted := c.aead.Seal(nil, nonce, []byte(code), aad)

	payload := make([]byte, 0, len(nonce)+len(encrypted))

	payload = append(payload, nonce...)
	payload = append(payload, encrypted...)

	return payload, nil
}

func (c *VerificationCrypto) DecryptOTP(
	outboxID uuid.UUID,
	binding OTPBinding,
	payload []byte,
) (string, error) {
	aad, err := makeOutboxAAD(outboxID, binding)
	if err != nil {
		return "", err
	}

	nonceSize := c.aead.NonceSize()
	expectedSize := nonceSize + otpLength + c.aead.Overhead()
	if len(payload) != expectedSize {
		return "", ErrInvalidEncryptedPayload
	}

	nonce := payload[:nonceSize]
	ciphertext := payload[nonceSize:]

	plaintext, err := c.aead.Open(nil, nonce, ciphertext, aad)
	if err != nil {
		return "", ErrInvalidEncryptedPayload
	}

	code := string(plaintext)
	if !IsValidOTP(code) {
		return "", ErrInvalidEncryptedPayload
	}

	return code, nil
}
