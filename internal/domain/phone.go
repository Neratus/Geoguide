package domain

import (
	"errors"
	"regexp"
	"strings"
)

var ErrInvalidPhone = errors.New("phone must be in international E.164 format")
var canonicalPhone = regexp.MustCompile(`^\+[1-9][0-9]{6,14}$`)

// NormalizePhone accepts international ASCII numbers only. No country inference.
func NormalizePhone(raw string) (string, error) {
	phone := strings.TrimSpace(raw)
	if !canonicalPhone.MatchString(phone) {
		return "", ErrInvalidPhone
	}
	return phone, nil
}
