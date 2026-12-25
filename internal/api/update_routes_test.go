package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/usersaynoso/marrow/internal/auth"
)

// The About page's update check: admins only, and the channel decides what counts.
func TestUpdateRoutes(t *testing.T) {
	e := newEnv(t)
	e.setup()
	asked := 0
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked++
		_, _ = w.Write([]byte(`[{"tag_name":"v9.9.9","prerelease":true,"html_url":"https://example.test/r/9.9.9"},{"tag_name":"v9.9.8","prerelease":false,"html_url":"https://example.test/r/9.9.8"}]`))
	}))
	defer gh.Close()
	e.app.Updates.API = gh.URL

	type status struct {
		Current   string `json:"current"`
		Channel   string `json:"channel"`
		CheckedAt int64  `json:"checked_at"`
		Available bool   `json:"available"`
		Latest    *struct {
			Version string `json:"version"`
			Beta    bool   `json:"beta"`
		} `json:"latest"`
	}
	for _, role := range []auth.Role{auth.RoleViewer, auth.RoleEditor} {
		u := e.as(role)
		if r := u.do("GET", "/api/v1/updates", nil, nil); r.code != http.StatusForbidden {
			t.Errorf("%s read the update status: %d", role, r.code)
		}
		if r := u.do("PUT", "/api/v1/updates", map[string]any{"channel": "beta"}, nil); r.code != http.StatusForbidden {
			t.Errorf("%s changed the channel: %d", role, r.code)
		}
	}

	// Reading the status never goes to GitHub.
	var st status
	e.do("GET", "/api/v1/updates", nil, nil).json(t, &st)
	if asked != 0 || st.Channel != "beta" || st.CheckedAt != 0 || st.Latest != nil || st.Current == "" {
		t.Fatalf("first read: %+v, GitHub asked %d times", st, asked)
	}
	if r := e.do("POST", "/api/v1/updates/check", nil, nil); r.code != 200 {
		t.Fatalf("check: %d %s", r.code, r.body)
	} else {
		r.json(t, &st)
	}
	// Beta is the channel until someone chooses: it takes the pre-release.
	if asked != 1 || st.Latest == nil || st.Latest.Version != "9.9.9" || !st.Latest.Beta || !st.Available {
		t.Fatalf("first check: %+v %+v", st, st.Latest)
	}
	// Stable leaves pre-releases out, and looks again at once.
	st = status{}
	e.do("PUT", "/api/v1/updates", map[string]any{"channel": "stable"}, nil).json(t, &st)
	if asked != 2 || st.Channel != "stable" || st.Latest == nil || st.Latest.Version != "9.9.8" || st.Latest.Beta {
		t.Fatalf("stable: %+v %+v", st, st.Latest)
	}
	if r := e.do("PUT", "/api/v1/updates", map[string]any{"channel": "nightly"}, nil); r.code != http.StatusBadRequest {
		t.Errorf("an unknown channel: %d", r.code)
	}
	st = status{}
	e.do("GET", "/api/v1/updates", nil, nil).json(t, &st)
	if st.Channel != "stable" || st.Latest == nil || st.Latest.Version != "9.9.8" {
		t.Errorf("the channel did not stick: %+v", st)
	}
}
