package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/usersaynoso/marrow/internal/auth"
	"github.com/usersaynoso/marrow/internal/trakt"
)

func TestTraktIsPerPerson(t *testing.T) {
	e := newEnv(t)
	e.setup()
	// A Trakt that approves at once and has an empty history.
	answers := map[string]string{
		"/oauth/device/code":    `{"device_code":"device-code-secret","user_code":"ABCD1234","verification_url":"https://auth.trakt.tv/activate","expires_in":600,"interval":1}`,
		"/oauth/device/token":   `{"access_token":"access-token-secret","refresh_token":"refresh-token-secret","expires_in":604800}`,
		"/oauth/revoke":         `{}`,
		"/users/settings":       `{"user":{"username":"ann_on_trakt","ids":{"slug":"ann","uuid":"u-1"}}}`,
		"/sync/last_activities": `{"movies":{"watched_at":"a"},"episodes":{"watched_at":"b"}}`,
		"/sync/watched/movies":  `[]`,
		"/sync/watched/shows":   `[]`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(answers[r.URL.Path]))
	}))
	defer srv.Close()
	e.app.Trakt.Client = &trakt.Client{API: srv.URL, Auth: srv.URL, HTTP: srv.Client()}
	e.app.Trakt.BuiltIn = ""
	ann, bob := e.as(auth.RoleViewer), e.as(auth.RoleRequester)

	type status struct {
		Ready  bool `json:"ready"`
		HasApp bool `json:"has_app"`
		Link   *struct {
			Name string `json:"name"`
		} `json:"link"`
	}
	get := func(u *testEnv) (s status) {
		t.Helper()
		r := u.do("GET", "/api/v1/me/trakt", nil, nil)
		if strings.Contains(string(r.body), "secret") {
			t.Errorf("a secret in %s", r.body)
		}
		r.json(t, &s)
		return s
	}
	want := func(u *testEnv, method, path string, body any, code int) resp {
		t.Helper()
		r := u.do(method, "/api/v1"+path, body, nil)
		if r.code != code {
			t.Errorf("%s %s: %d %s", method, path, r.code, r.body)
		}
		if strings.Contains(string(r.body), "-secret") {
			t.Errorf("%s %s gave away %s", method, path, r.body)
		}
		return r
	}
	if s := get(ann); s.Ready || s.HasApp || s.Link != nil {
		t.Errorf("no app: %+v", s)
	}
	want(ann, "POST", "/me/trakt/link", nil, 412)

	// Only an admin switches Trakt on and off, and that is all there is to set.
	const settings = `{"built_in":true,"enabled":true}`
	want(ann, "GET", "/settings/trakt", nil, 403)
	want(ann, "PUT", "/settings/trakt", map[string]any{"enabled": false}, 403)
	want(e, "PUT", "/settings/trakt", map[string]any{"client_id": "their-app"}, 400)
	e.app.Trakt.BuiltIn = "built-in-app"
	want(e, "PUT", "/settings/trakt", map[string]any{"enabled": false}, 200)
	if s := get(ann); s.Ready || !s.HasApp {
		t.Errorf("switched off: %+v", s)
	}
	want(ann, "POST", "/me/trakt/link", nil, 412)
	// An app sent by a page left open from 0.1.7 goes nowhere.
	r := want(e, "PUT", "/settings/trakt", map[string]any{"enabled": true, "client_id": "their-app", "client_secret": "app-secret", "redirect_uri": "https://example.org"}, 200)
	if got := strings.TrimSpace(string(r.body)); got != settings {
		t.Errorf("settings: %s", got)
	}
	if got := strings.TrimSpace(string(want(e, "GET", "/settings/trakt", nil, 200).body)); got != settings {
		t.Errorf("settings: %s", got)
	}
	if a, ok := e.app.Trakt.App(context.Background()); !ok || a.ClientID != "built-in-app" {
		t.Errorf("app %+v %v", a, ok)
	}

	var begun struct {
		ID   string `json:"id"`
		Code string `json:"user_code"`
	}
	want(ann, "POST", "/me/trakt/link", nil, 200).json(t, &begun)
	if begun.Code != "ABCD1234" {
		t.Errorf("begun: %+v", begun)
	}
	want(bob, "POST", "/me/trakt/link/check", map[string]any{"id": begun.ID}, 410)
	linked := false
	for i := 0; i < 50 && !linked; i++ {
		var out struct {
			Linked bool `json:"linked"`
		}
		want(ann, "POST", "/me/trakt/link/check", map[string]any{"id": begun.ID}, 200).json(t, &out)
		linked = out.Linked
		time.Sleep(50 * time.Millisecond)
	}
	if s := get(ann); !linked || s.Link == nil || s.Link.Name != "ann_on_trakt" {
		t.Fatalf("not linked: %+v", s)
	}
	if get(bob).Link != nil || get(e).Link != nil {
		t.Error("someone else sees the link")
	}
	want(bob, "POST", "/me/trakt/sync", nil, 404)
	want(bob, "DELETE", "/me/trakt", nil, 404)
	for _, path := range []string{"/me/trakt/preview", "/me/trakt/review"} {
		want(bob, "POST", path, map[string]any{"side": "here", "go": true}, 404)
	}
	want(bob, "PUT", "/me/trakt/direction", map[string]any{"direction": "both"}, 404)
	want(ann, "PUT", "/me/trakt/direction", map[string]any{"direction": "sideways"}, 400)
	want(ann, "PUT", "/me/trakt/direction", map[string]any{"direction": "from"}, 204)
	want(ann, "POST", "/me/trakt/review", map[string]any{"side": "here"}, 400)
	want(ann, "POST", "/me/trakt/review", map[string]any{"side": "here", "go": true}, 410)
	want(ann, "POST", "/me/trakt/preview", nil, 202)
	want(ann, "POST", "/me/trakt/sync", nil, 202)
	want(ann, "DELETE", "/me/trakt", nil, 204)
	if get(ann).Link != nil {
		t.Error("still linked")
	}
	rows, err := e.app.DB.Rows(context.Background(), `SELECT * FROM audit_log WHERE action LIKE '%trakt%'`)
	if err != nil {
		t.Fatal(err)
	}
	seen := ""
	for _, r := range rows {
		for _, v := range r {
			if s, is := v.(string); is {
				seen += s + " "
			}
		}
	}
	if !strings.Contains(seen, "trakt.link") || !strings.Contains(seen, "trakt.unlink") || !strings.Contains(seen, "settings.trakt") || strings.Contains(seen, "secret") || strings.Contains(seen, "ABCD1234") {
		t.Errorf("audit log: %s", seen)
	}
}
