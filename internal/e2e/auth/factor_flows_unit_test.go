package authbdd

import (
	"context"
	"testing"
	"time"
)

func TestTOTPVector(t *testing.T) {
	// RFC 6238 SHA1 test secret; six-digit truncation of the eight-digit vector.
	secret := []byte("12345678901234567890")
	for _, v := range []struct {
		unix int64
		want string
	}{{59, "287082"}, {1111111109, "081804"}, {1111111111, "050471"}, {1234567890, "005924"}} {
		code, err := totpCode(secret, v.unix/30)
		if err != nil || code != v.want {
			t.Fatal("TOTP vector mismatch")
		}
	}
}
func TestTOTPSetup(t *testing.T) {
	if _, err := parseTOTPSetup("otpauth://totp/GeoGuide:fixture?secret=GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ&issuer=GeoGuide"); err != nil {
		t.Fatal("valid setup rejected")
	}
	for _, v := range []string{"https://invalid", "otpauth://hotp/a?secret=GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ", "otpauth://totp/a?secret=bad", "otpauth://totp/a?secret=GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ&digits=8"} {
		if _, err := parseTOTPSetup(v); err == nil {
			t.Fatal("invalid setup accepted")
		}
	}
}
func TestTimingWaitCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if waitDuration(ctx, time.Hour) == nil {
		t.Fatal("cancelled wait accepted")
	}
}
