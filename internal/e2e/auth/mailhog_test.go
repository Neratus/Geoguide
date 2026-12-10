package authbdd

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type mailPurpose string

const (
	registrationMail   mailPurpose = "registration"
	loginMail          mailPurpose = "login"
	recoveryMail       mailPurpose = "recovery"
	enrollmentMail     mailPurpose = "enrollment"
	passwordChangeMail mailPurpose = "password-change"
	managementMail     mailPurpose = "factor-management"
	contactChangeMail  mailPurpose = "contact-change"
)

type mailRule struct {
	subject string
	code    *regexp.Regexp
}

var codeParagraph = regexp.MustCompile(`(?i)<strong(?:\s[^>]*)?>\s*([0-9]{6})\s*</strong>`)
var mailRules = map[mailPurpose]mailRule{
	registrationMail:   {"Подтверждение email в GeoGuide", regexp.MustCompile(`Ваш код подтверждения:\s*<strong>\s*([0-9]{6})\s*</strong>`)},
	loginMail:          {"GeoGuide: код подтверждения входа", codeParagraph},
	recoveryMail:       {"Восстановление пароля", regexp.MustCompile(`(?i)<p\s+style="[^"]*letter-spacing:[^"]*">\s*([0-9]{6})\s*</p>`)},
	enrollmentMail:     {"GeoGuide: подключение двухфакторной аутентификации", codeParagraph},
	passwordChangeMail: {"GeoGuide: код подтверждения смены пароля", codeParagraph},
	managementMail:     {"GeoGuide: подтверждение изменения второго фактора", codeParagraph},
	contactChangeMail:  {"GeoGuide: подтверждение нового email", codeParagraph},
}

type mailAddress struct{ Mailbox, Domain string }
type mailItem struct {
	ID      string
	Created time.Time
	To      []mailAddress
	Raw     struct{ Data string }
}
type mailPage struct {
	Total int
	Items []mailItem
}
type mailMark struct {
	ids       map[string]bool
	since     time.Time
	recipient string
}
type mailClient struct {
	base string
	http *http.Client
}

func newMailClient(base string) *mailClient { return &mailClient{base: base, http: newHTTPClient(nil)} }
func (m *mailClient) messages(ctx context.Context, recipient string) ([]mailItem, error) {
	// MailHog search is substring based; enforce exact envelope recipient below.
	const size = 50
	var out []mailItem
	for start := 0; start < 1000; start += size {
		q := url.Values{"kind": {"to"}, "query": {recipient}, "start": {strconv.Itoa(start)}, "limit": {"50"}}
		req, err := http.NewRequestWithContext(ctx, "GET", m.base+"/api/v2/search?"+q.Encode(), nil)
		if err != nil {
			return nil, errors.New("cannot construct mail query")
		}
		res, err := m.http.Do(req)
		if err != nil {
			return nil, errors.New("MailHog transport failure")
		}
		data, readErr := readLimited(res.Body)
		res.Body.Close()
		if res.StatusCode != 200 || readErr != nil {
			return nil, errors.New("MailHog search unavailable")
		}
		var page mailPage
		if json.Unmarshal(data, &page) != nil {
			return nil, errors.New("invalid MailHog response")
		}
		for _, item := range page.Items {
			for _, to := range item.To {
				if strings.EqualFold(to.Mailbox+"@"+to.Domain, recipient) {
					out = append(out, item)
					break
				}
			}
		}
		if len(page.Items) < size || start+len(page.Items) >= page.Total {
			return out, nil
		}
	}
	return nil, errors.New("MailHog search pagination limit reached")
}

func (m *mailClient) mark(ctx context.Context, recipient string) (mailMark, error) {
	mark := mailMark{ids: map[string]bool{}, since: time.Now(), recipient: recipient}
	items, err := m.messages(ctx, recipient)
	if err != nil {
		return mark, err
	}
	for _, item := range items {
		mark.ids[item.ID] = true
	}
	return mark, nil
}

func decodedBody(header mail.Header, body io.Reader, depth int) (string, error) {
	if depth > 5 {
		return "", errors.New("mail nesting limit")
	}
	media, params, err := mime.ParseMediaType(header.Get("Content-Type"))
	if err != nil {
		return "", errors.New("invalid mail type")
	}
	switch strings.ToLower(header.Get("Content-Transfer-Encoding")) {
	case "quoted-printable":
		body = quotedprintable.NewReader(body)
	case "base64":
		body = base64.NewDecoder(base64.StdEncoding, body)
	}
	if strings.HasPrefix(media, "multipart/") {
		if params["boundary"] == "" {
			return "", errors.New("missing mail boundary")
		}
		reader := multipart.NewReader(body, params["boundary"])
		var combined strings.Builder
		for {
			part, err := reader.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				return "", errors.New("invalid mail multipart")
			}
			v, err := decodedBody(mail.Header(part.Header), part, depth+1)
			part.Close()
			if err != nil {
				return "", err
			}
			combined.WriteString(v)
			if combined.Len() > maxBody {
				return "", errors.New("mail too large")
			}
		}
		return combined.String(), nil
	}
	if media != "text/html" && media != "text/plain" {
		return "", nil
	}
	data, err := readLimited(body)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func extractCode(raw string, purpose mailPurpose) (string, bool, error) {
	rule, ok := mailRules[purpose]
	if !ok {
		return "", false, errors.New("unknown OTP purpose")
	}
	msg, err := mail.ReadMessage(strings.NewReader(raw))
	if err != nil {
		return "", false, nil
	}
	subject, err := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
	if err != nil || subject != rule.subject {
		return "", false, nil
	}
	body, err := decodedBody(msg.Header, msg.Body, 0)
	if err != nil {
		return "", true, errors.New("cannot decode matching OTP email")
	}
	matches := rule.code.FindAllStringSubmatch(body, -1)
	if len(matches) != 1 {
		return "", true, errors.New("matching OTP email does not contain exactly one code")
	}
	return matches[0][1], true, nil
}

func (m *mailClient) waitCode(ctx context.Context, mark mailMark, purpose mailPurpose) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	ticker := time.NewTicker(400 * time.Millisecond)
	defer ticker.Stop()
	for {
		items, err := m.messages(ctx, mark.recipient)
		if err == nil {
			code := ""
			for _, item := range items {
				if item.ID == "" || mark.ids[item.ID] || item.Created.IsZero() || item.Created.Before(mark.since.Add(-2*time.Second)) {
					continue
				}
				found, match, err := extractCode(item.Raw.Data, purpose)
				if err != nil {
					return "", err
				}
				if !match {
					continue
				}
				if code != "" && code != found {
					return "", errors.New("ambiguous OTP deliveries for same operation")
				}
				code = found
			}
			if code != "" {
				return code, nil
			}
		}
		select {
		case <-ctx.Done():
			return "", errors.New("timed out waiting for expected OTP email")
		case <-ticker.C:
		}
	}
}
