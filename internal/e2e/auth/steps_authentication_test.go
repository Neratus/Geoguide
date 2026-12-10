//go:build bdd

package authbdd

import (
	"context"
	"errors"
	"strings"

	"github.com/cucumber/godog"
)

func registerAuthenticationSteps(sc *godog.ScenarioContext) {
	sc.Step(`^the user authenticates using their (username|normalized email) and correct password$`, func(ctx context.Context, identifier string) error {
		s, err := stateFrom(ctx)
		if err != nil {
			return err
		}
		value := s.user.Username
		if identifier == "normalized email" {
			value = "  " + strings.ToUpper(s.user.Email) + "  "
		}
		_, err = s.login(ctx, s.client, value, s.user.Password)
		return err
	})
	sc.Step(`^authentication succeeds and an access token and refresh cookie are issued$`, stateStep(func(ctx context.Context, s *scenarioState) error {
		if !s.last.flag("requiresTwoFactor", false) || s.last.text("id") != s.user.ID {
			return errors.New("unexpected normal login identity or second factor state")
		}
		return s.assertAuthenticated(ctx)
	}))
	// Shared by the later 2FA and password-change features; verify an actual usable session.
	sc.Step(`^authentication succeeds(?: and the authenticated profile is accessible)?$`, stateStep(func(ctx context.Context, s *scenarioState) error { return s.assertAuthenticated(ctx) }))
	sc.Step(`^the authenticated profile is accessible$`, stateStep(func(ctx context.Context, s *scenarioState) error { return s.profile(ctx, s.client, s.accessToken) }))
	sc.Step(`^the user (?:authenticates using|submits) an incorrect password$`, stateStep(func(ctx context.Context, s *scenarioState) error { return s.loginWrongPassword(ctx) }))
	sc.Step(`^authentication is rejected with code "([A-Z_]+)"$`, func(ctx context.Context, code string) error {
		s, err := stateFrom(ctx)
		if err != nil {
			return err
		}
		return s.last.rejectedWith(code)
	})
	sc.Step(`^no session is issued$`, stateStep(func(_ context.Context, s *scenarioState) error { return s.assertNoSession() }))
	sc.Step(`^no new session is issued$`, stateStep(func(_ context.Context, s *scenarioState) error { return s.last.noNewSession() }))
	sc.Step(`^the visitor attempts to authenticate with the unused email and a candidate password$`, stateStep(func(ctx context.Context, s *scenarioState) error {
		_, err := s.login(ctx, s.client, s.user.Email, s.user.Password)
		return err
	}))
	sc.Step(`^the user refreshes the session using the current refresh cookie and CSRF header$`, stateStep(func(ctx context.Context, s *scenarioState) error {
		if err := s.saveSession(); err != nil {
			return err
		}
		return s.refresh(ctx, requestOptions{})
	}))
	sc.Step(`^a different refresh cookie and a usable access token are issued$`, stateStep(func(ctx context.Context, s *scenarioState) error { return s.assertRotated(ctx) }))
	sc.Step(`^the user repeats the refresh using the previous refresh cookie$`, stateStep(func(ctx context.Context, s *scenarioState) error {
		old := s.savedSession.Refresh
		if old == "" || old == s.client.refreshCookie() {
			return errors.New("missing distinct previous refresh cookie")
		}
		return s.refresh(ctx, requestOptions{RefreshOverride: &old})
	}))
	sc.Step(`^refresh is rejected$`, stateStep(func(_ context.Context, s *scenarioState) error { return s.last.assertRefreshRejected() }))
	sc.Step(`^the rotated session can no longer authenticate or refresh$`, stateStep(func(ctx context.Context, s *scenarioState) error {
		if s.client.refreshCookie() == s.savedSession.Refresh {
			return errors.New("rotated cookie unavailable")
		}
		return s.assertRevoked(ctx, s.client, sessionCredentials{Access: s.accessToken, Refresh: s.client.refreshCookie()})
	}))
	sc.Step(`^the user logs out using the refresh cookie and CSRF header$`, stateStep(func(ctx context.Context, s *scenarioState) error {
		if err := s.saveSession(); err != nil {
			return err
		}
		r, err := s.client.request(ctx, "POST", "/logout", nil, requestOptions{})
		s.last = r
		return err
	}))
	sc.Step(`^logout succeeds and clears the refresh cookie$`, stateStep(func(_ context.Context, s *scenarioState) error {
		if err := s.last.expectStatus(204); err != nil {
			return err
		}
		if !s.last.ClearedRefresh || s.client.refreshCookie() != "" {
			return errors.New("logout did not clear refresh cookie")
		}
		return s.last.noAuthenticationGrant()
	}))
	sc.Step(`^the saved access token and refresh cookie are rejected$`, stateStep(func(ctx context.Context, s *scenarioState) error {
		return s.assertRevoked(ctx, s.client, s.savedSession)
	}))
	sc.Step(`^the user attempts refresh without the CSRF header$`, stateStep(func(ctx context.Context, s *scenarioState) error {
		if err := s.saveSession(); err != nil {
			return err
		}
		return s.refresh(ctx, requestOptions{OmitCSRF: true})
	}))
	sc.Step(`^the user attempts refresh with a disallowed origin$`, stateStep(func(ctx context.Context, s *scenarioState) error {
		origin := "https://untrusted.invalid"
		return s.refresh(ctx, requestOptions{Origin: &origin})
	}))
	sc.Step(`^refresh is forbidden$`, stateStep(func(_ context.Context, s *scenarioState) error { return s.assertRefreshForbidden() }))
	sc.Step(`^the original refresh cookie remains usable with valid CSRF and origin$`, stateStep(func(ctx context.Context, s *scenarioState) error {
		if s.savedSession.Refresh == "" || s.client.refreshCookie() != s.savedSession.Refresh {
			return errors.New("original cookie missing before permitted refresh")
		}
		if err := s.refresh(ctx, requestOptions{}); err != nil {
			return err
		}
		return s.assertRotated(ctx)
	}))
}
