package authbdd

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"time"
)

const apiBase = "http://api:8080"
const mailBase = "http://mailhog:8025"
const allowedOrigin = "http://127.0.0.1:18095"

type technicalUser struct{ Username, Email, Password, ID, VerificationID, RegistrationOTP string }
type scenarioState struct {
	user                               technicalUser
	client                             *authClient
	clients                            []*authClient
	mail                               *mailClient
	registrationMark                   mailMark
	last                               authResponse
	accessToken                        string
	savedSession                       sessionCredentials
	otherPassword                      string
	recovery                           recoveryCredentials
	loginMark                          mailMark
	challenge, exhausted               loginChallenge
	totpSecret                         []byte
	totpEnrollmentStep                 int64
	totpEnrollmentCode                 string
	passwordBlockedAt, factorBlockedAt time.Time
	factorMethod                       string
	change                             passwordChangeState
	secondSession                      sessionCredentials
	secondClient                       *authClient
	unusedEmail                        string
	knownRecovery, unknownRecovery     authResponse
}

func randomBytes(n int) ([]byte, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return nil, errors.New("cannot generate technical credentials")
	}
	return b, nil
}
func newPassword() (string, error) {
	b, e := randomBytes(32)
	if e != nil {
		return "", e
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
func newScenario() (*scenarioState, error) {
	b, err := randomBytes(12)
	if err != nil {
		return nil, err
	}
	password, err := newPassword()
	if err != nil {
		return nil, err
	}
	username := "bdd_" + hex.EncodeToString(b)
	s := &scenarioState{user: technicalUser{Username: username, Email: username + "@geoguide.test", Password: password}, mail: newMailClient(mailBase)}
	s.client, err = s.newClient()
	if err != nil {
		return nil, err
	}
	return s, nil
}
func (s *scenarioState) newClient() (*authClient, error) {
	c, err := newAuthClient(apiBase, allowedOrigin)
	if err != nil {
		return nil, err
	}
	s.clients = append(s.clients, c)
	return c, nil
}
func (s *scenarioState) beginRegistration(ctx context.Context) error {
	if s.user.ID != "" {
		return errors.New("technical account already registered")
	}
	mark, err := s.mail.mark(ctx, s.user.Email)
	if err != nil {
		return err
	}
	r, err := s.client.request(ctx, "POST", "/register", map[string]string{"username": s.user.Username, "email": s.user.Email}, requestOptions{})
	if err != nil {
		return err
	}
	s.last = r
	if err = r.expectStatus(http.StatusCreated); err != nil {
		return err
	}
	s.user.ID = r.text("id")
	s.user.VerificationID = r.text("verificationId")
	if s.user.ID == "" || s.user.VerificationID == "" || r.text("username") != s.user.Username || r.text("email") != s.user.Email || !r.flag("emailVerified", false) || s.client.refreshCookie() != "" {
		return errors.New("invalid pending registration state")
	}
	if err = r.noNewSession(); err != nil {
		return err
	}
	s.registrationMark = mark
	return nil
}
func (s *scenarioState) readRegistrationOTP(ctx context.Context) error {
	if s.user.VerificationID == "" {
		return errors.New("registration has not started")
	}
	var err error
	s.user.RegistrationOTP, err = s.mail.waitCode(ctx, s.registrationMark, registrationMail)
	return err
}
func (s *scenarioState) register(ctx context.Context) error {
	if err := s.beginRegistration(ctx); err != nil {
		return err
	}
	return s.readRegistrationOTP(ctx)
}
func (s *scenarioState) activate(ctx context.Context) error {
	if err := s.submitActivation(ctx, s.user.RegistrationOTP, s.user.Password); err != nil {
		return err
	}
	return s.assertActivation()
}
func (s *scenarioState) verified(ctx context.Context) error {
	if err := s.register(ctx); err != nil {
		return err
	}
	return s.activate(ctx)
}
func (s *scenarioState) login(ctx context.Context, c *authClient, identifier, password string) (authResponse, error) {
	r, err := c.request(ctx, "POST", "/login", map[string]string{"identifier": identifier, "password": password}, requestOptions{})
	s.last = r
	return r, err
}
func (s *scenarioState) authenticate(ctx context.Context) error {
	r, err := s.login(ctx, s.client, s.user.Email, s.user.Password)
	if err != nil {
		return err
	}
	if err = r.normalSession(s.client); err != nil {
		return err
	}
	if !r.flag("requiresTwoFactor", false) {
		return errors.New("normal login did not explicitly finish second factor evaluation")
	}
	s.accessToken = r.text("token")
	return s.profile(ctx, s.client, s.accessToken)
}
func (s *scenarioState) profile(ctx context.Context, c *authClient, token string) error {
	r, err := c.request(ctx, "GET", "/profile", nil, requestOptions{Bearer: token})
	if err != nil {
		return err
	}
	if err = r.expectStatus(200); err != nil {
		return err
	}
	if r.text("id") != s.user.ID || r.text("email") != s.user.Email || !r.flag("emailVerified", true) {
		return errors.New("protected profile does not belong to technical account")
	}
	return nil
}
func (s *scenarioState) cleanup() error {
	// Independent bounded context: Godog may cancel the scenario on a failed step.
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	failed := false
	for _, c := range s.clients {
		if c.refreshCookie() != "" {
			r, err := c.request(ctx, "POST", "/logout", nil, requestOptions{})
			if err != nil || (r.Status != 204 && r.Status != 401) || c.refreshCookie() != "" {
				failed = true
			}
		}
		c.http.CloseIdleConnections()
	}
	s.mail.http.CloseIdleConnections()
	// Account rows, mail and Redis keys are destroyed with the suite's unique Compose project.
	// Do not delete arbitrary users or reset shared rate budgets from scenario hooks.
	s.user = technicalUser{}
	s.accessToken = ""
	s.last = authResponse{}
	s.registrationMark = mailMark{}
	s.savedSession = sessionCredentials{}
	s.otherPassword = ""
	s.recovery = recoveryCredentials{}
	s.loginMark = mailMark{}
	s.challenge = loginChallenge{}
	s.exhausted = loginChallenge{}
	clear(s.totpSecret)
	s.totpSecret = nil
	s.totpEnrollmentCode = ""
	s.totpEnrollmentStep = 0
	s.passwordBlockedAt = time.Time{}
	s.factorBlockedAt = time.Time{}
	s.factorMethod = ""
	s.change = passwordChangeState{}
	s.secondSession = sessionCredentials{}
	s.secondClient = nil
	s.unusedEmail = ""
	s.knownRecovery, s.unknownRecovery = authResponse{}, authResponse{}
	s.client = nil
	s.clients = nil
	if failed {
		return errors.New("scenario session cleanup failed")
	}
	return nil
}
