package authbdd

import (
	"context"
	"crypto/hmac"
	"crypto/sha1" // RFC 6238 / existing GeoGuide TOTP configuration, not password hashing.
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Match the dedicated stand, not production defaults. Keep synchronized with
// docker-compose.bdd.yml; the runner never changes rate-limit state.
const (
	passwordAttemptLimit = 5
	factorAttemptLimit   = 5
	loginWindow          = 10 * time.Second
	factorCooldown       = 2 * time.Second
)

var uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

type loginChallenge struct{ ID, Method, OTP string }

func waitDuration(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return errors.New("test timing wait cancelled")
	case <-timer.C:
		return nil
	}
}

// The authenticator consumes only the public enrollment URI. No database secret
// is read. GeoGuide uses SHA1, six digits and a 30-second step.
func parseTOTPSetup(raw string) ([]byte, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "otpauth" || u.Host != "totp" || u.User != nil || u.Fragment != "" {
		return nil, errors.New("invalid TOTP setup URI")
	}
	q := u.Query()
	if (q.Get("algorithm") != "" && !strings.EqualFold(q.Get("algorithm"), "SHA1")) || (q.Get("digits") != "" && q.Get("digits") != "6") || (q.Get("period") != "" && q.Get("period") != "30") {
		return nil, errors.New("unexpected TOTP parameters")
	}
	secret, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.TrimRight(strings.ToUpper(q.Get("secret")), "="))
	if err != nil || len(secret) < 16 {
		return nil, errors.New("invalid authenticator secret")
	}
	return secret, nil
}
func totpCode(secret []byte, step int64) (string, error) {
	if len(secret) < 16 || step < 0 {
		return "", errors.New("invalid authenticator input")
	}
	var counter [8]byte
	binary.BigEndian.PutUint64(counter[:], uint64(step))
	mac := hmac.New(sha1.New, secret)
	_, _ = mac.Write(counter[:])
	sum := mac.Sum(nil)
	offset := int(sum[len(sum)-1] & 15)
	return fmt.Sprintf("%06d", (binary.BigEndian.Uint32(sum[offset:offset+4])&0x7fffffff)%1000000), nil
}

func (s *scenarioState) enrollFactor(ctx context.Context, method string) error {
	if method != "email" && method != "totp" {
		return errors.New("unsupported test enrollment")
	}
	if err := s.verified(ctx); err != nil {
		return err
	}
	if err := s.authenticate(ctx); err != nil {
		return err
	}
	return s.enrollExistingFactor(ctx, method)
}

func (s *scenarioState) enrollExistingFactor(ctx context.Context, method string) error {
	if method != "email" && method != "totp" {
		return errors.New("unsupported test enrollment")
	}
	bearer := s.accessToken
	mark, err := s.mail.mark(ctx, s.user.Email)
	if err != nil {
		return err
	}
	r, err := s.client.request(ctx, "POST", "/2fa/enrollment/start", map[string]string{"currentPassword": s.user.Password, "method": method}, requestOptions{Bearer: bearer})
	if err != nil {
		return err
	}
	if err = r.expectStatus(200); err != nil {
		return err
	}
	if err = r.noNewSession(); err != nil {
		return err
	}
	id := r.text("challengeId")
	if !uuidPattern.MatchString(id) || r.text("method") != method || (r.text("currentFactorMethod") != "" && r.text("currentFactorMethod") != "none") {
		return errors.New("invalid initial factor enrollment state")
	}
	var code string
	if method == "email" {
		code, err = s.mail.waitCode(ctx, mark, enrollmentMail)
	} else {
		s.totpSecret, err = parseTOTPSetup(r.text("setupUri"))
		if err == nil {
			s.totpEnrollmentStep = time.Now().Unix() / 30
			code, err = totpCode(s.totpSecret, s.totpEnrollmentStep)
			s.totpEnrollmentCode = code
		}
	}
	if err != nil {
		return err
	}
	r, err = s.client.request(ctx, "POST", "/2fa/enrollment/complete", map[string]string{"challengeId": id, "code": code}, requestOptions{Bearer: bearer})
	if err != nil {
		return err
	}
	if err = r.expectStatus(200); err != nil {
		return err
	}
	if err = r.noAuthenticationGrant(); err != nil {
		return err
	}
	if !r.ClearedRefresh || s.client.refreshCookie() != "" {
		return errors.New("factor enrollment did not clear old session cookie")
	}
	// Enrollment increments auth_version. Explicitly present the old access token.
	r, err = s.client.request(ctx, "GET", "/profile", nil, requestOptions{Bearer: bearer})
	if err != nil {
		return err
	}
	if err = r.expectStatus(401); err != nil {
		return err
	}
	s.factorMethod = method
	s.accessToken = ""
	s.last = authResponse{}
	s.client, err = s.newClient()
	return err
}

// Mark mail before the login request. The assertion, not this action, decides
// whether the response is a challenge, a session, a proof or a rejection.
func (s *scenarioState) submitCurrentPassword(ctx context.Context) error {
	mark, err := s.mail.mark(ctx, s.user.Email)
	if err != nil {
		return err
	}
	s.loginMark = mark
	_, err = s.login(ctx, s.client, s.user.Email, s.user.Password)
	return err
}
func (s *scenarioState) captureLoginChallenge(method string) error {
	r := s.last
	if err := r.expectStatus(200); err != nil {
		return err
	}
	if !r.flag("requiresTwoFactor", true) || r.text("secondFactorMethod") != method || !uuidPattern.MatchString(r.text("challengeId")) || r.flag("requiresPasswordChange", true) || r.text("passwordChangeProof") != "" {
		return errors.New("expected scoped login second factor challenge")
	}
	if err := s.assertNoSession(); err != nil {
		return err
	}
	id := r.text("challengeId")
	if s.challenge.ID != id {
		s.challenge = loginChallenge{ID: id, Method: method}
	}
	return nil
}
func (s *scenarioState) readLoginOTP(ctx context.Context) error {
	if s.challenge.ID == "" || s.challenge.Method != "email" {
		return errors.New("email challenge missing")
	}
	if s.challenge.OTP != "" {
		return nil
	}
	var err error
	s.challenge.OTP, err = s.mail.waitCode(ctx, s.loginMark, loginMail)
	return err
}
func (s *scenarioState) activeEmailChallenge(ctx context.Context) error {
	if err := s.enrollFactor(ctx, "email"); err != nil {
		return err
	}
	if err := s.submitCurrentPassword(ctx); err != nil {
		return err
	}
	if err := s.captureLoginChallenge("email"); err != nil {
		return err
	}
	return s.readLoginOTP(ctx)
}
func (s *scenarioState) submitSecondFactor(ctx context.Context, id, code string) error {
	if !uuidPattern.MatchString(id) || code == "" {
		return errors.New("second factor request inputs unavailable")
	}
	r, err := s.client.request(ctx, "POST", "/2fa/verify", map[string]string{"challengeId": id, "code": code}, requestOptions{})
	s.last = r
	return err
}
func (s *scenarioState) submitCorrectLoginOTP(ctx context.Context) error {
	if err := s.readLoginOTP(ctx); err != nil {
		return err
	}
	return s.submitSecondFactor(ctx, s.challenge.ID, s.challenge.OTP)
}
func (s *scenarioState) submitWrongLoginOTP(ctx context.Context) error {
	if err := s.readLoginOTP(ctx); err != nil {
		return err
	}
	code, err := differentOTP(s.challenge.OTP)
	if err != nil {
		return err
	}
	return s.submitSecondFactor(ctx, s.challenge.ID, code)
}
func (s *scenarioState) submitFreshTOTP(ctx context.Context) error {
	if s.challenge.Method != "totp" || len(s.totpSecret) == 0 {
		return errors.New("TOTP challenge or authenticator missing")
	}
	// The enrollment code has already consumed its time step. Never replay it.
	ctx, cancel := context.WithTimeout(ctx, 70*time.Second)
	defer cancel()
	for {
		now := time.Now()
		step := now.Unix() / 30
		code, err := totpCode(s.totpSecret, step)
		if err != nil {
			return err
		}
		if step > s.totpEnrollmentStep && code != s.totpEnrollmentCode && now.Unix()%30 >= 1 && now.Unix()%30 < 27 {
			return s.submitSecondFactor(ctx, s.challenge.ID, code)
		}
		if err = waitDuration(ctx, time.Second); err != nil {
			return err
		}
	}
}

func (s *scenarioState) exhaustPasswords(ctx context.Context, aliases bool) error {
	wrong, err := differentPassword(s.user.Password)
	if err != nil {
		return err
	}
	for i := 0; i < passwordAttemptLimit; i++ {
		identifier := s.user.Email
		if aliases && i%2 == 0 {
			identifier = s.user.Username
		}
		r, err := s.login(ctx, s.client, identifier, wrong)
		if err != nil {
			return err
		}
		if err = r.rejectedWith("INVALID_CREDENTIALS"); err != nil {
			return fmt.Errorf("password failure %d: %w", i+1, err)
		}
		if err = s.assertNoSession(); err != nil {
			return err
		}
	}
	return nil
}
func (s *scenarioState) assertPasswordLimited(ctx context.Context, code string) error {
	if code != "RATE_LIMITED" {
		return errors.New("unexpected rate limit specification")
	}
	if err := s.submitCurrentPassword(ctx); err != nil {
		return err
	}
	if err := s.last.rejectedWith(code); err != nil {
		return err
	}
	if err := s.assertNoSession(); err != nil {
		return err
	}
	s.passwordBlockedAt = time.Now()
	return nil
}
func (s *scenarioState) waitPasswordWindow(ctx context.Context) error {
	if s.passwordBlockedAt.IsZero() {
		return errors.New("password limit has not been demonstrated")
	}
	// Wait from the rejected request, which is later than the creation of both
	// fixed-window counters. No Redis DEL/FLUSH or clock changes.
	return waitDuration(ctx, time.Until(s.passwordBlockedAt.Add(loginWindow+time.Second)))
}
func (s *scenarioState) exhaustChallenge(ctx context.Context) error {
	for i := 0; i < factorAttemptLimit; i++ {
		if err := s.submitWrongLoginOTP(ctx); err != nil {
			return err
		}
		expected := "INVALID_SECOND_FACTOR"
		if i == factorAttemptLimit-1 {
			expected = "RATE_LIMITED"
		}
		if err := s.last.rejectedWith(expected); err != nil {
			return fmt.Errorf("second factor failure %d: %w", i+1, err)
		}
		if err := s.assertNoSession(); err != nil {
			return err
		}
	}
	s.exhausted = s.challenge
	s.factorBlockedAt = time.Now()
	return nil
}
func (s *scenarioState) assertExhausted(ctx context.Context) error {
	if s.exhausted.ID == "" || s.challenge.ID != s.exhausted.ID {
		return errors.New("missing exhausted challenge")
	}
	if err := s.submitCorrectLoginOTP(ctx); err != nil {
		return err
	}
	if err := s.last.rejectedWith("RATE_LIMITED"); err != nil {
		return err
	}
	return s.assertNoSession()
}
func (s *scenarioState) waitFactorCooldown(ctx context.Context) error {
	if s.factorBlockedAt.IsZero() {
		return errors.New("factor limit has not been demonstrated")
	}
	// Five failures are below the aggregate ten and one issued challenge is
	// below five. Only the delivery cooldown needs to elapse for a new challenge.
	return waitDuration(ctx, time.Until(s.factorBlockedAt.Add(factorCooldown+time.Second)))
}
func (s *scenarioState) assertNewEmailChallenge() error {
	if err := s.captureLoginChallenge("email"); err != nil {
		return err
	}
	if s.exhausted.ID == "" || s.challenge.ID == s.exhausted.ID {
		return errors.New("new distinct challenge was not issued")
	}
	return nil
}
func (s *scenarioState) assertOldChallengeRejected(ctx context.Context) error {
	if s.exhausted.ID == "" || s.challenge.ID == s.exhausted.ID {
		return errors.New("missing distinct exhausted challenge")
	}
	if err := s.submitSecondFactor(ctx, s.exhausted.ID, s.exhausted.OTP); err != nil {
		return err
	}
	if err := s.last.rejectedWith("INVALID_SECOND_FACTOR"); err != nil {
		return err
	}
	return s.assertNoSession()
}
