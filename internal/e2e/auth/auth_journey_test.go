//go:build bdd

package authbdd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"
)

// A deliberately ordered, stateful integration journey against the actual API,
// with one technical user. It is not a replacement for the independent Gherkin
// cases. Every step has a meaningful assertion and failures stop later actions.
func TestAuthJourney(t *testing.T) {
	if !runIDPattern.MatchString(os.Getenv("BDD_RUN_ID")) || os.Getenv("BDD_DB_NAME") != "geoguide_tiopo_bdd" || os.Getenv("BDD_FEATURE") != "journey" {
		t.Fatal("run journey exclusively through its disposable Compose launcher")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	s, err := newScenario()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.cleanup(); err != nil {
			t.Error(err)
		}
	})
	var beforeEnrollment, beforeChange, beforeLogout sessionCredentials
	type action struct {
		name string
		run  func() error
	}
	actions := []action{
		{"register_pending", func() error {
			if err := s.beginRegistration(ctx); err != nil {
				return err
			}
			return s.assertPendingRegistration()
		}},
		{"deny_login_before_activation", func() error {
			if _, err := s.login(ctx, s.client, s.user.Email, s.user.Password); err != nil {
				return err
			}
			if err := s.last.rejectedWith("INVALID_CREDENTIALS"); err != nil {
				return err
			}
			return s.assertNoSession()
		}},
		{"receive_registration_email", func() error { return s.readRegistrationOTP(ctx) }},
		{"activate_account", func() error { return s.activate(ctx) }},
		{"login_and_read_profile", func() error { return s.authenticate(ctx) }},
		{"rotate_refresh_and_use_access", func() error {
			if err := s.saveSession(); err != nil {
				return err
			}
			if err := s.refresh(ctx, requestOptions{}); err != nil {
				return err
			}
			return s.assertRotated(ctx)
		}},
		{"enable_email_second_factor", func() error {
			beforeEnrollment = sessionCredentials{s.accessToken, s.client.refreshCookie()}
			return s.enrollExistingFactor(ctx, "email")
		}},
		{"reject_session_before_enrollment", func() error { return s.assertRevoked(ctx, s.client, beforeEnrollment) }},
		{"reject_wrong_password_without_otp", func() error {
			if err := s.loginWrongPassword(ctx); err != nil {
				return err
			}
			if err := s.last.rejectedWith("INVALID_CREDENTIALS"); err != nil {
				return err
			}
			if err := s.assertNoSession(); err != nil {
				return err
			}
			return s.assertNoLoginOTPQueued(ctx)
		}},
		{"issue_email_login_challenge_without_session", func() error {
			if err := s.submitCurrentPassword(ctx); err != nil {
				return err
			}
			return s.captureLoginChallenge("email")
		}},
		{"receive_login_email", func() error { return s.readLoginOTP(ctx) }},
		{"reject_wrong_second_factor", func() error {
			if err := s.submitWrongLoginOTP(ctx); err != nil {
				return err
			}
			if err := s.last.rejectedWith("INVALID_SECOND_FACTOR"); err != nil {
				return err
			}
			return s.assertNoSession()
		}},
		{"complete_second_factor_and_access_profile", func() error { return s.finishFreshFactor(ctx) }},
		{"authorize_voluntary_password_change_with_fresh_factor", func() error {
			beforeChange = sessionCredentials{s.accessToken, s.client.refreshCookie()}
			if err := waitDuration(ctx, factorCooldown+time.Second); err != nil {
				return err
			}
			if err := s.obtainVoluntaryProof(ctx); err != nil {
				return err
			}
			return s.proofCannotAccess(ctx)
		}},
		{"change_password_without_session", func() error { return s.completeNewPassword(ctx) }},
		{"reject_session_before_password_change", func() error { return s.assertRevoked(ctx, s.client, beforeChange) }},
		{"reject_old_password_and_challenge_new_password", func() error { return s.startOnlyNewPassword(ctx, s.change.previous) }},
		{"login_with_new_password_and_second_factor", func() error { return s.finishFreshFactor(ctx) }},
		{"recover_password_via_email_without_session", func() error {
			if err := s.recoverPassword(ctx); err != nil {
				return err
			}
			if err := s.assertRecoverySuccess(); err != nil {
				return err
			}
			return s.assertNoSession()
		}},
		{"reject_session_before_recovery", func() error { return s.assertRevoked(ctx, s.client, s.savedSession) }},
		{"reject_old_password_and_require_factor_after_recovery", func() error { return s.startOnlyNewPassword(ctx, s.recovery.PreviousPassword) }},
		{"login_with_recovered_password_and_second_factor", func() error { return s.finishFreshFactor(ctx) }},
		{"logout_and_clear_cookie", func() error {
			beforeLogout = sessionCredentials{s.accessToken, s.client.refreshCookie()}
			r, err := s.client.request(ctx, "POST", "/logout", nil, requestOptions{})
			if err != nil {
				return err
			}
			if err = r.expectStatus(204); err != nil {
				return err
			}
			if !r.ClearedRefresh || s.client.refreshCookie() != "" {
				return errors.New("logout did not clear cookie")
			}
			return r.noAuthenticationGrant()
		}},
		{"reject_logged_out_access_and_refresh", func() error { return s.assertRevoked(ctx, s.client, beforeLogout) }},
	}
	for i, a := range actions {
		if !t.Run(fmt.Sprintf("%02d_%s", i+1, a.name), func(t *testing.T) {
			if err := a.run(); err != nil {
				t.Fatal(err)
			}
		}) {
			t.Fatalf("authentication journey stopped at action %d/%d", i+1, len(actions))
		}
	}
	t.Logf("PASS authentication journey: %d ordered actions", len(actions))
}
