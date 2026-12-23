package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/usersaynoso/marrow/internal/app"
	"github.com/usersaynoso/marrow/internal/auth"
	"github.com/usersaynoso/marrow/internal/config"
)

// testEnv is a server over a temp data dir plus a tiny HTTP client.
type testEnv struct {
	t      *testing.T
	app    *app.App
	srv    *Server
	h      http.Handler
	cookie string
	remote string
}

func newEnv(t *testing.T) *testEnv {
	t.Helper()
	dir := t.TempDir()
	a, err := app.New(config.Config{DataDir: dir, DBPath: dir + "/marrow.db", LogLevel: "error", FFmpegPath: "ffmpeg", FFprobePath: "ffprobe"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	cfg := a.Auth.Config(context.Background())
	cfg.Argon2 = auth.Argon2Params{MemoryKiB: 8 * 1024, Time: 1, Threads: 1}
	if err := a.Auth.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	s := New(a, fstest.MapFS{"index.html": {Data: []byte("<html>spa</html>")}})
	return &testEnv{t: t, app: a, srv: s, h: s.Handler(), remote: "127.0.0.1:5000"}
}

type resp struct {
	code int
	body []byte
	hdr  http.Header
}

func (r resp) json(t *testing.T, v any) {
	t.Helper()
	if err := json.Unmarshal(r.body, v); err != nil {
		t.Fatalf("decode %q: %v", r.body, err)
	}
}

// do sends a request. hdr entries override the defaults; set
// "X-Requested-With" to "" to omit the CSRF header.
func (e *testEnv) do(method, path string, body any, hdr map[string]string) resp {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	r := httptest.NewRequest(method, path, rd)
	r.RemoteAddr = e.remote
	r.Header.Set("X-Requested-With", "marrow")
	if e.cookie != "" {
		r.AddCookie(&http.Cookie{Name: auth.CookieName, Value: e.cookie})
	}
	for k, v := range hdr {
		if v == "" {
			r.Header.Del(k)
		} else {
			r.Header.Set(k, v)
		}
	}
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	for _, c := range w.Result().Cookies() {
		if c.Name == auth.CookieName {
			e.cookie = c.Value
		}
	}
	return resp{code: w.Code, body: w.Body.Bytes(), hdr: w.Header()}
}

// setup completes first-run setup and leaves the env signed in as admin.
func (e *testEnv) setup() {
	e.t.Helper()
	if r := e.do("POST", "/api/v1/setup", map[string]any{"username": "admin", "password": "a-long-password"}, nil); r.code != 200 {
		e.t.Fatalf("setup: %d %s", r.code, r.body)
	}
}

// as returns a copy of the env signed in as a new user with the given role.
func (e *testEnv) as(role auth.Role) *testEnv {
	e.t.Helper()
	name := "user-" + string(role)
	if _, err := e.app.Auth.CreateUser(context.Background(), auth.NewUser{Username: name, Role: role, Password: "a-long-password"}); err != nil {
		e.t.Fatal(err)
	}
	o := &testEnv{t: e.t, app: e.app, srv: e.srv, h: e.h, remote: "203.0.113.50:4000"}
	if r := o.do("POST", "/api/v1/auth/login", map[string]any{"username": name, "password": "a-long-password"}, nil); r.code != 200 {
		e.t.Fatalf("login as %s: %d %s", role, r.code, r.body)
	}
	return o
}

func TestSetupFlow(t *testing.T) {
	e := newEnv(t)
	var st struct {
		SetupRequired bool `json:"setup_required"`
		User          any  `json:"user"`
	}
	e.do("GET", "/api/v1/status", nil, nil).json(t, &st)
	if !st.SetupRequired || st.User != nil {
		t.Fatalf("fresh status: %+v", st)
	}
	// A stranger on the internet cannot claim a fresh instance.
	e.remote = "203.0.113.9:1"
	if r := e.do("POST", "/api/v1/setup", map[string]any{"username": "evil", "password": "a-long-password"}, nil); r.code != 403 {
		t.Fatalf("remote setup: %d", r.code)
	}
	// Nor by pretending to be local through a header.
	if r := e.do("POST", "/api/v1/setup", map[string]any{"username": "evil", "password": "a-long-password"}, map[string]string{"X-Forwarded-For": "127.0.0.1"}); r.code != 403 {
		t.Fatalf("spoofed setup: %d", r.code)
	}
	e.remote = "192.168.1.4:1"
	if r := e.do("POST", "/api/v1/setup", map[string]any{"username": "admin", "password": "abc"}, nil); r.code != 400 {
		t.Fatalf("weak password: %d", r.code)
	}
	e.setup()
	if r := e.do("POST", "/api/v1/setup", map[string]any{"username": "again", "password": "a-long-password"}, nil); r.code != 409 {
		t.Fatalf("second setup: %d", r.code)
	}
	e.remote = "203.0.113.9:1"
	e.do("GET", "/api/v1/status", nil, nil).json(t, &st)
	if st.SetupRequired || st.User == nil {
		t.Fatalf("status after setup: %+v", st)
	}
}

func TestRBACAndCSRF(t *testing.T) {
	e := newEnv(t)
	e.setup()
	anon := &testEnv{t: t, app: e.app, srv: e.srv, h: e.h, remote: "203.0.113.9:1"}
	if r := anon.do("GET", "/api/v1/me", nil, nil); r.code != 401 {
		t.Fatalf("anon me: %d", r.code)
	}
	viewer := e.as(auth.RoleViewer)
	if r := viewer.do("GET", "/api/v1/me", nil, nil); r.code != 200 {
		t.Fatalf("viewer me: %d", r.code)
	}
	for _, path := range []string{"/api/v1/users", "/api/v1/settings/auth", "/api/v1/audit", "/api/v1/api-keys"} {
		if r := viewer.do("GET", path, nil, nil); r.code != 403 {
			t.Errorf("viewer GET %s: %d", path, r.code)
		}
	}
	if r := viewer.do("POST", "/api/v1/users", map[string]any{"username": "x", "role": "admin", "password": "a-long-password"}, nil); r.code != 403 {
		t.Fatalf("viewer created a user: %d", r.code)
	}
	if r := e.do("GET", "/api/v1/users", nil, nil); r.code != 200 {
		t.Fatalf("admin users: %d", r.code)
	}
	// A cookie alone must not authorise a state change (CSRF).
	if r := e.do("PATCH", "/api/v1/me", map[string]any{"theme_mode": "dark"}, map[string]string{"X-Requested-With": ""}); r.code != 403 {
		t.Fatalf("CSRF not blocked: %d", r.code)
	}
	if r := e.do("PATCH", "/api/v1/me", map[string]any{"theme_mode": "dark"}, map[string]string{"Sec-Fetch-Site": "cross-site"}); r.code != 403 {
		t.Fatalf("cross-site not blocked: %d", r.code)
	}
	if r := e.do("PATCH", "/api/v1/me", map[string]any{"theme_mode": "dark", "reduced_glass": true}, nil); r.code != 200 {
		t.Fatalf("patch me: %d %s", r.code, r.body)
	}
	// API keys are exempt from the header and capped by scope.
	var key struct{ Key string }
	e.do("POST", "/api/v1/me/api-keys", map[string]any{"name": "ro", "scope": "read"}, nil).json(t, &key)
	hdr := map[string]string{"X-Api-Key": key.Key, "X-Requested-With": ""}
	if r := anon.do("GET", "/api/v1/me", nil, hdr); r.code != 200 {
		t.Fatalf("api key me: %d", r.code)
	}
	if r := anon.do("GET", "/api/v1/users", nil, hdr); r.code != 403 {
		t.Fatalf("read key reached admin route: %d", r.code)
	}
	if r := viewer.do("PATCH", "/api/v1/me", map[string]any{"theme_mode": "sepia"}, nil); r.code != 400 {
		t.Fatalf("bad theme accepted: %d", r.code)
	}
}

func TestAPIRateLimit(t *testing.T) {
	e := newEnv(t)
	e.setup()
	e.srv.apiLimiter = auth.NewLimiter(60, 5)
	e.remote = "198.51.100.1:1"
	limited := false
	for i := 0; i < 10; i++ {
		if r := e.do("GET", "/api/v1/status", nil, nil); r.code == 429 {
			if r.hdr.Get("Retry-After") == "" {
				t.Fatal("429 without Retry-After")
			}
			limited = true
			break
		}
	}
	if !limited {
		t.Fatal("API was never rate limited")
	}
	// Another client is unaffected, and cannot dodge the limit by forging XFF.
	e.remote = "198.51.100.2:1"
	if r := e.do("GET", "/api/v1/status", nil, nil); r.code != 200 {
		t.Fatalf("second client limited: %d", r.code)
	}
	e.remote = "198.51.100.1:1"
	if r := e.do("GET", "/api/v1/status", nil, map[string]string{"X-Forwarded-For": "1.2.3.4"}); r.code != 429 {
		t.Fatalf("XFF dodged the limiter: %d", r.code)
	}
}

func TestLoginRateLimitHTTP(t *testing.T) {
	e := newEnv(t)
	e.setup()
	anon := &testEnv{t: t, app: e.app, srv: e.srv, h: e.h, remote: "203.0.113.77:1"}
	got429 := false
	for i := 0; i < 15; i++ {
		if r := anon.do("POST", "/api/v1/auth/login", map[string]any{"username": "admin", "password": "wrong-password"}, nil); r.code == 429 {
			got429 = true
			break
		} else if r.code != 401 {
			t.Fatalf("unexpected %d", r.code)
		}
	}
	if !got429 {
		t.Fatal("login never rate limited")
	}
}

func TestSPAFallbackAndHeaders(t *testing.T) {
	e := newEnv(t)
	r := e.do("GET", "/library/movies/12", nil, nil)
	if r.code != 200 || !strings.Contains(string(r.body), "spa") {
		t.Fatalf("spa fallback: %d %s", r.code, r.body)
	}
	if r.hdr.Get("X-Content-Type-Options") != "nosniff" || r.hdr.Get("Content-Security-Policy") == "" {
		t.Fatal("security headers missing")
	}
	if r := e.do("GET", "/api/v1/nope", nil, nil); r.code != 404 {
		t.Fatalf("unknown api route: %d", r.code)
	}
	if r := e.do("GET", "/healthz", nil, nil); r.code != 200 {
		t.Fatalf("healthz: %d", r.code)
	}
}
