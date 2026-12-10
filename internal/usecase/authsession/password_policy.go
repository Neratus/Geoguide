package authsession

import (
	"errors"
	"time"
)

const PasswordMaxAgeEnv = "GEOGUIDE_AUTH_PASSWORD_MAX_AGE"

var ErrPasswordChangeRequired = errors.New("password change required")

// The zero value disables password lifetime enforcement.
type PasswordPolicy struct{ maxAge time.Duration }

func ParsePasswordPolicy(raw string) (PasswordPolicy, error) {
	if raw == "" || raw == "0" {
		return PasswordPolicy{}, nil
	}
	age, err := time.ParseDuration(raw)
	if err != nil || age < 0 || age > 3650*24*time.Hour {
		return PasswordPolicy{}, errors.New("invalid password maximum age")
	}
	return PasswordPolicy{maxAge: age}, nil
}

func (p PasswordPolicy) Due(changed, now time.Time) bool {
	return p.maxAge > 0 && (changed.IsZero() || !now.Before(changed.Add(p.maxAge)))
}
