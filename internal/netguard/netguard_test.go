package netguard

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"
)

func TestAllowedIP(t *testing.T) {
	cases := []struct {
		ip     string
		lan    bool
		public bool
	}{
		{"8.8.8.8", true, true},
		{"192.168.1.10", true, false},
		{"10.0.0.5", true, false},
		{"127.0.0.1", true, false},
		{"::1", true, false},
		{"169.254.169.254", false, false},
		{"fe80::1", false, false},
		{"0.0.0.0", false, false},
		{"224.0.0.1", false, false},
		{"::ffff:169.254.169.254", false, false},
		{"::ffff:10.0.0.1", true, false},
		{"100.100.100.200", false, false},
		{"fd00:ec2::254", false, false},
	}
	for _, c := range cases {
		ip := netip.MustParseAddr(c.ip)
		if got := AllowedIP(ip, LAN); got != c.lan {
			t.Errorf("LAN %s = %v", c.ip, got)
		}
		if got := AllowedIP(ip, Public); got != c.public {
			t.Errorf("Public %s = %v", c.ip, got)
		}
	}
}

func TestCheckURL(t *testing.T) {
	bad := []string{"file:///etc/passwd", "gopher://x", "http://169.254.169.254/latest/meta-data", "http://metadata.google.internal/", "http://[fe80::1]/", "ftp://host/x", "http:///nohost"}
	for _, u := range bad {
		if err := CheckURL(u, LAN); err == nil {
			t.Errorf("LAN allowed %s", u)
		}
	}
	for _, u := range []string{"http://localhost:8080", "http://192.168.0.2", "http://nas.local/x", "http://127.0.0.1"} {
		if err := CheckURL(u, Public); err == nil {
			t.Errorf("Public allowed %s", u)
		}
		if err := CheckURL(u, LAN); err != nil {
			t.Errorf("LAN refused %s: %v", u, err)
		}
	}
}

func TestDialTimeAndRedirect(t *testing.T) {
	inner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) }))
	defer inner.Close()

	// Public policy must refuse a loopback server even via hostname-free dial.
	c := Client(Public, 5*time.Second)
	if _, err := c.Get(inner.URL); err == nil || !errors.Is(err, ErrBlocked) {
		t.Fatalf("public client reached loopback: %v", err)
	}

	// LAN policy reaches it, but a redirect to metadata is refused.
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
	}))
	defer redir.Close()
	if resp, err := Get(context.Background(), LAN, inner.URL); err != nil {
		t.Fatalf("LAN get: %v", err)
	} else {
		resp.Body.Close()
	}
	if _, err := Get(context.Background(), LAN, redir.URL); err == nil || !errors.Is(err, ErrBlocked) {
		t.Fatalf("redirect to metadata allowed: %v", err)
	}
}

func TestDialerRefusesMetadataAddresses(t *testing.T) {
	d := Dialer(LAN, 2*time.Second)
	for _, addr := range []string{"169.254.169.254:22", "0.0.0.0:22", "[fe80::1]:22"} {
		conn, err := d.DialContext(context.Background(), "tcp", addr)
		if err == nil {
			conn.Close()
			t.Errorf("%s was dialled", addr)
			continue
		}
		if !errors.Is(err, ErrBlocked) {
			t.Errorf("%s: %v", addr, err)
		}
	}
}
