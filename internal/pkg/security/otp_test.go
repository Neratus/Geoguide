package security

import "testing"

func TestGenerateOTP(t *testing.T) {
	for i := 0; i < 1000; i++ {
		code, err := GenerateOTP()

		if err != nil {
			t.Fatal(err)
		}

		if !IsValidOTP(code) {
			t.Fatal("generated OTP has invalid format")
		}
	}
}

func TestIsValidOTP(t *testing.T) {
	tests := []struct {
		code string
		want bool
	}{
		{"123456", true},
		{"000000", true},
		{"000001", true},
		{"999999", true},

		{"", false},
		{"12345", false},
		{"1234567", false},
		{"abcdef", false},
		{"12a456", false},
		{"123 56", false},
		{"123456\n", false},
		{"１２３４５６", false},
	}

	for _, tt := range tests {
		t.Run(tt.code, func(t *testing.T) {
			got := IsValidOTP(tt.code)

			if got != tt.want {
				t.Errorf("IsValidOTP(%q) = %v; want %v", tt.code, got, tt.want)
			}
		})
	}
}
