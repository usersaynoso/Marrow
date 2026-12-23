package auth

import (
	"net"
	"net/http"
	"net/netip"
	"strings"

	"github.com/usersaynoso/marrow/internal/netguard"
)

// ParseCIDRs parses a list of CIDRs or bare IPs, skipping blanks.
func ParseCIDRs(list []string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, s := range list {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if !strings.Contains(s, "/") {
			ip, err := netip.ParseAddr(s)
			if err != nil {
				return nil, err
			}
			out = append(out, netip.PrefixFrom(ip.Unmap(), ip.Unmap().BitLen()))
			continue
		}
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return nil, err
		}
		out = append(out, p.Masked())
	}
	return out, nil
}

func inPrefixes(ip netip.Addr, set []netip.Prefix) bool {
	ip = ip.Unmap()
	for _, p := range set {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// RemoteIP is the address of the TCP peer, ignoring every header.
func RemoteIP(r *http.Request) netip.Addr {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}
	}
	return ip.Unmap()
}

// HasForwardingHeaders reports whether the request claims to be proxied.
func HasForwardingHeaders(r *http.Request) bool {
	for _, h := range []string{"X-Forwarded-For", "CF-Connecting-IP", "Forwarded", "X-Real-IP", "CF-Ray"} {
		if r.Header.Get(h) != "" {
			return true
		}
	}
	return false
}

// ClientIP resolves the real client address. Forwarding headers are honoured
// only when the TCP peer is inside the trusted proxy CIDRs; from any other
// origin they are ignored, so a client cannot spoof its address.
func ClientIP(r *http.Request, trusted []netip.Prefix) (ip netip.Addr, viaTrustedProxy bool) {
	remote := RemoteIP(r)
	if !remote.IsValid() || !inPrefixes(remote, trusted) {
		return remote, false
	}
	if cf := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); cf != "" {
		if ip, err := netip.ParseAddr(cf); err == nil {
			return ip.Unmap(), true
		}
	}
	// Walk X-Forwarded-For right to left, skipping our own proxies: the first
	// address a trusted hop did not write is the client.
	var hops []string
	for _, v := range r.Header.Values("X-Forwarded-For") {
		hops = append(hops, strings.Split(v, ",")...)
	}
	for i := len(hops) - 1; i >= 0; i-- {
		ip, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			break
		}
		if !inPrefixes(ip, trusted) {
			return ip.Unmap(), true
		}
	}
	if xr := strings.TrimSpace(r.Header.Get("X-Real-IP")); xr != "" {
		if ip, err := netip.ParseAddr(xr); err == nil {
			return ip.Unmap(), true
		}
	}
	return remote, true
}

// IsLocal reports whether ip is loopback or RFC1918/ULA.
func IsLocal(ip netip.Addr) bool { return netguard.IsPrivate(ip) }
