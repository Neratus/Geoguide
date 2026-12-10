//go:build bdd

package authbdd

import (
	"context"
	"github.com/cucumber/godog"
)

func registerLockoutSteps(sc *godog.ScenarioContext) {
	sc.Step(`^the user exhausts the configured password attempt limit( using both username and email)?$`, func(ctx context.Context, aliases string) error {
		s, err := stateFrom(ctx)
		if err != nil {
			return err
		}
		return s.exhaustPasswords(ctx, aliases != "")
	})
	sc.Step(`^a subsequent attempt with the correct password is rate limited$`, stateStep(func(ctx context.Context, s *scenarioState) error { return s.assertPasswordLimited(ctx, "RATE_LIMITED") }))
	sc.Step(`^correct credentials are rate limited with code "([A-Z_]+)"$`, func(ctx context.Context, code string) error {
		s, err := stateFrom(ctx)
		if err != nil {
			return err
		}
		return s.assertPasswordLimited(ctx, code)
	})
	sc.Step(`^the actual configured account and IP rate windows have expired$`, stateStep(func(ctx context.Context, s *scenarioState) error { return s.waitPasswordWindow(ctx) }))
	sc.Step(`^the user submits incorrect codes until the configured challenge attempt limit is exhausted$`, stateStep(func(ctx context.Context, s *scenarioState) error { return s.exhaustChallenge(ctx) }))
	sc.Step(`^the correct OTP for that challenge is rejected$`, stateStep(func(ctx context.Context, s *scenarioState) error { return s.assertExhausted(ctx) }))
	sc.Step(`^a technical user with an exhausted email login challenge$`, stateStep(func(ctx context.Context, s *scenarioState) error {
		if err := s.activeEmailChallenge(ctx); err != nil {
			return err
		}
		if err := s.exhaustChallenge(ctx); err != nil {
			return err
		}
		return s.assertExhausted(ctx)
	}))
	sc.Step(`^the configured second factor aggregate limits and cooldown permit a new challenge$`, stateStep(func(ctx context.Context, s *scenarioState) error { return s.waitFactorCooldown(ctx) }))
	sc.Step(`^a new email login challenge is issued$`, stateStep(func(_ context.Context, s *scenarioState) error { return s.assertNewEmailChallenge() }))
	sc.Step(`^the exhausted challenge remains unusable$`, stateStep(func(ctx context.Context, s *scenarioState) error { return s.assertOldChallengeRejected(ctx) }))
	sc.Step(`^the user submits the correct OTP for the new challenge$`, stateStep(func(ctx context.Context, s *scenarioState) error { return s.submitCorrectLoginOTP(ctx) }))
	sc.Step(`^a verified technical user blocked by moderation$`, stateStep(func(ctx context.Context, s *scenarioState) error {
		if err := s.verified(ctx); err != nil {
			return err
		}
		return s.blockByModeration(ctx)
	}))
	sc.Step(`^the visitor requests password recovery for the blocked account$`, stateStep(func(ctx context.Context, s *scenarioState) error {
		_, err := s.requestRecovery(ctx, s.user.Email)
		return err
	}))
	sc.Step(`^the response does not disclose account eligibility$`, stateStep(func(_ context.Context, s *scenarioState) error { return s.last.acceptedRecovery() }))
	sc.Step(`^the moderation block remains in force$`, stateStep(func(ctx context.Context, s *scenarioState) error { return s.assertModerationStillBlocked(ctx) }))
}
