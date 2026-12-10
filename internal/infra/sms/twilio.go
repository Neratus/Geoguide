package sms

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Neratus/geoguide/internal/domain"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
	"github.com/Neratus/geoguide/internal/pkg/security"
)

type TwilioSender struct {
	account, key, secret, service string
	client                        *http.Client
}

var _ interfaces.SMSNotifier = (*TwilioSender)(nil)

func sid(prefix, value string) bool {
	return regexp.MustCompile("^" + prefix + "[0-9a-fA-F]{32}$").MatchString(value)
}

// NewFromEnv returns nil when disabled. Partial or unknown configuration fails startup.
func NewFromEnv() (interfaces.SMSNotifier, error) {
	switch os.Getenv("GEOGUIDE_SMS_PROVIDER") {
	case "", "disabled":
		return nil, nil
	case "twilio":
		account, key, secret, service := os.Getenv("GEOGUIDE_SMS_TWILIO_ACCOUNT_SID"), os.Getenv("GEOGUIDE_SMS_TWILIO_API_KEY"), os.Getenv("GEOGUIDE_SMS_TWILIO_API_SECRET"), os.Getenv("GEOGUIDE_SMS_TWILIO_MESSAGING_SERVICE_SID")
		if !sid("AC", account) || !sid("SK", key) || strings.TrimSpace(secret) == "" || !sid("MG", service) {
			return nil, errors.New("invalid Twilio SMS configuration")
		}
		return &TwilioSender{account: account, key: key, secret: secret, service: service, client: &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
	default:
		return nil, errors.New("unsupported SMS provider")
	}
}

func (s *TwilioSender) SendVerificationSMS(ctx context.Context, phone, code string, expiresAt time.Time) error {
	normalized, err := domain.NormalizePhone(phone)
	remaining := int(time.Until(expiresAt).Seconds())
	if err != nil || normalized != phone || !security.IsValidOTP(code) || remaining < 1 {
		return interfaces.ErrSMSPermanent
	}
	if remaining > 900 {
		remaining = 900
	}
	values := url.Values{"To": {phone}, "MessagingServiceSid": {s.service}, "Body": {"GeoGuide security code: " + code + ". Do not share it."}, "ValidityPeriod": {strconv.Itoa(remaining)}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.twilio.com/2010-04-01/Accounts/"+s.account+"/Messages.json", strings.NewReader(values.Encode()))
	if err != nil {
		return interfaces.ErrSMSPermanent
	}
	req.SetBasicAuth(s.key, s.secret)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := s.client.Do(req)
	if err != nil {
		return errors.New("SMS provider request failed")
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusCreated {
		return nil
	} // accepted by provider, not a delivery receipt
	if res.StatusCode == http.StatusTooManyRequests || res.StatusCode >= 500 {
		return errors.New("SMS provider temporarily unavailable")
	}
	return interfaces.ErrSMSPermanent
}
