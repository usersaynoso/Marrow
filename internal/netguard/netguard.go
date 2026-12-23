// Package netguard is the SSRF guard for every outbound HTTP request.
//
// A homelab app must talk to LAN services (indexers, download clients, media
// servers), so two policies exist:
//
//   - LAN: for admin-configured service URLs. Private and loopback addresses
//     are allowed; link-local, cloud metadata, multicast and unspecified
//     addresses are always refused.
//   - Public: for URLs that can be influenced by a non-admin or by remote
//     content (list feeds, images, release links, webhooks). Only globally
//     routable addresses are allowed.
//
// Checks run at dial time on the resolved IP, so DNS rebinding and redirects
// cannot route around them.
package netguard

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
)

type Policy int

const (
	LAN Policy = iota
	Public
)

// ErrBlocked is returned when a destination is refused.
var ErrBlocked = errors.New("destination blocked by SSRF guard")

var (
	metadata = []netip.Prefix{
		netip.MustParsePrefix("169.254.0.0/16"), // link-local incl. 169.254.169.254
		netip.MustParsePrefix("fe80::/10"),
		netip.MustParsePrefix("fd00:ec2::/32"),      // AWS IMDS over IPv6
		netip.MustParsePrefix("100.100.100.200/32"), // Alibaba metadata
	}
	private = []netip.Prefix{
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("172.16.0.0/12"),
		netip.MustParsePrefix("192.168.0.0/16"),
		netip.MustParsePrefix("100.64.0.0/10"), // CGNAT / Tailscale
		netip.MustParsePrefix("127.0.0.0/8"),
		netip.MustParsePrefix("::1/128"),
		netip.MustParsePrefix("fc00::/7"),
		netip.MustParsePrefix("192.0.0.0/24"),
		netip.MustParsePrefix("198.18.0.0/15"),
	}
)

func in(ip netip.Addr, set []netip.Prefix) bool {
	for _, p := range set {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// AllowedIP reports whether ip may be dialled under policy p.
func AllowedIP(ip netip.Addr, p Policy) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.IsUnspecified() || ip.IsMulticast() || in(ip, metadata) {
		return false
	}
	if p == Public && (in(ip, private) || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()) {
		return false
	}
	return true
}

// IsPrivate reports whether ip is loopback or in a private (LAN) range.
func IsPrivate(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsValid() && (ip.IsLoopback() || in(ip, private))
}

// CheckURL validates scheme and, for literal IP hosts, the address. Hostnames
// are checked again at dial time.
func CheckURL(raw string, p Policy) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("%w: scheme %q not allowed", ErrBlocked, u.Scheme)
	}
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("%w: missing host", ErrBlocked)
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if !AllowedIP(ip, p) {
			return fmt.Errorf("%w: %s", ErrBlocked, ip)
		}
		return nil
	}
	lower := strings.ToLower(host)
	if lower == "metadata.google.internal" || lower == "metadata" {
		return fmt.Errorf("%w: %s", ErrBlocked, host)
	}
	if p == Public && (lower == "localhost" || strings.HasSuffix(lower, ".localhost") || strings.HasSuffix(lower, ".local") || strings.HasSuffix(lower, ".internal")) {
		return fmt.Errorf("%w: %s", ErrBlocked, host)
	}
	return nil
}

func control(p Policy) func(network, address string, c syscall.RawConn) error {
	return func(network, address string, _ syscall.RawConn) error {
		ap, err := netip.ParseAddrPort(address)
		if err != nil {
			return fmt.Errorf("%w: %s", ErrBlocked, address)
		}
		if !AllowedIP(ap.Addr(), p) {
			return fmt.Errorf("%w: %s", ErrBlocked, ap.Addr())
		}
		return nil
	}
}

// Dialer returns a dialler for non-HTTP connections (SFTP) that refuses the
// same addresses the HTTP clients do, checked at connect time so a DNS name
// cannot resolve its way round the rule.
func Dialer(p Policy, timeout time.Duration) *net.Dialer {
	return &net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second, Control: control(p)}
}

// Transport returns an http.Transport whose dialler enforces p.
func Transport(p Policy) *http.Transport {
	d := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second, Control: control(p)}
	return &http.Transport{
		Proxy:                 nil, // an environment proxy would dial on our behalf, unchecked
		DialContext:           d.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          50,
		MaxIdleConnsPerHost:   8,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 60 * time.Second,
	}
}

// Client returns an HTTP client that enforces p on every hop.
func Client(p Policy, timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout:   timeout,
		Transport: Transport(p),
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 8 {
				return errors.New("too many redirects")
			}
			return CheckURL(req.URL.String(), p)
		},
	}
}

var (
	lanClient    = Client(LAN, 60*time.Second)
	publicClient = Client(Public, 60*time.Second)
)

// Default returns a shared client for the policy.
func Default(p Policy) *http.Client {
	if p == Public {
		return publicClient
	}
	return lanClient
}

// Get is a guarded GET with a context.
func Get(ctx context.Context, p Policy, rawURL string) (*http.Response, error) {
	if err := CheckURL(rawURL, p); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Marrow/1.0")
	return Default(p).Do(req)
}
