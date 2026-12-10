package security

import (
	"crypto/rand"
	"fmt"
	"math/big"
)

const otpLength = 6

func GenerateOTP() (string, error) {
	number, err := rand.Int(rand.Reader, big.NewInt(1000000))

	if err != nil {
		return "", fmt.Errorf(
			"generate verification code: %w",
			err,
		)
	}

	return fmt.Sprintf("%06d", number.Int64()), nil
}

func IsValidOTP(code string) bool {
	if len(code) != otpLength {
		return false
	}

	for i := 0; i < len(code); i++ {
		if code[i] < '0' || code[i] > '9' {
			return false
		}
	}

	return true
}
