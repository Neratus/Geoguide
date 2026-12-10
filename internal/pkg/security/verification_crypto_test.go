package security

import (
	"bytes"
	"testing"

	"github.com/google/uuid"
)

func newTestVerificationCrypto(
	t *testing.T,
) *VerificationCrypto {
	t.Helper()

	macKey := bytes.Repeat([]byte{1}, 32)
	encryptionKey := bytes.Repeat([]byte{2}, 32)

	result, err := NewVerificationCrypto(
		macKey,
		encryptionKey,
	)

	if err != nil {
		t.Fatal(err)
	}

	return result
}

func newTestBinding() OTPBinding {
	return OTPBinding{
		ChallengeID: uuid.New(),
		UserID:      uuid.New(),
		Channel:     "email",
		Contact:     "user@example.com",
		Purpose:     "email_verification",
	}
}

func TestVerificationCryptoRejectsInvalidKeys(t *testing.T) {
	tests := []struct {
		name          string
		macKey        []byte
		encryptionKey []byte
	}{
		{
			name:          "empty keys",
			macKey:        nil,
			encryptionKey: nil,
		},
		{
			name:          "short MAC key",
			macKey:        bytes.Repeat([]byte{1}, 16),
			encryptionKey: bytes.Repeat([]byte{2}, 32),
		},
		{
			name:          "short encryption key",
			macKey:        bytes.Repeat([]byte{1}, 32),
			encryptionKey: bytes.Repeat([]byte{2}, 16),
		},
		{
			name:          "reused key",
			macKey:        bytes.Repeat([]byte{1}, 32),
			encryptionKey: bytes.Repeat([]byte{1}, 32),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := NewVerificationCrypto(
				tt.macKey,
				tt.encryptionKey,
			)

			if err == nil {
				t.Fatal("invalid keys accepted")
			}
		})
	}
}

func TestVerificationCryptoMAC(t *testing.T) {
	c := newTestVerificationCrypto(t)
	binding := newTestBinding()

	code := "048261"

	mac, err := c.CodeMAC(binding, code)
	if err != nil {
		t.Fatal(err)
	}

	if len(mac) != 32 {
		t.Fatal("unexpected MAC size")
	}

	if !c.VerifyOTP(binding, code, mac) {
		t.Fatal("correct code rejected")
	}

	if c.VerifyOTP(binding, "123456", mac) {
		t.Fatal("incorrect code accepted")
	}

	if c.VerifyOTP(binding, "invalid", mac) {
		t.Fatal("invalid code accepted")
	}
}

func TestVerificationCryptoBinding(t *testing.T) {
	c := newTestVerificationCrypto(t)

	binding := newTestBinding()
	code := "048261"

	mac, err := c.CodeMAC(binding, code)
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name   string
		modify func(*OTPBinding)
	}{
		{
			name: "different challenge",
			modify: func(b *OTPBinding) {
				b.ChallengeID = uuid.New()
			},
		},
		{
			name: "different user",
			modify: func(b *OTPBinding) {
				b.UserID = uuid.New()
			},
		},
		{
			name: "different channel",
			modify: func(b *OTPBinding) {
				b.Channel = "sms"
			},
		},
		{
			name: "different contact",
			modify: func(b *OTPBinding) {
				b.Contact = "another@example.com"
			},
		},
		{
			name: "different purpose",
			modify: func(b *OTPBinding) {
				b.Purpose = "password_reset"
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			modified := binding
			tt.modify(&modified)

			if c.VerifyOTP(modified, code, mac) {
				t.Fatal("OTP accepted for different binding")
			}
		})
	}
}

func TestVerificationCryptoEncryption(t *testing.T) {
	c := newTestVerificationCrypto(t)

	outboxID := uuid.New()
	binding := newTestBinding()
	code := "048261"

	payload, err := c.EncryptOTP(
		outboxID,
		binding,
		code,
	)
	if err != nil {
		t.Fatal(err)
	}

	result, err := c.DecryptOTP(
		outboxID,
		binding,
		payload,
	)
	if err != nil {
		t.Fatal(err)
	}

	if result != code {
		t.Fatal("decrypted OTP differs from original")
	}
}

func TestVerificationCryptoRejectsTampering(t *testing.T) {
	c := newTestVerificationCrypto(t)

	outboxID := uuid.New()
	binding := newTestBinding()

	payload, err := c.EncryptOTP(
		outboxID,
		binding,
		"048261",
	)
	if err != nil {
		t.Fatal(err)
	}

	tampered := append(
		[]byte(nil),
		payload...,
	)

	tampered[len(tampered)-1] ^= 0xFF

	_, err = c.DecryptOTP(
		outboxID,
		binding,
		tampered,
	)

	if err == nil {
		t.Fatal("tampered ciphertext accepted")
	}
}

func TestVerificationCryptoRejectsWrongOutboxID(t *testing.T) {
	c := newTestVerificationCrypto(t)

	outboxID := uuid.New()
	binding := newTestBinding()

	payload, err := c.EncryptOTP(
		outboxID,
		binding,
		"048261",
	)
	if err != nil {
		t.Fatal(err)
	}

	_, err = c.DecryptOTP(
		uuid.New(),
		binding,
		payload,
	)

	if err == nil {
		t.Fatal("ciphertext accepted for another outbox")
	}
}

func TestVerificationCryptoRejectsWrongContact(t *testing.T) {
	c := newTestVerificationCrypto(t)

	outboxID := uuid.New()
	binding := newTestBinding()

	payload, err := c.EncryptOTP(
		outboxID,
		binding,
		"048261",
	)
	if err != nil {
		t.Fatal(err)
	}

	binding.Contact = "another@example.com"

	_, err = c.DecryptOTP(
		outboxID,
		binding,
		payload,
	)

	if err == nil {
		t.Fatal("ciphertext accepted for another contact")
	}
}

func TestVerificationCryptoRejectsWrongEncryptionKey(
	t *testing.T,
) {
	c := newTestVerificationCrypto(t)

	other, err := NewVerificationCrypto(bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{3}, 32))
	if err != nil {
		t.Fatal(err)
	}

	outboxID := uuid.New()
	binding := newTestBinding()

	payload, err := c.EncryptOTP(outboxID, binding, "048261")
	if err != nil {
		t.Fatal(err)
	}

	_, err = other.DecryptOTP(outboxID, binding, payload)

	if err == nil {
		t.Fatal("ciphertext accepted with wrong key")
	}
}
