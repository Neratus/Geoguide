package authbdd

import (
	"context"
	"encoding/base64"
	"errors"
	"time"
)

type passwordChangeState struct {
	proof, bearer, previous, next string
}

func (s *scenarioState) freshClient() error {
	c, err := s.newClient()
	if err != nil {
		return err
	}
	s.client = c
	s.accessToken = ""
	return nil
}

func validProof(raw string) bool {
	b, err := base64.RawURLEncoding.Strict().DecodeString(raw)
	return err == nil && len(b) == 32 && base64.RawURLEncoding.EncodeToString(b) == raw
}

func (s *scenarioState) captureChangeProof(due bool, bearer string) error {
	r := s.last
	if err := r.expectStatus(200); err != nil {
		return err
	}
	if !r.flag("requiresTwoFactor", false) || !validProof(r.text("passwordChangeProof")) || r.text("challengeId") != "" {
		return errors.New("restricted password proof missing")
	}
	expires, err := time.Parse(time.RFC3339Nano, r.text("expiresAt"))
	if err != nil || !expires.After(time.Now()) || expires.After(time.Now().Add(6*time.Minute)) {
		return errors.New("invalid password proof expiry")
	}
	if err = r.noNewSession(); err != nil {
		return err
	}
	if due {
		if bearer != "" || !r.flag("requiresPasswordChange", true) || !r.ClearedRefresh || s.client.refreshCookie() != "" {
			return errors.New("due proof issued with unexpected session state")
		}
	} else if bearer == "" || r.flag("requiresPasswordChange", true) || r.ClearedRefresh || s.client.refreshCookie() == "" {
		return errors.New("voluntary proof did not preserve originating session")
	}
	s.change = passwordChangeState{proof: r.text("passwordChangeProof"), bearer: bearer, previous: s.user.Password}
	return nil
}

func (s *scenarioState) proofCannotAccess(ctx context.Context) error {
	if !validProof(s.change.proof) {
		return errors.New("proof unavailable")
	}
	r, err := s.client.request(ctx, "GET", "/profile", nil, requestOptions{Bearer: s.change.proof})
	if err != nil {
		return err
	}
	if err = r.expectStatus(401); err != nil {
		return err
	}
	if err = r.noAuthenticationGrant(); err != nil {
		return err
	}
	r, err = s.client.requestAt(ctx, "GET", "/api/v1/trips", nil, requestOptions{Bearer: s.change.proof})
	if err != nil {
		return err
	}
	if err = r.expectStatus(401); err != nil {
		return err
	}
	return r.noAuthenticationGrant()
}

func (s *scenarioState) startVoluntary(ctx context.Context, password string) error {
	if s.accessToken == "" {
		return errors.New("originating session missing")
	}
	r, err := s.client.request(ctx, "POST", "/password/change/start", map[string]string{"currentPassword": password}, requestOptions{Bearer: s.accessToken})
	s.last = r
	return err
}

func (s *scenarioState) obtainVoluntaryProof(ctx context.Context) error {
	// This flow is intentionally explicit: a session is not a substitute for fresh factor proof.
	mark, err := s.mail.mark(ctx, s.user.Email)
	if err != nil {
		return err
	}
	bearer := s.accessToken
	if err = s.startVoluntary(ctx, s.user.Password); err != nil {
		return err
	}
	if s.factorMethod == "email" {
		r := s.last
		if err = r.expectStatus(200); err != nil {
			return err
		}
		if !r.flag("requiresTwoFactor", true) || r.text("secondFactorMethod") != "email" || !uuidPattern.MatchString(r.text("challengeId")) || r.text("passwordChangeProof") != "" {
			return errors.New("fresh password-change challenge missing")
		}
		if err = r.noNewSession(); err != nil {
			return err
		}
		code, e := s.mail.waitCode(ctx, mark, passwordChangeMail)
		if e != nil {
			return e
		}
		s.last, err = s.client.request(ctx, "POST", "/password/change/verify", map[string]string{"challengeId": r.text("challengeId"), "code": code}, requestOptions{Bearer: bearer})
		if err != nil {
			return err
		}
	} else if s.factorMethod != "" {
		return errors.New("unsupported voluntary factor in this suite")
	}
	return s.captureChangeProof(false, bearer)
}

func (s *scenarioState) submitChange(ctx context.Context, password string) error {
	if !validProof(s.change.proof) {
		return errors.New("change proof unavailable")
	}
	r, err := s.client.request(ctx, "POST", "/password/change", map[string]string{"passwordChangeProof": s.change.proof, "newPassword": password}, requestOptions{Bearer: s.change.bearer})
	s.last = r
	return err
}
func (s *scenarioState) assertChangeSuccess() error {
	if err := s.last.expectStatus(204); err != nil {
		return err
	}
	if !s.last.ClearedRefresh || s.client.refreshCookie() != "" || len(s.last.Body) != 0 {
		return errors.New("password change did not clear session without response credentials")
	}
	return s.last.noAuthenticationGrant()
}
func (s *scenarioState) completeNewPassword(ctx context.Context) error {
	p, err := differentPassword(s.user.Password)
	if err != nil {
		return err
	}
	if err = s.submitChange(ctx, p); err != nil {
		return err
	}
	if err = s.assertChangeSuccess(); err != nil {
		return err
	}
	s.change.next = p
	s.user.Password = p
	s.accessToken = ""
	return nil
}
func (s *scenarioState) rejectOldProof(ctx context.Context) error {
	p, err := differentPassword(s.user.Password)
	if err != nil {
		return err
	}
	if err = s.submitChange(ctx, p); err != nil {
		return err
	}
	if err = s.last.rejectedWith("INVALID_PASSWORD_CHANGE_PROOF"); err != nil {
		return err
	}
	return s.assertNoSession()
}

func (s *scenarioState) startOnlyNewPassword(ctx context.Context, old string) error {
	if old == "" || old == s.user.Password {
		return errors.New("distinct prior password missing")
	}
	if err := s.assertPasswordRejected(ctx, old); err != nil {
		return err
	}
	if err := s.freshClient(); err != nil {
		return err
	}
	if s.factorMethod == "email" {
		if err := waitDuration(ctx, factorCooldown+time.Second); err != nil {
			return err
		}
	}
	if err := s.submitCurrentPassword(ctx); err != nil {
		return err
	}
	if s.factorMethod == "email" {
		return s.captureLoginChallenge("email")
	}
	return s.assertAuthenticated(ctx)
}
func (s *scenarioState) finishFreshFactor(ctx context.Context) error {
	if s.factorMethod != "email" {
		return errors.New("email factor not configured")
	}
	if err := s.submitCorrectLoginOTP(ctx); err != nil {
		return err
	}
	return s.assertAuthenticated(ctx)
}
func (s *scenarioState) assertRecoverySuccess() error {
	if err := s.assertRecovery(); err != nil {
		return err
	}
	if s.last.text("message") != "Password reset successfully. Sign in again." || s.recovery.NewPassword == "" || s.recovery.NewPassword != s.user.Password {
		return errors.New("recovery completion state mismatch")
	}
	return nil
}
