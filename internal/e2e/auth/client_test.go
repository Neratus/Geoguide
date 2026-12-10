package authbdd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"time"
)

const authPath = "/api/v1/auth"
const refreshName = "geoguide_refresh"
const maxBody = 2 << 20

type authClient struct {
	base   *url.URL
	origin string
	http   *http.Client
}

type requestOptions struct {
	Bearer          string
	Origin          *string // nil = allowed origin; pointer to empty string = absent
	OmitCSRF        bool
	RefreshOverride *string // isolate replay from the current cookie jar
}

type authResponse struct {
	Status              int
	Body                map[string]json.RawMessage
	IssuedRefresh       bool
	ClearedRefresh      bool
	RefreshAttributesOK bool
}

func newHTTPClient(jar http.CookieJar) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	return &http.Client{Transport: transport, Jar: jar, Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func newAuthClient(base, origin string) (*authClient, error) {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("invalid BDD API base URL")
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, errors.New("cannot create cookie jar")
	}
	return &authClient{base: u, origin: origin, http: newHTTPClient(jar)}, nil
}

func readLimited(r io.Reader) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, maxBody+1))
	if err != nil || len(b) > maxBody {
		return nil, errors.New("response unreadable or too large")
	}
	return b, nil
}

func (c *authClient) request(ctx context.Context, method, path string, payload any, opt requestOptions) (authResponse, error) {
	return c.requestAt(ctx, method, authPath+path, payload, opt)
}

func (c *authClient) requestAt(ctx context.Context, method, path string, payload any, opt requestOptions) (authResponse, error) {
	var result authResponse
	// Only fixed API paths; never follow redirects or put credentials in query strings.
	if !(strings.HasPrefix(path, authPath+"/") || path == "/api/v1/trips") || strings.ContainsAny(path, "?#%\\") || strings.Contains(path, "..") || strings.Contains(path, "//") {
		return result, errors.New("invalid auth path")
	}
	var body io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return result, errors.New("cannot encode auth request")
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base.String()+path, body)
	if err != nil {
		return result, errors.New("cannot construct auth request")
	}
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	origin := c.origin
	if opt.Origin != nil {
		origin = *opt.Origin
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if !opt.OmitCSRF {
		req.Header.Set("X-GeoGuide-CSRF", "1")
	}
	if opt.Bearer != "" {
		req.Header.Set("Authorization", "Bearer "+opt.Bearer)
	}
	client := c.http
	if opt.RefreshOverride != nil {
		// Copy client, not the jar. Replay must not destroy the live rotated cookie.
		clone := *c.http
		clone.Jar = nil
		client = &clone
		if *opt.RefreshOverride != "" {
			req.AddCookie(&http.Cookie{Name: refreshName, Value: *opt.RefreshOverride})
		}
	}
	res, err := client.Do(req)
	if err != nil {
		return result, fmt.Errorf("%s %s: transport failure", method, path)
	}
	defer res.Body.Close()
	result.Status = res.StatusCode
	for _, cookie := range res.Cookies() {
		if cookie.Name != refreshName {
			continue
		}
		if cookie.Value == "" || cookie.MaxAge < 0 {
			result.ClearedRefresh = true
			continue
		}
		result.IssuedRefresh = true
		result.RefreshAttributesOK = cookie.HttpOnly && cookie.SameSite == http.SameSiteStrictMode && cookie.Path == authPath && cookie.Domain == "" && cookie.Secure == (c.base.Scheme == "https")
	}
	data, err := readLimited(res.Body)
	if err != nil {
		return result, err
	}
	if len(bytes.TrimSpace(data)) != 0 {
		if err := json.Unmarshal(data, &result.Body); err != nil {
			return result, fmt.Errorf("%s %s: expected JSON (status %d)", method, path, res.StatusCode)
		}
	}
	return result, nil
}

func (c *authClient) refreshCookie() string {
	u := *c.base
	u.Path = authPath + "/refresh"
	for _, cookie := range c.http.Jar.Cookies(&u) {
		if cookie.Name == refreshName {
			return cookie.Value
		}
	}
	return ""
}

func (r authResponse) text(key string) string {
	var v string
	_ = json.Unmarshal(r.Body[key], &v)
	return v
}
func (r authResponse) flag(key string, want bool) bool {
	var v bool
	return len(r.Body[key]) > 0 && json.Unmarshal(r.Body[key], &v) == nil && string(r.Body[key]) != "null" && v == want
}
func (r authResponse) expectStatus(want int) error {
	if r.Status != want {
		return fmt.Errorf("expected HTTP %d, got %d", want, r.Status)
	}
	return nil
}
func (r authResponse) expectCode(want string) error {
	if r.text("code") != want {
		return fmt.Errorf("expected auth code %s (HTTP %d)", want, r.Status)
	}
	return nil
}
func (r authResponse) noNewSession() error {
	if r.IssuedRefresh || r.text("token") != "" || r.text("accessToken") != "" || r.text("refreshToken") != "" {
		return errors.New("unexpected session credentials in response")
	}
	return nil
}
func (r authResponse) normalSession(c *authClient) error {
	if err := r.expectStatus(200); err != nil {
		return err
	}
	if r.text("token") == "" || r.text("refreshToken") != "" || !r.IssuedRefresh || !r.RefreshAttributesOK || c.refreshCookie() == "" || r.text("challengeId") != "" || r.text("passwordChangeProof") != "" || r.flag("requiresTwoFactor", true) || r.flag("requiresPasswordChange", true) {
		return errors.New("expected normal session and valid refresh cookie")
	}
	return nil
}
