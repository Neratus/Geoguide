package authbdd

import (
	"context"
	"errors"
	"fmt"
	"net/http"
)

// State only; values must never be embedded in assertion errors or reports.
type sessionCredentials struct{ Access, Refresh string }
type recoveryCredentials struct{ ID, OTP, PreviousPassword, NewPassword string }

func differentPassword(current string) (string, error) {
	for i := 0; i < 3; i++ {
		p, err := newPassword()
		if err != nil {
			return "", err
		}
		if p != current {
			return p, nil
		}
	}
	return "", errors.New("cannot generate distinct password")
}

func differentOTP(code string) (string, error) {
	if len(code) != 6 {
		return "", errors.New("expected six-digit OTP")
	}
	for _, c := range code {
		if c < '0' || c > '9' {
			return "", errors.New("expected numeric OTP")
		}
	}
	b := []byte(code)
	b[0] = '0' + (b[0]-'0'+1)%10
	return string(b), nil
}

func (r authResponse) noAuthenticationGrant() error {
	if err := r.noNewSession(); err != nil {
		return err
	}
	if r.text("challengeId") != "" || r.text("passwordChangeProof") != "" || r.flag("requiresTwoFactor", true) || r.flag("requiresPasswordChange", true) {
		return errors.New("unexpected authentication challenge or password proof")
	}
	return nil
}

// Public error codes are checked together with their actual HTTP statuses.
// A 5xx, an unrelated 4xx or an empty success can never satisfy a rejection.
func (r authResponse) rejectedWith(code string) error {
	statuses := map[string]int{
		"INVALID_CREDENTIALS": 401, "INVALID_SECOND_FACTOR": 401, "INVALID_SESSION": 401,
		"ACCOUNT_BLOCKED": 403, "EMAIL_NOT_VERIFIED": 403, "RATE_LIMITED": 429,
		"INVALID_VERIFICATION_CODE": 400, "VERIFICATION_EXPIRED": 400,
		"INVALID_INPUT": 400, "PASSWORD_REUSE": 400, "INVALID_PASSWORD_CHANGE_PROOF": 400,
	}
	status, ok := statuses[code]
	if !ok {
		return fmt.Errorf("unsupported expected error code %s", code)
	}
	if err := r.expectStatus(status); err != nil {
		return err
	}
	if err := r.expectCode(code); err != nil {
		return err
	}
	if err := r.noAuthenticationGrant(); err != nil {
		return err
	}
	if code == "INVALID_CREDENTIALS" {
		// Same generic response contract for known/unknown identifiers, no identity fields.
		if r.text("error") != "invalid identifier or password" || len(r.Body) != 2 {
			return errors.New("invalid credentials response is not generic")
		}
	}
	return nil
}

func (s *scenarioState) assertNoSession() error {
	if err := s.last.noNewSession(); err != nil {
		return err
	}
	if s.client.refreshCookie() != "" {
		return errors.New("unexpected refresh cookie in unauthenticated client")
	}
	return nil
}

func (s *scenarioState) assertPendingRegistration() error {
	if err := s.last.expectStatus(http.StatusCreated); err != nil {
		return err
	}
	if s.user.ID == "" || s.user.VerificationID == "" || !s.last.flag("emailVerified", false) || s.last.text("deliveryStatus") != "pending" {
		return errors.New("registration response is not pending")
	}
	if err := s.last.noAuthenticationGrant(); err != nil {
		return err
	}
	return s.assertNoSession()
}

func (s *scenarioState) submitActivation(ctx context.Context, code, password string) error {
	if s.user.VerificationID == "" || code == "" || password == "" {
		return errors.New("activation inputs unavailable")
	}
	r, err := s.client.request(ctx, "POST", "/verify", map[string]string{"verificationId": s.user.VerificationID, "code": code, "newPassword": password}, requestOptions{})
	s.last = r
	return err
}
func (s *scenarioState) assertActivation() error {
	if err := s.last.expectStatus(200); err != nil {
		return err
	}
	if !s.last.flag("emailVerified", true) {
		return errors.New("activation did not verify email")
	}
	if err := s.last.noAuthenticationGrant(); err != nil {
		return err
	}
	return s.assertNoSession()
}

func (s *scenarioState) assertAuthenticated(ctx context.Context) error {
	if err := s.last.normalSession(s.client); err != nil {
		return err
	}
	s.accessToken = s.last.text("token")
	return s.profile(ctx, s.client, s.accessToken)
}

func (s *scenarioState) loginWrongPassword(ctx context.Context) error {
	wrong, err := differentPassword(s.user.Password)
	if err != nil {
		return err
	}
	_, err = s.login(ctx, s.client, s.user.Email, wrong)
	return err
}

func (s *scenarioState) assertPasswordRejected(ctx context.Context, password string) error {
	if password == "" {
		return errors.New("previous password unavailable")
	}
	c, err := s.newClient()
	if err != nil {
		return err
	}
	// Do not change s.last: secondary checks are not the primary action under test.
	r, err := c.request(ctx, "POST", "/login", map[string]string{"identifier": s.user.Email, "password": password}, requestOptions{})
	if err != nil {
		return err
	}
	if err = r.rejectedWith("INVALID_CREDENTIALS"); err != nil {
		return err
	}
	if c.refreshCookie() != "" {
		return errors.New("rejected password issued refresh cookie")
	}
	return nil
}

func (s *scenarioState) assertOnlyPasswordAuthenticates(ctx context.Context, rejected string) error {
	if rejected == s.user.Password {
		return errors.New("passwords must differ")
	}
	if err := s.assertPasswordRejected(ctx, rejected); err != nil {
		return err
	}
	return s.authenticate(ctx)
}

func (s *scenarioState) requestRecovery(ctx context.Context, email string) (authResponse, error) {
	r, err := s.client.request(ctx, "POST", "/password/forgot", map[string]string{"email": email}, requestOptions{})
	s.last = r
	return r, err
}

func (r authResponse) acceptedRecovery() error {
	if err := r.expectStatus(http.StatusAccepted); err != nil {
		return err
	}
	if r.text("verificationId") == "" || r.text("message") != "If the account is eligible, recovery instructions will be sent" || len(r.Body) != 2 {
		return errors.New("recovery response is not generic")
	}
	return r.noAuthenticationGrant()
}

func (s *scenarioState) obtainRecoveryOTP(ctx context.Context) error {
	mark, err := s.mail.mark(ctx, s.user.Email)
	if err != nil {
		return err
	}
	r, err := s.requestRecovery(ctx, s.user.Email)
	if err != nil {
		return err
	}
	if err = r.acceptedRecovery(); err != nil {
		return err
	}
	code, err := s.mail.waitCode(ctx, mark, recoveryMail)
	if err != nil {
		return err
	}
	s.recovery = recoveryCredentials{ID: r.text("verificationId"), OTP: code, PreviousPassword: s.user.Password}
	return nil
}

func (s *scenarioState) submitRecovery(ctx context.Context, password string) error {
	if s.recovery.ID == "" || s.recovery.OTP == "" || password == "" {
		return errors.New("recovery inputs unavailable")
	}
	r, err := s.client.request(ctx, "POST", "/password/reset", map[string]string{"verificationId": s.recovery.ID, "code": s.recovery.OTP, "newPassword": password}, requestOptions{})
	s.last = r
	return err
}
func (s *scenarioState) assertRecovery() error {
	if err := s.last.expectStatus(200); err != nil {
		return err
	}
	return s.last.noAuthenticationGrant()
}
func (s *scenarioState) recoverPassword(ctx context.Context) error {
	if s.client.refreshCookie() != "" {
		if err := s.saveSession(); err != nil {
			return err
		}
		if err := s.freshClient(); err != nil {
			return err
		}
	}
	if err := s.obtainRecoveryOTP(ctx); err != nil {
		return err
	}
	p, err := differentPassword(s.user.Password)
	if err != nil {
		return err
	}
	if err = s.submitRecovery(ctx, p); err != nil {
		return err
	}
	if err = s.assertRecovery(); err != nil {
		return err
	}
	s.recovery.NewPassword = p
	s.user.Password = p
	return nil
}

func (s *scenarioState) saveSession() error {
	s.savedSession = sessionCredentials{Access: s.accessToken, Refresh: s.client.refreshCookie()}
	if s.savedSession.Access == "" || s.savedSession.Refresh == "" {
		return errors.New("no session to save")
	}
	return nil
}
func (s *scenarioState) refresh(ctx context.Context, opt requestOptions) error {
	r, err := s.client.request(ctx, "POST", "/refresh", nil, opt)
	s.last = r
	return err
}
func (s *scenarioState) assertRotated(ctx context.Context) error {
	if s.savedSession.Refresh == "" || s.client.refreshCookie() == s.savedSession.Refresh {
		return errors.New("refresh credential was not rotated")
	}
	if s.savedSession.Access == "" || s.last.text("token") == s.savedSession.Access {
		return errors.New("access token was not renewed")
	}
	return s.assertAuthenticated(ctx)
}
func (s *scenarioState) assertRefreshForbidden() error {
	if err := s.last.expectStatus(http.StatusForbidden); err != nil {
		return err
	}
	if err := s.last.noAuthenticationGrant(); err != nil {
		return err
	}
	if s.savedSession.Refresh == "" || s.client.refreshCookie() != s.savedSession.Refresh || s.last.ClearedRefresh {
		return errors.New("forbidden refresh changed the original cookie")
	}
	return nil
}
func (r authResponse) assertRefreshRejected() error {
	if err := r.expectStatus(http.StatusUnauthorized); err != nil {
		return err
	}
	if !r.ClearedRefresh {
		return errors.New("rejected refresh did not clear cookie")
	}
	return r.noAuthenticationGrant()
}
func (s *scenarioState) assertRevoked(ctx context.Context, c *authClient, saved sessionCredentials) error {
	if saved.Access == "" || saved.Refresh == "" {
		return errors.New("missing credentials for revocation check")
	}
	r, err := c.request(ctx, "GET", "/profile", nil, requestOptions{Bearer: saved.Access})
	if err != nil {
		return err
	}
	if err = r.expectStatus(http.StatusUnauthorized); err != nil {
		return err
	}
	if err = r.noAuthenticationGrant(); err != nil {
		return err
	}
	// Use the real jar when it still holds the tested cookie; otherwise send the
	// saved credential explicitly. This also proves rejection after cookie deletion.
	opt := requestOptions{}
	if c.refreshCookie() != saved.Refresh {
		opt.RefreshOverride = &saved.Refresh
	}
	r, err = c.request(ctx, "POST", "/refresh", nil, opt)
	if err != nil {
		return err
	}
	if err = r.assertRefreshRejected(); err != nil {
		return err
	}
	if opt.RefreshOverride == nil && c.refreshCookie() != "" {
		return errors.New("revoked cookie remains in jar")
	}
	return nil
}
