package authbdd

import (
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"
)

func TestPasswordChangeProofContract(t *testing.T) {
	proof := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	if !validProof(proof) || validProof(proof+"=") || validProof("short") {
		t.Fatal("proof validation incorrect")
	}
	s, err := newScenario()
	if err != nil {
		t.Fatal(err)
	}
	defer s.cleanup()
	body, _ := json.Marshal(map[string]any{"requiresTwoFactor": false, "requiresPasswordChange": true, "passwordChangeProof": proof, "expiresAt": time.Now().Add(5 * time.Minute)})
	s.last = authResponse{Status: 200, ClearedRefresh: true}
	if err = json.Unmarshal(body, &s.last.Body); err != nil {
		t.Fatal(err)
	}
	if err = s.captureChangeProof(true, ""); err != nil {
		t.Fatal(err)
	}
	s.last.IssuedRefresh = true
	if s.captureChangeProof(true, "") == nil {
		t.Fatal("proof with session accepted")
	}
}
