package authsession

import (
	"testing"
	"time"
)

func TestPasswordPolicy(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		raw          string
		changed      time.Time
		due, invalid bool
	}{
		{"", time.Time{}, false, false}, {"0", time.Time{}, false, false}, {"0s", time.Time{}, false, false},
		{"24h", now.Add(-24*time.Hour + time.Nanosecond), false, false},
		{"24h", now.Add(-24 * time.Hour), true, false},
		{"24h", now.Add(-25 * time.Hour), true, false}, {"24h", time.Time{}, true, false},
		{"-1h", now, false, true}, {"1d", now, false, true}, {"87601h", now, false, true},
	} {
		policy, err := ParsePasswordPolicy(tc.raw)
		if (err != nil) != tc.invalid {
			t.Fatalf("unexpected configuration result for %q", tc.raw)
		}
		if err == nil && policy.Due(tc.changed, now) != tc.due {
			t.Fatalf("unexpected expiry result for %q at %v", tc.raw, tc.changed)
		}
	}
}
