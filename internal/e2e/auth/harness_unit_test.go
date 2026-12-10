package authbdd

import (
	"context"
	"encoding/json"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestHarnessIdentity(t *testing.T) {
	a, e := newScenario()
	if e != nil {
		t.Fatal(e)
	}
	b, e := newScenario()
	if e != nil {
		t.Fatal(e)
	}
	defer a.cleanup()
	defer b.cleanup()
	if a.user.Email == b.user.Email || a.user.Password == b.user.Password || len(a.user.Password) < 15 || len(a.user.Password) > 72 || !strings.HasSuffix(a.user.Email, "@geoguide.test") {
		t.Fatal("unsafe technical identity")
	}
}
func TestHarnessHTTP(t *testing.T) {
	seen := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen++
		if r.URL.Path == authPath+"/login" {
			if r.Header.Get("Origin") != "http://allowed" || r.Header.Get("X-GeoGuide-CSRF") != "1" {
				t.Error("missing default headers")
			}
			http.SetCookie(w, &http.Cookie{Name: refreshName, Value: "fixture-cookie", Path: authPath, HttpOnly: true, SameSite: http.SameSiteStrictMode})
			fmt.Fprint(w, `{"token":"fixture-token","requiresTwoFactor":false}`)
			return
		}
		if r.URL.Path == authPath+"/refresh" {
			c, err := r.Cookie(refreshName)
			if err != nil || c.Value != "old-fixture" || r.Header.Get("X-GeoGuide-CSRF") != "" {
				t.Error("replay or CSRF option incorrect")
			}
			http.SetCookie(w, &http.Cookie{Name: refreshName, Path: authPath, MaxAge: -1})
			w.WriteHeader(401)
			fmt.Fprint(w, `{"message":"revoked"}`)
			return
		}
		if r.URL.Path == authPath+"/logout" {
			http.SetCookie(w, &http.Cookie{Name: refreshName, Path: authPath, MaxAge: -1})
			w.WriteHeader(204)
			return
		}
		t.Error("unexpected request")
	}))
	defer server.Close()
	c, e := newAuthClient(server.URL, "http://allowed")
	if e != nil {
		t.Fatal(e)
	}
	defer c.http.CloseIdleConnections()
	ctx := context.Background()
	r, e := c.request(ctx, "POST", "/login", map[string]string{"password": "synthetic"}, requestOptions{})
	if e != nil {
		t.Fatal(e)
	}
	if e = r.normalSession(c); e != nil {
		t.Fatal(e)
	}
	old := "old-fixture"
	r, e = c.request(ctx, "POST", "/refresh", nil, requestOptions{OmitCSRF: true, RefreshOverride: &old})
	if e != nil {
		t.Fatal(e)
	}
	if r.Status != 401 || !r.ClearedRefresh || c.refreshCookie() != "fixture-cookie" {
		t.Fatal("replay mutated live jar")
	}
	r, e = c.request(ctx, "POST", "/logout", nil, requestOptions{})
	if e != nil {
		t.Fatal(e)
	}
	if r.Status != 204 || c.refreshCookie() != "" || seen != 3 {
		t.Fatal("logout failed")
	}
}
func TestHarnessMail(t *testing.T) {
	makeMail := func(subject, body string) string {
		var b strings.Builder
		fmt.Fprintf(&b, "Subject: %s\r\nContent-Type: text/html; charset=UTF-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n", mime.BEncoding.Encode("UTF-8", subject))
		q := quotedprintable.NewWriter(&b)
		_, _ = q.Write([]byte(body))
		_ = q.Close()
		return b.String()
	}
	raw := makeMail(mailRules[registrationMail].subject, "<p>Ваш код подтверждения: <strong>001234</strong></p>")
	code, match, err := extractCode(raw, registrationMail)
	if err != nil || !match || code != "001234" {
		t.Fatal("registration MIME decode failed")
	}
	_, match, err = extractCode(raw, loginMail)
	if err != nil || match {
		t.Fatal("cross-purpose mail accepted")
	}
	raw = makeMail(mailRules[recoveryMail].subject, `<p style="font-size:28px;font-weight:bold;letter-spacing:4px">654321</p>`)
	code, match, err = extractCode(raw, recoveryMail)
	if err != nil || !match || code != "654321" {
		t.Fatal("recovery MIME decode failed")
	}
}

func TestHarnessMailCorrelation(t *testing.T) {
	recipient := "bdd@geoguide.test"
	now := time.Now()
	item := func(id, mailbox, subject, code string, created time.Time) mailItem {
		i := mailItem{ID: id, Created: created, To: []mailAddress{{Mailbox: mailbox, Domain: "geoguide.test"}}}
		i.Raw.Data = fmt.Sprintf("Subject: %s\r\nContent-Type: text/html; charset=UTF-8\r\n\r\n<p>Код подтверждения: <strong>%s</strong></p>", mime.BEncoding.Encode("UTF-8", subject), code)
		return i
	}
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v2/search" || r.URL.Query().Get("kind") != "to" || r.URL.Query().Get("query") != recipient {
			t.Error("mail query not scoped")
		}
		calls++
		old := item("previous", "bdd", mailRules[loginMail].subject, "111111", now)
		items := []mailItem{old}
		if calls > 1 {
			items = append(items,
				item("another-recipient", "otherbdd", mailRules[loginMail].subject, "222222", now),
				item("wrong-purpose", "bdd", mailRules[passwordChangeMail].subject, "333333", now),
				item("expired", "bdd", mailRules[loginMail].subject, "444444", now.Add(-time.Hour)),
				item("current", "bdd", mailRules[loginMail].subject, "000007", time.Now()))
		}
		_ = json.NewEncoder(w).Encode(mailPage{Total: len(items), Items: items})
	}))
	defer server.Close()
	m := newMailClient(server.URL)
	defer m.http.CloseIdleConnections()
	mark, err := m.mark(context.Background(), recipient)
	if err != nil {
		t.Fatal(err)
	}
	code, err := m.waitCode(context.Background(), mark, loginMail)
	if err != nil || code != "000007" {
		t.Fatal("wrong mail selected")
	}
}
