package auth

import "golang.org/x/crypto/bcrypt"

func newBackupCodeSet() ([]string, []string, error) {
	codes, err := generateBackupCodes(10)
	if err != nil {
		return nil, nil, err
	}
	hashes := make([]string, len(codes))
	for i, code := range codes {
		hash, err := bcrypt.GenerateFromPassword([]byte(code), bcrypt.DefaultCost)
		if err != nil {
			return nil, nil, err
		}
		hashes[i] = string(hash)
	}
	return codes, hashes, nil
}
