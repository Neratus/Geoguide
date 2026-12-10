package domain

import (
	"errors"
	"net/mail"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
)

const (
	MinNewPasswordLength = 15
	MaxNewPasswordBytes  = 72
)

var (
	ErrInvalidUsername = errors.New("invalid username")
	ErrUserConflict    = errors.New("user identity already exists")
)

func NormalizeUsername(raw string) (string, error) {
	username := strings.TrimSpace(raw)

	if username == "" {
		return "", ErrEmptyUsername
	}

	if strings.Contains(username, "@") {
		return "", ErrInvalidUsername
	}

	for _, r := range username {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return "", ErrInvalidUsername
		}
	}

	return username, nil
}

func NormalizeEmail(raw string) (string, error) {
	email := strings.TrimSpace(raw)

	if email == "" {
		return "", ErrEmptyEmail
	}

	if len(email) > 254 {
		return "", ErrEmailTooLong
	}

	for _, r := range email {
		if r > 127 ||
			unicode.IsControl(r) ||
			unicode.IsSpace(r) {
			return "", ErrInvalidEmailFormat
		}
	}

	if strings.Count(email, "@") != 1 {
		return "", ErrInvalidEmailFormat
	}

	local, host, _ := strings.Cut(email, "@")

	if len(local) == 0 ||
		len(local) > 64 ||
		len(host) == 0 ||
		strings.HasPrefix(local, ".") ||
		strings.HasSuffix(local, ".") ||
		strings.Contains(local, "..") ||
		strings.ContainsAny(local, "\"\\") {
		return "", ErrInvalidEmailFormat
	}

	labels := strings.Split(host, ".")
	if len(labels) < 2 {
		return "", ErrInvalidEmailFormat
	}
	for _, label := range labels {
		if len(label) == 0 ||
			len(label) > 63 ||
			strings.HasPrefix(label, "-") ||
			strings.HasSuffix(label, "-") {
			return "", ErrInvalidEmailFormat
		}

		for _, r := range label {
			if !(r >= 'a' && r <= 'z') &&
				!(r >= 'A' && r <= 'Z') &&
				!(r >= '0' && r <= '9') &&
				r != '-' {
				return "", ErrInvalidEmailFormat
			}
		}
	}

	address, err := mail.ParseAddress(email)

	if err != nil ||
		address.Name != "" ||
		address.Address != email {
		return "", ErrInvalidEmailFormat
	}

	return strings.ToLower(email), nil
}

func ValidateNewPassword(password string) error {
	if password == "" {
		return ErrEmptyPassword
	}

	if !utf8.ValidString(password) {
		return errors.New("password must be valid UTF-8")
	}

	if utf8.RuneCountInString(password) < MinNewPasswordLength {
		return ErrNewPasswordTooShort
	}

	if len(password) > MaxNewPasswordBytes {
		return ErrPasswordTooLong
	}

	return nil
}

func HashNewPassword(password string) (string, error) {
	if err := ValidateNewPassword(password); err != nil {
		return "", err
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)

	if err != nil {
		return "", err
	}

	return string(hash), nil
}
