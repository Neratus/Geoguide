//go:build bdd

package authbdd

import (
	"context"
	"errors"

	"github.com/cucumber/godog"
)

// Adapt scenario-bound functions to Godog without capturing state across cases.
func stateStep(fn func(context.Context, *scenarioState) error) func(context.Context) error {
	return func(ctx context.Context) error {
		s, err := stateFrom(ctx)
		if err != nil {
			return err
		}
		return fn(ctx, s)
	}
}
func registerRegistrationSteps(sc *godog.ScenarioContext) {
	sc.Step(`^the visitor registers with the username and email only$`, stateStep(func(ctx context.Context, s *scenarioState) error { return s.beginRegistration(ctx) }))
	sc.Step(`^registration is pending and no session is issued$`, stateStep(func(_ context.Context, s *scenarioState) error { return s.assertPendingRegistration() }))
	sc.Step(`^a registration OTP is delivered to the registered email$`, stateStep(func(ctx context.Context, s *scenarioState) error { return s.readRegistrationOTP(ctx) }))
	sc.Step(`^the visitor (?:activates the account using that OTP and a new password|submits the correct registration OTP and a valid new password)$`, stateStep(func(ctx context.Context, s *scenarioState) error {
		return s.submitActivation(ctx, s.user.RegistrationOTP, s.user.Password)
	}))
	sc.Step(`^activation succeeds$`, stateStep(func(_ context.Context, s *scenarioState) error { return s.assertActivation() }))
	sc.Step(`^authentication with the new password succeeds$`, stateStep(func(ctx context.Context, s *scenarioState) error { return s.authenticate(ctx) }))
	sc.Step(`^the visitor attempts to authenticate with a candidate password$`, stateStep(func(ctx context.Context, s *scenarioState) error {
		_, err := s.login(ctx, s.client, s.user.Email, s.user.Password)
		return err
	}))
	sc.Step(`^authentication is rejected without issuing a session$`, stateStep(func(_ context.Context, s *scenarioState) error {
		if err := s.last.rejectedWith("INVALID_CREDENTIALS"); err != nil {
			return err
		}
		return s.assertNoSession()
	}))
	sc.Step(`^the visitor submits an incorrect registration OTP and a valid new password$`, stateStep(func(ctx context.Context, s *scenarioState) error {
		code, err := differentOTP(s.user.RegistrationOTP)
		if err != nil {
			return err
		}
		return s.submitActivation(ctx, code, s.user.Password)
	}))
	sc.Step(`^the activation is rejected with code "([A-Z_]+)"$`, func(ctx context.Context, code string) error {
		s, err := stateFrom(ctx)
		if err != nil {
			return err
		}
		if err = s.last.rejectedWith(code); err != nil {
			return err
		}
		return s.assertNoSession()
	})
	sc.Step(`^the account remains pending$`, stateStep(func(ctx context.Context, s *scenarioState) error {
		return s.assertPasswordRejected(ctx, s.user.Password)
	}))
	sc.Step(`^the visitor repeats the activation request with a different password$`, stateStep(func(ctx context.Context, s *scenarioState) error {
		p, err := differentPassword(s.user.Password)
		if err != nil {
			return err
		}
		s.otherPassword = p
		return s.submitActivation(ctx, s.user.RegistrationOTP, p)
	}))
	sc.Step(`^activation is rejected$`, stateStep(func(_ context.Context, s *scenarioState) error {
		if err := s.last.rejectedWith("INVALID_VERIFICATION_CODE"); err != nil {
			return err
		}
		return s.assertNoSession()
	}))
	sc.Step(`^only the original password authenticates$`, stateStep(func(ctx context.Context, s *scenarioState) error {
		return s.assertOnlyPasswordAuthenticates(ctx, s.otherPassword)
	}))
	sc.Step(`^the visitor completes password recovery using a recovery OTP and a (?:new password|valid different password)$`, stateStep(func(ctx context.Context, s *scenarioState) error { return s.recoverPassword(ctx) }))
	sc.Step(`^the email is verified and the new password authenticates$`, stateStep(func(ctx context.Context, s *scenarioState) error {
		if s.recovery.NewPassword == "" {
			return errors.New("recovery did not complete")
		}
		return s.assertOnlyPasswordAuthenticates(ctx, s.recovery.PreviousPassword)
	}))
	sc.Step(`^the original registration OTP cannot activate the account$`, stateStep(func(ctx context.Context, s *scenarioState) error {
		p, err := differentPassword(s.user.Password)
		if err != nil {
			return err
		}
		if err = s.submitActivation(ctx, s.user.RegistrationOTP, p); err != nil {
			return err
		}
		if err = s.last.rejectedWith("INVALID_VERIFICATION_CODE"); err != nil {
			return err
		}
		if err = s.assertPasswordRejected(ctx, p); err != nil {
			return err
		}
		return s.profile(ctx, s.client, s.accessToken)
	}))
}
