package tunnel

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/events"
	"github.com/usersaynoso/marrow/internal/secrets"
)

const goodToken = "eyJhIjoiYWJjZGVmMDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODkiLCJ0IjoiMTIzIn0=" // secret-scan: allow (made-up token: decodes to placeholder text)

// fake writes a stand-in cloudflared that records how it was called and then
// behaves as the script body says.
func fake(t *testing.T, body string) (bin, record string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX shell")
	}
	dir := t.TempDir()
	bin, record = filepath.Join(dir, "cloudflared"), filepath.Join(dir, "calls")
	script := "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 'cloudflared version 2026.1.0 (built test)'; exit 0; fi\n" +
		"echo \"args=$* token=$TUNNEL_TOKEN\" >> " + record + "\n" + body + "\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, record
}

func newService(t *testing.T, bin string) *Service {
	t.Helper()
	d, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	s := &Service{DB: d, Box: secrets.NewWithKey(make([]byte, 32)), Hub: events.NewHub(), Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Local: "http://127.0.0.1:7373", Backoff: 50 * time.Millisecond, Find: func(string) (string, error) { return bin, nil }}
	t.Cleanup(s.Stop)
	return s
}

func waitFor(t *testing.T, s *Service, what string, ok func(Status) bool) Status {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if st := s.Status(); ok(st) {
			return st
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("never became %s: %+v", what, s.Status())
	return Status{}
}

func TestSaveValidation(t *testing.T) {
	s := newService(t, "")
	ctx := context.Background()
	for name, c := range map[string]Config{
		"unknown mode":         {Mode: "vpn"},
		"token without token":  {Mode: ModeToken},
		"short token":          {Mode: ModeToken, Token: "abc"},
		"external, no host":    {Mode: ModeExternal},
		"hostname with spaces": {Mode: ModeExternal, Hostname: "my server"},
	} {
		if err := s.Save(ctx, c); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	// The dashboard's whole install command is accepted, and only the token kept.
	if err := s.Save(ctx, Config{Mode: ModeToken, Token: "cloudflared service install " + goodToken, Hostname: "https://Media.Example.com/"}); err != nil {
		t.Fatal(err)
	}
	c, _ := s.Load(ctx, true)
	if c.Token != goodToken || c.Hostname != "media.example.com" || !c.HasToken {
		t.Errorf("saved: %+v", c)
	}
	var enc string
	_ = s.DB.QueryRowContext(ctx, `SELECT token_enc FROM tunnel_config`).Scan(&enc)
	if strings.Contains(enc, goodToken) {
		t.Error("the token is stored in the clear")
	}
	if c, _ := s.Load(ctx, false); c.Token != "" {
		t.Error("Load returned the token when not asked")
	}
	// A blank token keeps the saved one.
	if err := s.Save(ctx, Config{Mode: ModeToken}); err != nil {
		t.Errorf("re-save without a token: %v", err)
	}
	if err := s.ForgetToken(ctx); err != nil {
		t.Fatal(err)
	}
	if c, _ := s.Load(ctx, true); c.HasToken || c.Mode != ModeOff {
		t.Errorf("after forgetting: %+v", c)
	}
}

func TestTokenTunnelConnectsAndRestarts(t *testing.T) {
	bin, record := fake(t, `echo "2026-01-01T00:00:00Z INF Registered tunnel connection connIndex=0" >&2
echo "2026-01-01T00:00:00Z INF Registered tunnel connection connIndex=1" >&2
sleep 0.3
echo "2026-01-01T00:00:01Z ERR Connection terminated error=\"boom\"" >&2
exit 1`)
	s := newService(t, bin)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := s.Save(ctx, Config{Mode: ModeToken, Token: goodToken, Hostname: "media.example.com"}); err != nil {
		t.Fatal(err)
	}
	s.Start(ctx)
	st := waitFor(t, s, "connected", func(st Status) bool { return st.State == "connected" && st.Connections == 2 })
	if st.URL != "https://media.example.com" || st.Binary != bin {
		t.Errorf("status: %+v", st)
	}
	waitFor(t, s, "restarted", func(st Status) bool { return st.Restarts >= 1 && st.State == "connected" })
	calls, _ := os.ReadFile(record)
	first := strings.SplitN(string(calls), "\n", 2)[0]
	if first != "args=tunnel --no-autoupdate run token="+goodToken {
		t.Errorf("called as %q: the token belongs in the environment, not the arguments", first)
	}
	// Turning it off stops the process and the restarts.
	if err := s.Save(ctx, Config{Mode: ModeOff}); err != nil {
		t.Fatal(err)
	}
	if st := s.Status(); st.State != "off" {
		t.Errorf("after off: %+v", st)
	}
	n := strings.Count(readFile(record), "\n")
	time.Sleep(300 * time.Millisecond)
	if strings.Count(readFile(record), "\n") != n {
		t.Error("cloudflared was started again after the tunnel was turned off")
	}
	if path, version, err := s.Check(ctx); err != nil || path != bin || !strings.Contains(version, "2026.1.0") {
		t.Errorf("check: %q %q %v", path, version, err)
	}
}

func readFile(p string) string { b, _ := os.ReadFile(p); return string(b) }

func TestRejectedTokenIsNotRetried(t *testing.T) {
	bin, record := fake(t, `echo "2026-01-01T00:00:00Z ERR Provided Tunnel token is not valid." >&2
exit 1`)
	s := newService(t, bin)
	ch, unsub := s.Hub.Subscribe(64)
	defer unsub()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_ = s.Save(ctx, Config{Mode: ModeToken, Token: goodToken})
	s.Start(ctx)
	st := waitFor(t, s, "error", func(st Status) bool { return st.State == "error" })
	if !strings.Contains(st.Error, "rejected the tunnel token") {
		t.Errorf("error: %q", st.Error)
	}
	time.Sleep(300 * time.Millisecond)
	if n := strings.Count(readFile(record), "\n"); n != 1 {
		t.Errorf("cloudflared was run %d times with a rejected token", n)
	}
	notified := false
	for done := false; !done; {
		select {
		case ev := <-ch:
			if n, ok := ev.Data.(events.Notification); ok && n.Kind == "tunnel_down" {
				notified = true
			}
		default:
			done = true
		}
	}
	if !notified {
		t.Error("no tunnel_down notification")
	}
}

func TestQuickTunnelAddress(t *testing.T) {
	bin, record := fake(t, `echo "2026-01-01T00:00:00Z INF |  https://brave-otter-example.trycloudflare.com  |" >&2
echo "2026-01-01T00:00:00Z INF Registered tunnel connection connIndex=0" >&2
exec sleep 30`)
	s := newService(t, bin)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_ = s.Save(ctx, Config{Mode: ModeQuick})
	s.Start(ctx)
	st := waitFor(t, s, "connected", func(st Status) bool { return st.State == "connected" && st.URL != "" })
	if st.URL != "https://brave-otter-example.trycloudflare.com" {
		t.Errorf("url %q", st.URL)
	}
	if got := strings.TrimSpace(readFile(record)); got != "args=tunnel --no-autoupdate --url http://127.0.0.1:7373 token=" {
		t.Errorf("called as %q", got)
	}
	start := time.Now()
	s.Stop()
	if time.Since(start) > 5*time.Second {
		t.Error("stopping took too long")
	}
}

type toServer struct{ u *url.URL }

func (r toServer) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.URL.Scheme, req.URL.Host = r.u.Scheme, r.u.Host
	return http.DefaultTransport.RoundTrip(req)
}

func TestExternalTunnelIsWatched(t *testing.T) {
	var healthy atomic.Bool
	healthy.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !healthy.Load() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		io.WriteString(w, `{"status":"ok","app":"marrow"}`)
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	s := newService(t, "")
	s.HTTP = &http.Client{Transport: toServer{u}, Timeout: 2 * time.Second}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := s.Save(ctx, Config{Mode: ModeExternal, Hostname: "media.example.com"}); err != nil {
		t.Fatal(err)
	}
	s.Start(ctx)
	waitFor(t, s, "connected", func(st Status) bool { return st.State == "connected" })
	healthy.Store(false)
	st := waitFor(t, s, "down", func(st Status) bool { return st.State == "down" })
	if !strings.Contains(st.Error, "502") {
		t.Errorf("error: %q", st.Error)
	}
	healthy.Store(true)
	waitFor(t, s, "connected again", func(st Status) bool { return st.State == "connected" && st.Error == "" })
}
