package auth

import (
	"testing"

	"github.com/Neratus/geoguide/internal/delivery/dto"
)

func TestF014LoginIdentifier(t *testing.T) {
	for _, tc := range []struct {
		name            string
		req             dto.LoginUserRequest
		want            string
		legacy, invalid bool
	}{
		{"email", dto.LoginUserRequest{Identifier: " User@Example.com "}, "User@Example.com", false, false},
		{"legacy", dto.LoginUserRequest{Username: " Traveller "}, "Traveller", true, false},
		{"both same", dto.LoginUserRequest{Identifier: "user", Username: "user"}, "user", false, false},
		{"conflict", dto.LoginUserRequest{Identifier: "alice", Username: "bob"}, "", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, legacy, err := loginIdentifier(tc.req)
			if got != tc.want || legacy != tc.legacy || (err != nil) != tc.invalid {
				t.Fatalf("got %q %v %v", got, legacy, err)
			}
		})
	}
}
