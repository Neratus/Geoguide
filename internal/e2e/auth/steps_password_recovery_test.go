//go:build bdd

package authbdd

import (
	"context"
	"encoding/hex"
	"errors"

	"github.com/cucumber/godog"
)

func registerPasswordRecoverySteps(sc *godog.ScenarioContext) {
	sc.Step(`^password recovery succeeds$`, stateStep(func(_ context.Context, s *scenarioState) error { return s.assertRecoverySuccess() }))
	sc.Step(`^the previous access token and refresh cookie are rejected$`, stateStep(func(ctx context.Context, s *scenarioState) error {
		return s.assertRevoked(ctx, s.client, s.savedSession)
	}))
	sc.Step(`^only the recovered password can start authentication$`, stateStep(func(ctx context.Context, s *scenarioState) error {
		return s.startOnlyNewPassword(ctx, s.recovery.PreviousPassword)
	}))
	sc.Step(`^the user submits the recovered password$`, stateStep(func(ctx context.Context, s *scenarioState) error {
		if s.recovery.NewPassword == "" || s.recovery.NewPassword != s.user.Password {
			return errors.New("recovered password missing")
		}
		if err := s.freshClient(); err != nil {
			return err
		}
		return s.submitCurrentPassword(ctx)
	}))
	sc.Step(`^a verified technical user and an unused email address$`, stateStep(func(ctx context.Context, s *scenarioState) error {
		if err := s.verified(ctx); err != nil {
			return err
		}
		b, err := randomBytes(12)
		if err != nil {
			return err
		}
		s.unusedEmail = "bdd_unused_" + hex.EncodeToString(b) + "@geoguide.test"
		return nil
	}))
	sc.Step(`^the visitor requests password recovery for each address$`, stateStep(func(ctx context.Context, s *scenarioState) error {
		var err error
		s.knownRecovery, err = s.requestRecovery(ctx, s.user.Email)
		if err != nil {
			return err
		}
		s.unknownRecovery, err = s.requestRecovery(ctx, s.unusedEmail)
		return err
	}))
	sc.Step(`^both responses have the same generic accepted response shape$`, stateStep(func(_ context.Context, s *scenarioState) error {
		if err := s.knownRecovery.acceptedRecovery(); err != nil {
			return err
		}
		if err := s.unknownRecovery.acceptedRecovery(); err != nil {
			return err
		}
		if !uuidPattern.MatchString(s.knownRecovery.text("verificationId")) || !uuidPattern.MatchString(s.unknownRecovery.text("verificationId")) || s.knownRecovery.text("verificationId") == s.unknownRecovery.text("verificationId") {
			return errors.New("generic recovery identifiers invalid")
		}
		return s.assertNoSession()
	}))
	sc.Step(`^a technical user who completed password recovery$`, stateStep(func(ctx context.Context, s *scenarioState) error {
		if err := s.verified(ctx); err != nil {
			return err
		}
		return s.recoverPassword(ctx)
	}))
	sc.Step(`^the visitor repeats the recovery completion with a different password$`, stateStep(func(ctx context.Context, s *scenarioState) error {
		p, err := differentPassword(s.user.Password)
		if err != nil {
			return err
		}
		s.otherPassword = p
		return s.submitRecovery(ctx, p)
	}))
	sc.Step(`^password recovery is rejected$`, stateStep(func(ctx context.Context, s *scenarioState) error {
		if err := s.last.rejectedWith("INVALID_VERIFICATION_CODE"); err != nil {
			return err
		}
		if err := s.assertNoSession(); err != nil {
			return err
		}
		return s.assertPasswordRejected(ctx, s.otherPassword)
	}))
}
