package auth

import (
	"testing"
)

func TestBackupCodeGeneration(t *testing.T) {
	codes, err := generateBackupCodes(10)
	if err != nil || len(codes) != 10 {
		t.Fatal("backup code generation failed")
	}
	seen := map[string]bool{}
	for _, code := range codes {
		if len(code) != 8 || seen[code] {
			t.Fatal("invalid or duplicate backup code")
		}
		seen[code] = true
		for _, digit := range code {
			if digit < '0' || digit > '9' {
				t.Fatal("non-numeric backup code")
			}
		}
	}
}
