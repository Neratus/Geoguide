package authsession

import (
	"testing"
	"time"

	"github.com/Neratus/geoguide/internal/domain/interfaces"
	"github.com/pquerna/otp/totp"
	"golang.org/x/crypto/bcrypt"
)

func TestSecondFactorTOTPReplay(t *testing.T) {
	proof := interfaces.SecondFactorProof{Secret: "JBSWY3DPEHPK3PXP", LastTOTPStep: -1, Now: time.Unix(1796230800, 0)}
	code, err := totp.GenerateCode(proof.Secret, proof.Now)
	if err != nil {
		t.Fatal(err)
	}
	first := verifySecondFactor(proof, code)
	if !first.Valid || first.TOTPStep != proof.Now.Unix()/30 || first.BackupIndex != -1 {
		t.Fatal("valid TOTP rejected")
	}
	proof.LastTOTPStep = first.TOTPStep
	if verifySecondFactor(proof, code).Valid {
		t.Fatal("replayed TOTP accepted")
	}
	proof.Now = proof.Now.Add(30 * time.Second)
	next, err := totp.GenerateCode(proof.Secret, proof.Now)
	if err != nil {
		t.Fatal(err)
	}
	if !verifySecondFactor(proof, next).Valid {
		t.Fatal("next TOTP rejected")
	}
}

func TestSecondFactorBackupCode(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("12345678"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	proof := interfaces.SecondFactorProof{BackupCodes: []string{"invalid-hash", string(hash)}, LastTOTPStep: -1}
	result := verifySecondFactor(proof, "12345678")
	if !result.Valid || result.BackupIndex != 1 || result.TOTPStep != -1 {
		t.Fatal("matching backup code not identified")
	}
	if verifySecondFactor(proof, "87654321").Valid {
		t.Fatal("incorrect backup code accepted")
	}
	proof.BackupCodes = proof.BackupCodes[:1]
	if verifySecondFactor(proof, "12345678").Valid {
		t.Fatal("removed backup code accepted")
	}
}
