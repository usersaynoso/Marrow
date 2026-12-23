package auth

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"

	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/secrets"
	"github.com/usersaynoso/marrow/internal/settings"
)

// fastArgon keeps the test suite quick; production defaults are far heavier.
var fastArgon = Argon2Params{MemoryKiB: 8 * 1024, Time: 1, Threads: 1}

func newTestService(t *testing.T) *Service {
	t.Helper()
	d, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	s := NewService(d, settings.New(d), secrets.NewWithKey(bytes.Repeat([]byte{1}, 32)))
	cfg := s.Config(context.Background())
	cfg.Argon2 = fastArgon
	if err := s.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	return s
}

func mustUser(t *testing.T, s *Service, name string, role Role, pw string) *User {
	t.Helper()
	u, err := s.CreateUser(context.Background(), NewUser{Username: name, Role: role, Password: pw})
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func req(remote string, hdr map[string]string) *http.Request {
	r := httptest.NewRequest("GET", "/api/v1/me", nil)
	r.RemoteAddr = remote
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	return r
}

func TestPasswordHash(t *testing.T) {
	h, err := HashPassword("correct horse battery", fastArgon)
	if err != nil {
		t.Fatal(err)
	}
	if !VerifyPassword("correct horse battery", h) || VerifyPassword("wrong", h) {
		t.Fatal("verify mismatch")
	}
	h2, _ := HashPassword("correct horse battery", fastArgon)
	if h == h2 {
		t.Fatal("salts must differ")
	}
	if NeedsRehash(h, fastArgon) || !NeedsRehash(h, DefaultArgon2) {
		t.Fatal("rehash detection wrong")
	}
	if VerifyPassword("x", "$argon2id$v=19$m=999999999,t=1,p=1$AAAA$AAAA") {
		t.Fatal("out-of-range params must be refused")
	}
	if ValidatePassword("abc") == nil {
		t.Fatal("short password accepted")
	}
}

func TestLoginSessionAndTOTP(t *testing.T) {
	s := newTestService(t)
	ctx := context.Background()
	u := mustUser(t, s, "alice", RoleAdmin, "a-long-password")

	if _, err := s.Login(ctx, "alice", "nope-nope-nope", "1.2.3.4", ""); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("bad password: %v", err)
	}
	if _, err := s.Login(ctx, "ghost", "whatever-pass", "1.2.3.5", ""); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("unknown user: %v", err)
	}
	res, err := s.Login(ctx, "ALICE", "a-long-password", "1.2.3.4", "ua")
	if err != nil || res.TOTPRequired {
		t.Fatalf("login: %+v %v", res, err)
	}
	r := req("8.8.8.8:1", nil)
	r.AddCookie(&http.Cookie{Name: CookieName, Value: res.Token})
	p, err := s.Authenticate(r)
	if err != nil || p == nil || p.Username != "alice" || p.Via != "session" {
		t.Fatalf("session auth: %+v %v", p, err)
	}

	secret, _, err := s.BeginTOTP(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ConfirmTOTP(ctx, u.ID, "000000"); !errors.Is(err, ErrInvalidTOTP) {
		t.Fatalf("bad confirm: %v", err)
	}
	code, _ := totp.GenerateCode(secret, time.Now())
	if err := s.ConfirmTOTP(ctx, u.ID, code); err != nil {
		t.Fatal(err)
	}
	res, err = s.Login(ctx, "alice", "a-long-password", "1.2.3.4", "")
	if err != nil || !res.TOTPRequired {
		t.Fatalf("totp login: %+v %v", res, err)
	}
	r = req("8.8.8.8:1", nil)
	r.AddCookie(&http.Cookie{Name: CookieName, Value: res.Token})
	if p, _ := s.Authenticate(r); p != nil {
		t.Fatal("pending TOTP session must not authenticate")
	}
	if _, err := s.VerifyTOTP(ctx, res.Token, "123456", "1.2.3.4"); !errors.Is(err, ErrInvalidTOTP) && code != "123456" {
		t.Fatalf("bad totp: %v", err)
	}
	code, _ = totp.GenerateCode(secret, time.Now())
	if _, err := s.VerifyTOTP(ctx, res.Token, code, "1.2.3.4"); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.Authenticate(r); p == nil {
		t.Fatal("verified session must authenticate")
	}
	s.Logout(ctx, res.Token)
	if p, _ := s.Authenticate(r); p != nil {
		t.Fatal("logged-out session still valid")
	}
}

func TestLoginRateLimit(t *testing.T) {
	s := newTestService(t)
	mustUser(t, s, "bob", RoleViewer, "a-long-password")
	var limited bool
	for i := 0; i < 15; i++ {
		_, err := s.Login(context.Background(), "bob", "wrong-password", "9.9.9.9", "")
		if errors.Is(err, ErrRateLimited) {
			limited = true
			break
		}
	}
	if !limited {
		t.Fatal("login was never rate limited")
	}
	if _, err := s.Login(context.Background(), "bob", "a-long-password", "9.9.9.9", ""); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("correct password must still be limited: %v", err)
	}
}

func TestAPIKeyScopes(t *testing.T) {
	s := newTestService(t)
	ctx := context.Background()
	admin := mustUser(t, s, "root", RoleAdmin, "a-long-password")
	viewer := mustUser(t, s, "vic", RoleViewer, "a-long-password")

	if _, err := s.CreateAPIKey(ctx, viewer, "k", "admin"); err == nil {
		t.Fatal("viewer created an admin key")
	}
	k, err := s.CreateAPIKey(ctx, admin, "ro", "read")
	if err != nil {
		t.Fatal(err)
	}
	p, _ := s.Authenticate(req("8.8.8.8:1", map[string]string{"X-Api-Key": k.Key}))
	if p == nil || p.Role != RoleViewer || p.Via != "apikey" {
		t.Fatalf("read key: %+v", p)
	}
	ka, _ := s.CreateAPIKey(ctx, admin, "adm", "admin")
	p, _ = s.Authenticate(req("8.8.8.8:1", map[string]string{"Authorization": "Bearer " + ka.Key}))
	if p == nil || p.Role != RoleAdmin {
		t.Fatalf("admin key: %+v", p)
	}
	// Demoting the owner caps the key.
	editor := RoleEditor
	mustUser(t, s, "root2", RoleAdmin, "a-long-password")
	if _, err := s.UpdateUser(ctx, admin.ID, UserPatch{Role: &editor}); err != nil {
		t.Fatal(err)
	}
	p, _ = s.Authenticate(req("8.8.8.8:1", map[string]string{"X-Api-Key": ka.Key}))
	if p == nil || p.Role != RoleEditor {
		t.Fatalf("key must be capped at owner role: %+v", p)
	}
	if p, _ := s.Authenticate(req("8.8.8.8:1", map[string]string{"X-Api-Key": "mrw_bogus"})); p != nil {
		t.Fatal("bogus key authenticated")
	}
}

func TestClientIPSpoofing(t *testing.T) {
	trusted, _ := ParseCIDRs([]string{"172.18.0.0/16", "10.0.0.2"})
	cases := []struct {
		name   string
		remote string
		hdr    map[string]string
		want   string
		via    bool
	}{
		{"direct", "203.0.113.9:1", nil, "203.0.113.9", false},
		{"spoofed XFF from untrusted peer", "203.0.113.9:1", map[string]string{"X-Forwarded-For": "127.0.0.1"}, "203.0.113.9", false},
		{"spoofed CF header from untrusted peer", "203.0.113.9:1", map[string]string{"CF-Connecting-IP": "192.168.1.5"}, "203.0.113.9", false},
		{"trusted proxy, CF header", "172.18.0.5:1", map[string]string{"CF-Connecting-IP": "198.51.100.7"}, "198.51.100.7", true},
		{"trusted proxy, XFF chain with client-forged prefix", "172.18.0.5:1", map[string]string{"X-Forwarded-For": "127.0.0.1, 198.51.100.7, 172.18.0.9"}, "198.51.100.7", true},
		{"trusted single IP", "10.0.0.2:1", map[string]string{"X-Forwarded-For": "198.51.100.8"}, "198.51.100.8", true},
		{"neighbour of trusted single IP", "10.0.0.3:1", map[string]string{"X-Forwarded-For": "198.51.100.8"}, "10.0.0.3", false},
	}
	for _, c := range cases {
		ip, via := ClientIP(req(c.remote, c.hdr), trusted)
		if ip.String() != c.want || via != c.via {
			t.Errorf("%s: got %s via=%v", c.name, ip, via)
		}
	}
}

func TestLANTrust(t *testing.T) {
	s := newTestService(t)
	ctx := context.Background()
	mustUser(t, s, "owner", RoleAdmin, "a-long-password")
	cfg := s.Config(ctx)

	// Off by default: nobody is trusted.
	if p, _ := s.Authenticate(req("192.168.1.20:1", nil)); p != nil {
		t.Fatal("LAN trust must be opt-in")
	}
	cfg.LANTrust = true
	cfg.TrustedProxies = []string{"172.18.0.0/16"}
	if err := s.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.Authenticate(req("192.168.1.20:1", nil)); p == nil || p.Via != "lan" || p.Role != RoleAdmin {
		t.Fatalf("LAN client: %+v", p)
	}
	if p, _ := s.Authenticate(req("127.0.0.1:1", nil)); p == nil {
		t.Fatal("loopback must be trusted")
	}
	if p, _ := s.Authenticate(req("203.0.113.9:1", nil)); p != nil {
		t.Fatal("public client trusted")
	}
	// Public client claiming a LAN address through headers.
	if p, _ := s.Authenticate(req("203.0.113.9:1", map[string]string{"X-Forwarded-For": "192.168.1.20"})); p != nil {
		t.Fatal("header spoof granted LAN trust")
	}
	// An unknown proxy on the LAN (e.g. a tunnel sidecar that is not in the
	// allowlist) relays an external visitor: must not be trusted.
	if p, _ := s.Authenticate(req("192.168.1.50:1", map[string]string{"CF-Connecting-IP": "198.51.100.7"})); p != nil {
		t.Fatal("request via untrusted proxy granted LAN trust")
	}
	// Trusted proxy relaying an external visitor: resolved IP is public.
	if p, _ := s.Authenticate(req("172.18.0.5:1", map[string]string{"CF-Connecting-IP": "198.51.100.7"})); p != nil {
		t.Fatal("external visitor via trusted proxy granted LAN trust")
	}
	// Trusted proxy relaying a LAN visitor is fine.
	if p, _ := s.Authenticate(req("172.18.0.5:1", map[string]string{"X-Forwarded-For": "192.168.1.20"})); p == nil {
		t.Fatal("LAN visitor via trusted proxy refused")
	}
}

func TestProxyHeaderAuth(t *testing.T) {
	s := newTestService(t)
	ctx := context.Background()
	mustUser(t, s, "carol", RoleEditor, "")
	cfg := s.Config(ctx)
	cfg.Proxy.Enabled = true
	if err := s.SaveConfig(ctx, cfg); err == nil {
		t.Fatal("header auth without trusted CIDRs must be rejected")
	}
	cfg.TrustedProxies = []string{"172.18.0.0/16"}
	if err := s.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.Authenticate(req("203.0.113.9:1", map[string]string{"Remote-User": "carol"})); p != nil {
		t.Fatal("header honoured from untrusted origin")
	}
	if p, _ := s.Authenticate(req("192.168.1.9:1", map[string]string{"Remote-User": "carol"})); p != nil {
		t.Fatal("header honoured from LAN host outside the allowlist")
	}
	p, _ := s.Authenticate(req("172.18.0.5:1", map[string]string{"Remote-User": "carol"}))
	if p == nil || p.Role != RoleEditor || p.Via != "proxy" {
		t.Fatalf("trusted header: %+v", p)
	}
	if p, _ := s.Authenticate(req("172.18.0.5:1", map[string]string{"Remote-User": "nobody"})); p != nil {
		t.Fatal("unknown user provisioned without auto_provision")
	}
	cfg.Proxy.AutoProvision = true
	_ = s.SaveConfig(ctx, cfg)
	if p, _ := s.Authenticate(req("172.18.0.5:1", map[string]string{"Remote-User": "dave"})); p == nil || p.Role != RoleRequester {
		t.Fatalf("auto provision: %+v", p)
	}
}

func TestRolesAndLastAdmin(t *testing.T) {
	if !RoleAdmin.AtLeast(RoleEditor) || RoleViewer.AtLeast(RoleRequester) || Role("bogus").AtLeast(RoleViewer) {
		t.Fatal("role ordering wrong")
	}
	s := newTestService(t)
	ctx := context.Background()
	a := mustUser(t, s, "only", RoleAdmin, "a-long-password")
	v := RoleViewer
	if _, err := s.UpdateUser(ctx, a.ID, UserPatch{Role: &v}); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("demoted last admin: %v", err)
	}
	if err := s.DeleteUser(ctx, a.ID); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("deleted last admin: %v", err)
	}
}

func TestBreakGlassReset(t *testing.T) {
	s := newTestService(t)
	ctx := context.Background()
	u := mustUser(t, s, "locked", RoleViewer, "a-long-password")
	secret, _, _ := s.BeginTOTP(ctx, u.ID)
	code, _ := totp.GenerateCode(secret, time.Now())
	_ = s.ConfirmTOTP(ctx, u.ID, code)
	cfg := s.Config(ctx)
	cfg.TrustedProxies, cfg.Proxy.Enabled = []string{"10.0.0.0/8"}, true
	_ = s.SaveConfig(ctx, cfg)

	res, err := s.BreakGlassReset(ctx, "locked", "", true)
	if err != nil || res.Password == "" || res.Created {
		t.Fatalf("reset: %+v %v", res, err)
	}
	lr, err := s.Login(ctx, "locked", res.Password, "1.1.1.1", "")
	if err != nil || lr.TOTPRequired || lr.User.Role != RoleAdmin {
		t.Fatalf("login after reset: %+v %v", lr, err)
	}
	if s.Config(ctx).Proxy.Enabled {
		t.Fatal("SSO modes should be disabled")
	}
	var n int
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM audit_log WHERE action = 'auth.reset' AND actor = 'cli'`).Scan(&n)
	if n != 1 {
		t.Fatalf("reset not audited: %d", n)
	}
	// With no users at all, reset creates an admin.
	s2 := newTestService(t)
	res, err = s2.BreakGlassReset(ctx, "", "brand-new-password", false)
	if err != nil || !res.Created || res.Username != "admin" {
		t.Fatalf("reset on empty db: %+v %v", res, err)
	}
}

func TestResolveOIDC(t *testing.T) {
	s := newTestService(t)
	ctx := context.Background()
	erin := mustUser(t, s, "erin", RoleEditor, "a-long-password")

	if _, err := s.ResolveOIDC(ctx, OIDCClaims{Subject: "sub-1", Username: "erin"}, "login", 0, ""); err == nil {
		t.Fatal("unlinked account bound without re-bind permission")
	}
	if _, err := s.ResolveOIDC(ctx, OIDCClaims{Subject: "sub-1", Username: "erin"}, "link", erin.ID, ""); err != nil {
		t.Fatal(err)
	}
	u, err := s.ResolveOIDC(ctx, OIDCClaims{Subject: "sub-1"}, "login", 0, "")
	if err != nil || u.ID != erin.ID {
		t.Fatalf("login by subject: %v %v", u, err)
	}
	// The IdP was rebuilt and now issues a new subject: re-bind recovery.
	if _, err := s.ResolveOIDC(ctx, OIDCClaims{Subject: "sub-2", Username: "erin"}, "login", 0, ""); err == nil {
		t.Fatal("re-bind happened without admin permission")
	}
	yes := true
	if _, err := s.UpdateUser(ctx, erin.ID, UserPatch{OIDCRebindAllowed: &yes}); err != nil {
		t.Fatal(err)
	}
	u, err = s.ResolveOIDC(ctx, OIDCClaims{Subject: "sub-2", Username: "erin"}, "login", 0, "")
	if err != nil || u.ID != erin.ID || u.OIDCRebindAllowed {
		t.Fatalf("re-bind: %+v %v", u, err)
	}
	if _, err := s.ResolveOIDC(ctx, OIDCClaims{Subject: "sub-1"}, "login", 0, ""); err == nil {
		t.Fatal("old subject still signs in")
	}
	// Auto-provision.
	if _, err := s.ResolveOIDC(ctx, OIDCClaims{Subject: "sub-9", Username: "frank"}, "login", 0, ""); err == nil {
		t.Fatal("provisioned with auto_provision off")
	}
	cfg := s.Config(ctx)
	cfg.OIDC.AutoProvision = true
	_ = s.SaveConfig(ctx, cfg)
	u, err = s.ResolveOIDC(ctx, OIDCClaims{Subject: "sub-9", Username: "frank"}, "login", 0, "")
	if err != nil || u.Role != RoleRequester || !u.OIDCLinked {
		t.Fatalf("auto provision: %+v %v", u, err)
	}
}

func TestLimiter(t *testing.T) {
	l := NewLimiter(60, 3)
	now := time.Unix(1000, 0)
	l.now = func() time.Time { return now }
	for i := 0; i < 3; i++ {
		if !l.Allow("k") {
			t.Fatalf("burst %d refused", i)
		}
	}
	if l.Allow("k") {
		t.Fatal("over burst allowed")
	}
	if !l.Allow("other") {
		t.Fatal("keys must be independent")
	}
	now = now.Add(time.Second)
	if !l.Allow("k") {
		t.Fatal("token not refilled after 1s at 60/min")
	}
}
