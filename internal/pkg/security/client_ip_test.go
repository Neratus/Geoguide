package security

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLoginClientIPResolver(t *testing.T) {
	r, err := NewClientIPResolver("172.20.0.4, 192.0.2.10")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, peer, forwarded, want string }{
		{"direct ignores spoofed header", "198.51.100.5:1234", "203.0.113.1", "198.51.100.5"},
		{"trusted proxy", "172.20.0.4:1234", "198.51.100.5", "198.51.100.5"},
		{"spoofed prefix", "172.20.0.4:1234", "203.0.113.1, 198.51.100.5", "198.51.100.5"},
		{"two trusted proxies", "172.20.0.4:1234", "198.51.100.5, 192.0.2.10", "198.51.100.5"},
		{"malformed header", "172.20.0.4:1234", "bad-address", "172.20.0.4"},
		{"ipv6", "[2001:db8::1]:1234", "203.0.113.1", "2001:db8::1"},
		{"mapped ipv4", "[::ffff:198.51.100.5]:1234", "", "198.51.100.5"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/", nil)
			req.RemoteAddr = tc.peer
			req.Header.Set("X-Forwarded-For", tc.forwarded)
			if got := r.Resolve(req); got != tc.want {
				t.Fatalf("got %s; want %s", got, tc.want)
			}
		})
	}
}

func TestLoginClientIPContext(t *testing.T) {
	r, err := NewClientIPResolver("")
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	req.RemoteAddr = "198.51.100.2:1234"
	r.Wrap(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if got := LoginClientIP(req.Context()); got != "198.51.100.2" {
			t.Fatalf("unexpected context IP: %s", got)
		}
	})).ServeHTTP(httptest.NewRecorder(), req)
}

func TestLoginClientIPRejectsUnsafeConfig(t *testing.T) {
	for _, raw := range []string{"0.0.0.0/0", "::/0", "bad-address", "127.0.0.1,"} {
		if _, err := NewClientIPResolver(raw); err == nil {
			t.Fatalf("accepted %q", raw)
		}
	}
}
