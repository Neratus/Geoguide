package security

import (
	"errors"
	"os"
	"strings"
	"time"
)

// AuthTiming has safe production defaults in its zero value. Short windows are
// only available to explicitly named disposable TIОПО test deployments.
type AuthTiming struct{ loginWindow, emailCooldown time.Duration }

func (t AuthTiming) LoginWindow() time.Duration {
	if t.loginWindow == 0 {
		return 15 * time.Minute
	}
	return t.loginWindow
}

func (t AuthTiming) EmailCooldown() time.Duration {
	if t.emailCooldown == 0 {
		return time.Minute
	}
	return t.emailCooldown
}

func LoadAuthTiming() (AuthTiming, error) {
	profile := os.Getenv("GEOGUIDE_AUTH_TEST_PROFILE")
	window := os.Getenv("GEOGUIDE_AUTH_TEST_RATE_WINDOW")
	cooldown := os.Getenv("GEOGUIDE_AUTH_TEST_FACTOR_COOLDOWN")
	if profile == "" || profile == "0" {
		if window != "" || cooldown != "" {
			return AuthTiming{}, errors.New("short auth timing requires disposable test profile")
		}
		return AuthTiming{}, nil
	}
	if profile != "1" || !strings.HasPrefix(os.Getenv("DB_NAME"), "geoguide_tiopo_") || len(os.Getenv("DB_NAME")) <= len("geoguide_tiopo_") {
		return AuthTiming{}, errors.New("auth test profile requires a dedicated geoguide_tiopo_ database")
	}
	var t AuthTiming
	var err error
	if window != "" {
		t.loginWindow, err = time.ParseDuration(window)
		if err != nil || t.loginWindow < time.Second || t.loginWindow > 15*time.Minute {
			return AuthTiming{}, errors.New("invalid auth test rate window")
		}
	}
	if cooldown != "" {
		t.emailCooldown, err = time.ParseDuration(cooldown)
		if err != nil || t.emailCooldown < time.Second || t.emailCooldown > time.Minute {
			return AuthTiming{}, errors.New("invalid auth test factor cooldown")
		}
	}
	return t, nil
}
