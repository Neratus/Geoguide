package security

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

type loginIPContextKey struct{}
type ClientIPResolver struct{ trusted []netip.Prefix }

func NewClientIPResolver(raw string) (*ClientIPResolver, error) {
	r := &ClientIPResolver{}
	if strings.TrimSpace(raw) == "" {
		return r, nil
	}
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		prefix, err := netip.ParsePrefix(part)
		if err != nil {
			ip, err := netip.ParseAddr(part)
			if err != nil || ip.Zone() != "" {
				return nil, fmt.Errorf("invalid trusted proxy address")
			}
			ip = ip.Unmap()
			prefix = netip.PrefixFrom(ip, ip.BitLen())
		}
		if prefix.Bits() == 0 || prefix.Addr().Is4In6() {
			return nil, fmt.Errorf("invalid trusted proxy prefix")
		}
		r.trusted = append(r.trusted, prefix.Masked())
	}
	return r, nil
}

func (r *ClientIPResolver) isTrusted(ip netip.Addr) bool {
	for _, prefix := range r.trusted {
		if prefix.Contains(ip) {
			return true
		}
	}
	return false
}

func (r *ClientIPResolver) Resolve(req *http.Request) string {
	host, _, err := net.SplitHostPort(req.RemoteAddr)
	if err != nil {
		host = req.RemoteAddr
	}
	peer, err := netip.ParseAddr(host)
	if err != nil || peer.Zone() != "" {
		return "unknown"
	}
	peer = peer.Unmap()
	if !r.isTrusted(peer) {
		return peer.String()
	}
	raw := strings.Join(req.Header.Values("X-Forwarded-For"), ",")
	if raw == "" || len(raw) > 4096 {
		return peer.String()
	}
	parts := strings.Split(raw, ",")
	if len(parts) > 32 {
		return peer.String()
	}
	// Walk from the trusted peer toward the first untrusted address.
	for i := len(parts) - 1; i >= 0; i-- {
		ip, err := netip.ParseAddr(strings.TrimSpace(parts[i]))
		if err != nil || ip.Zone() != "" {
			return peer.String()
		}
		ip = ip.Unmap()
		if !r.isTrusted(ip) {
			return ip.String()
		}
	}
	return peer.String()
}

func (r *ClientIPResolver) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		ctx := context.WithValue(req.Context(), loginIPContextKey{}, r.Resolve(req))
		next.ServeHTTP(w, req.WithContext(ctx))
	})
}

func LoginClientIP(ctx context.Context) string {
	if ip, ok := ctx.Value(loginIPContextKey{}).(string); ok {
		return ip
	}
	return "unknown"
}
