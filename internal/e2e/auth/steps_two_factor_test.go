//go:build bdd

package authbdd

import (
	"context"
	"github.com/cucumber/godog"
)

func registerTwoFactorSteps(sc *godog.ScenarioContext) {
	sc.Step(`^a verified technical user with email second factor enabled$`, stateStep(func(ctx context.Context, s *scenarioState) error { return s.enrollFactor(ctx, "email") }))
	sc.Step(`^a verified technical user with TOTP enabled$`, stateStep(func(ctx context.Context, s *scenarioState) error { return s.enrollFactor(ctx, "totp") }))
	sc.Step(`^an active email login challenge for a technical user$`, stateStep(func(ctx context.Context, s *scenarioState) error { return s.activeEmailChallenge(ctx) }))
	sc.Step(`^a technical user authenticated using an email login OTP$`, stateStep(func(ctx context.Context, s *scenarioState) error {
		if err := s.activeEmailChallenge(ctx); err != nil {
			return err
		}
		if err := s.submitCorrectLoginOTP(ctx); err != nil {
			return err
		}
		return s.assertAuthenticated(ctx)
	}))
	sc.Step(`^an active email login challenge and a recovery OTP for the same technical user$`, stateStep(func(ctx context.Context, s *scenarioState) error {
		if err := s.activeEmailChallenge(ctx); err != nil {
			return err
		}
		return s.obtainRecoveryOTP(ctx)
	}))
	sc.Step(`^an expired email login challenge for a technical user$`, stateStep(func(ctx context.Context, s *scenarioState) error {
		if err := s.activeEmailChallenge(ctx); err != nil {
			return err
		}
		return s.expireLoginChallenge(ctx)
	}))
	sc.Step(`^the user submits the correct password$`, stateStep(func(ctx context.Context, s *scenarioState) error { return s.submitCurrentPassword(ctx) }))
	sc.Step(`^an email login challenge is issued without access or refresh credentials$`, stateStep(func(_ context.Context, s *scenarioState) error { return s.captureLoginChallenge("email") }))
	sc.Step(`^a TOTP challenge is issued without access or refresh credentials$`, stateStep(func(_ context.Context, s *scenarioState) error { return s.captureLoginChallenge("totp") }))
	sc.Step(`^an email login OTP is delivered to that user$`, stateStep(func(ctx context.Context, s *scenarioState) error { return s.readLoginOTP(ctx) }))
	sc.Step(`^the user submits (?:the correct login OTP for that challenge|its correct OTP)$`, stateStep(func(ctx context.Context, s *scenarioState) error { return s.submitCorrectLoginOTP(ctx) }))
	sc.Step(`^the user submits an incorrect login OTP$`, stateStep(func(ctx context.Context, s *scenarioState) error { return s.submitWrongLoginOTP(ctx) }))
	sc.Step(`^the second factor is rejected with code "([A-Z_]+)"$`, func(ctx context.Context, code string) error {
		s, err := stateFrom(ctx)
		if err != nil {
			return err
		}
		return s.last.rejectedWith(code)
	})
	sc.Step(`^no login challenge or session is issued$`, stateStep(func(_ context.Context, s *scenarioState) error {
		if err := s.last.noAuthenticationGrant(); err != nil {
			return err
		}
		return s.assertNoSession()
	}))
	sc.Step(`^no login OTP is queued for that attempt$`, stateStep(func(ctx context.Context, s *scenarioState) error { return s.assertNoLoginOTPQueued(ctx) }))
	sc.Step(`^the user repeats the completed second factor request$`, stateStep(func(ctx context.Context, s *scenarioState) error {
		// Use an independent client so an existing valid cookie cannot mask a new grant.
		c, err := s.newClient()
		if err != nil {
			return err
		}
		s.client = c
		return s.submitCorrectLoginOTP(ctx)
	}))
	sc.Step(`^the user submits the recovery challenge ID and its correct OTP to the login second factor endpoint$`, stateStep(func(ctx context.Context, s *scenarioState) error {
		return s.submitSecondFactor(ctx, s.recovery.ID, s.recovery.OTP)
	}))
	sc.Step(`^the user submits a fresh valid TOTP code$`, stateStep(func(ctx context.Context, s *scenarioState) error { return s.submitFreshTOTP(ctx) }))
}
