package api

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/usersaynoso/marrow/internal/auth"
)

func TestAdminRenamesThemselves(t *testing.T) {
	e := newEnv(t)
	e.setup()
	viewer := e.as(auth.RoleViewer)

	// Only admins rename themselves.
	if r := viewer.do("PATCH", "/api/v1/me", map[string]any{"username": "sneaky"}, nil); r.code != 403 {
		t.Fatalf("viewer renamed themselves: %d %s", r.code, r.body)
	}
	// Taken and malformed names are refused with a plain reason.
	if r := e.do("PATCH", "/api/v1/me", map[string]any{"username": "user-viewer"}, nil); r.code != 400 || !strings.Contains(string(r.body), "taken") {
		t.Fatalf("taken name: %d %s", r.code, r.body)
	}
	if r := e.do("PATCH", "/api/v1/me", map[string]any{"username": "has spaces"}, nil); r.code != 400 {
		t.Fatalf("bad name: %d %s", r.code, r.body)
	}
	if r := e.do("PATCH", "/api/v1/me", map[string]any{"username": "chris"}, nil); r.code != 200 {
		t.Fatalf("rename: %d %s", r.code, r.body)
	}
	// The session survives, and sign-in uses the new name only.
	var me struct {
		Account  struct{ Username string } `json:"account"`
		Username string                    `json:"username"`
	}
	r := e.do("GET", "/api/v1/me", nil, nil)
	_ = json.Unmarshal(r.body, &me)
	if r.code != 200 || (me.Username != "chris" && me.Account.Username != "chris") {
		t.Fatalf("me after rename: %d %s", r.code, r.body)
	}
	fresh := &testEnv{t: t, app: e.app, srv: e.srv, h: e.h, remote: "203.0.113.77:1"}
	if r := fresh.do("POST", "/api/v1/auth/login", map[string]any{"username": "admin", "password": "a-long-password"}, nil); r.code == 200 {
		t.Fatal("the old username still signs in")
	}
	if r := fresh.do("POST", "/api/v1/auth/login", map[string]any{"username": "chris", "password": "a-long-password"}, nil); r.code != 200 {
		t.Fatalf("new username: %d %s", r.code, r.body)
	}

	// An admin can rename someone else from the users page.
	var users []struct {
		ID       int64  `json:"id"`
		Username string `json:"username"`
	}
	_ = json.Unmarshal(e.do("GET", "/api/v1/users", nil, nil).body, &users)
	for _, u := range users {
		if u.Username == "user-viewer" {
			if r := e.do("PATCH", "/api/v1/users/"+strconv.FormatInt(u.ID, 10), map[string]any{"username": "vera"}, nil); r.code != 200 || !strings.Contains(string(r.body), `"vera"`) {
				t.Fatalf("admin renames a user: %d %s", r.code, r.body)
			}
		}
	}
}

func TestIndexerCatalogue(t *testing.T) {
	e := newEnv(t)
	e.setup()
	if r := e.as(auth.RoleEditor).do("GET", "/api/v1/indexers/catalogue", nil, nil); r.code != 403 {
		t.Fatalf("editor read the catalogue: %d", r.code)
	}
	var cat []struct {
		ID, Name       string
		DefinitionYAML string `json:"definition_yaml"`
	}
	r := e.do("GET", "/api/v1/indexers/catalogue", nil, nil)
	if err := json.Unmarshal(r.body, &cat); err != nil || r.code != 200 || len(cat) < 4 {
		t.Fatalf("catalogue: %d %v %s", r.code, err, r.body)
	}
	// Every entry can be added exactly as the page sends it.
	for _, b := range cat {
		body := map[string]any{"name": b.Name, "protocol": "cardigann", "url": "", "definition_yaml": b.DefinitionYAML, "enabled": true, "priority": 25, "search_enabled": true, "rss_enabled": true, "rss_interval_minutes": 20, "cron_override": "", "rate_limit_rpm": 30, "flaresolverr_url": ""}
		if r := e.do("POST", "/api/v1/indexers", body, nil); r.code != 200 && r.code != 201 {
			t.Errorf("add %s: %d %s", b.ID, r.code, r.body)
		}
	}
}
