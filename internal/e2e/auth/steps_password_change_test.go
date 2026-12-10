//go:build bdd

package authbdd

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/cucumber/godog"
)

func (s *scenarioState) dueProofSetup(ctx context.Context) error {
	if err := s.verified(ctx); err != nil {
		return err
	}
	if err := s.agePassword(ctx); err != nil {
		return err
	}
	if err := s.submitCurrentPassword(ctx); err != nil {
		return err
	}
	return s.captureChangeProof(true, "")
}

func (s *scenarioState) twoSessions(ctx context.Context) error {
	if err := s.verified(ctx); err != nil {
		return err
	}
	if err := s.authenticate(ctx); err != nil {
		return err
	}
	if err := s.saveSession(); err != nil {
		return err
	}
	first, firstAccess := s.client, s.accessToken
	if err := s.freshClient(); err != nil {
		return err
	}
	if err := s.authenticate(ctx); err != nil {
		return err
	}
	s.secondClient = s.client
	s.secondSession = sessionCredentials{Access: s.accessToken, Refresh: s.client.refreshCookie()}
	if s.secondSession.Access == s.savedSession.Access || s.secondSession.Refresh == s.savedSession.Refresh {
		return errors.New("sessions are not independent")
	}
	s.client, s.accessToken = first, firstAccess
	return nil
}

func (s *scenarioState) useDisabledPolicy(ctx context.Context) error {
	if err := s.verified(ctx); err != nil {
		return err
	}
	if err := s.agePassword(ctx); err != nil {
		return err
	}
	// Only this scenario targets a second real API process, with max age=0.
	c, err := newAuthClient("http://api-no-expiry:8080", allowedOrigin)
	if err != nil {
		return err
	}
	s.clients = append(s.clients, c)
	readyCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	for {
		req, e := http.NewRequestWithContext(readyCtx, "GET", c.base.String()+"/ready", nil)
		if e != nil {
			return e
		}
		res, e := c.http.Do(req)
		if e == nil {
			res.Body.Close()
			if res.StatusCode == 200 {
				break
			}
		}
		if e = waitDuration(readyCtx, time.Second); e != nil {
			return errors.New("disabled-policy API not ready")
		}
	}
	s.client = c
	return nil
}

func registerPasswordChangeSteps(sc *godog.ScenarioContext) {
	sc.Step(`^a verified technical user with email second factor enabled and a due password$`, stateStep(func(ctx context.Context, s *scenarioState) error {
		if err := s.enrollFactor(ctx, "email"); err != nil {
			return err
		}
		return s.agePassword(ctx)
	}))
	sc.Step(`^a restricted password change proof is issued without access or refresh credentials$`, stateStep(func(_ context.Context, s *scenarioState) error { return s.captureChangeProof(true, "") }))
	sc.Step(`^the proof cannot access protected business operations$`, stateStep(func(ctx context.Context, s *scenarioState) error { return s.proofCannotAccess(ctx) }))
	sc.Step(`^the user changes the password using the proof and a valid (?:new|different) password$`, stateStep(func(ctx context.Context, s *scenarioState) error { return s.completeNewPassword(ctx) }))
	sc.Step(`^password change succeeds(?: without issuing a session)?$`, stateStep(func(_ context.Context, s *scenarioState) error { return s.assertChangeSuccess() }))
	sc.Step(`^the proof cannot be reused$`, stateStep(func(ctx context.Context, s *scenarioState) error { return s.rejectOldProof(ctx) }))
	sc.Step(`^only the new password can start authentication$`, stateStep(func(ctx context.Context, s *scenarioState) error {
		return s.startOnlyNewPassword(ctx, s.change.previous)
	}))
	sc.Step(`^the user authenticates using the new password and a fresh second factor$`, stateStep(func(ctx context.Context, s *scenarioState) error { return s.finishFreshFactor(ctx) }))
	sc.Step(`^an authenticated technical user with password lifetime enforcement enabled$`, stateStep(func(ctx context.Context, s *scenarioState) error {
		if err := s.verified(ctx); err != nil {
			return err
		}
		if err := s.authenticate(ctx); err != nil {
			return err
		}
		return s.saveSession()
	}))
	sc.Step(`^the password becomes due according to the test policy$`, stateStep(func(ctx context.Context, s *scenarioState) error { return s.agePassword(ctx) }))
	sc.Step(`^the saved access token and refresh cookie cannot authorize normal operations$`, stateStep(func(ctx context.Context, s *scenarioState) error {
		return s.assertRevoked(ctx, s.client, s.savedSession)
	}))
	sc.Step(`^reauthentication is required to obtain a password change proof$`, stateStep(func(ctx context.Context, s *scenarioState) error {
		if err := s.freshClient(); err != nil {
			return err
		}
		if err := s.submitCurrentPassword(ctx); err != nil {
			return err
		}
		return s.captureChangeProof(true, "")
	}))
	sc.Step(`^a technical user authenticated in two independent sessions$`, stateStep(func(ctx context.Context, s *scenarioState) error { return s.twoSessions(ctx) }))
	sc.Step(`^the user completes an authenticated password change with the current password and any required fresh second factor$`, stateStep(func(ctx context.Context, s *scenarioState) error {
		if err := s.obtainVoluntaryProof(ctx); err != nil {
			return err
		}
		return s.completeNewPassword(ctx)
	}))
	sc.Step(`^both previous access tokens and refresh cookies are rejected$`, stateStep(func(ctx context.Context, s *scenarioState) error {
		if s.secondClient == nil {
			return errors.New("second session missing")
		}
		if err := s.assertRevoked(ctx, s.client, s.savedSession); err != nil {
			return err
		}
		return s.assertRevoked(ctx, s.secondClient, s.secondSession)
	}))
	sc.Step(`^the user requests voluntary password change using an incorrect current password$`, stateStep(func(ctx context.Context, s *scenarioState) error {
		p, err := differentPassword(s.user.Password)
		if err != nil {
			return err
		}
		return s.startVoluntary(ctx, p)
	}))
	sc.Step(`^the request is rejected$`, stateStep(func(_ context.Context, s *scenarioState) error { return s.last.rejectedWith("INVALID_CREDENTIALS") }))
	sc.Step(`^the password is unchanged$`, stateStep(func(ctx context.Context, s *scenarioState) error {
		if err := s.profile(ctx, s.client, s.accessToken); err != nil {
			return err
		}
		if err := s.freshClient(); err != nil {
			return err
		}
		return s.authenticate(ctx)
	}))
	sc.Step(`^a technical user with a valid restricted password change proof$`, stateStep(func(ctx context.Context, s *scenarioState) error { return s.dueProofSetup(ctx) }))
	sc.Step(`^the user attempts to change to a password that violates the password policy$`, stateStep(func(ctx context.Context, s *scenarioState) error { return s.submitChange(ctx, "short") }))
	sc.Step(`^password change is rejected with code "([A-Z_]+)"$`, func(ctx context.Context, code string) error {
		s, err := stateFrom(ctx)
		if err != nil {
			return err
		}
		if err = s.last.rejectedWith(code); err != nil {
			return err
		}
		return s.assertNoSession()
	})
	sc.Step(`^the user attempts to change to the current password$`, stateStep(func(ctx context.Context, s *scenarioState) error { return s.submitChange(ctx, s.user.Password) }))
	sc.Step(`^the user completes a separate authorized password recovery$`, stateStep(func(ctx context.Context, s *scenarioState) error { return s.recoverPassword(ctx) }))
	sc.Step(`^attempts to use the previous change proof$`, stateStep(func(ctx context.Context, s *scenarioState) error {
		p, err := differentPassword(s.user.Password)
		if err != nil {
			return err
		}
		return s.submitChange(ctx, p)
	}))
	sc.Step(`^a verified technical user with an old password and password lifetime enforcement disabled$`, stateStep(func(ctx context.Context, s *scenarioState) error { return s.useDisabledPolicy(ctx) }))
	sc.Step(`^the user submits the correct password and any required second factor$`, stateStep(func(ctx context.Context, s *scenarioState) error { return s.submitCurrentPassword(ctx) }))
	sc.Step(`^authentication succeeds without requiring a password change$`, stateStep(func(ctx context.Context, s *scenarioState) error { return s.assertAuthenticated(ctx) }))
}
