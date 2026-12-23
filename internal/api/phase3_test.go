package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/usersaynoso/marrow/internal/auth"
	"github.com/usersaynoso/marrow/internal/secrets"
	"github.com/usersaynoso/marrow/internal/testutil"
)

const p3Torrent = "d8:announce5:http:4:infod6:lengthi5e4:name1:a12:piece lengthi1e6:pieces0:ee"

func fakeTorznab(t *testing.T) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("apikey") != "sekret-key" {
			w.Write([]byte(`<error code="100" description="Incorrect user credentials"/>`))
			return
		}
		if strings.HasPrefix(r.URL.Path, "/dl/") {
			w.Write([]byte(p3Torrent))
			return
		}
		if r.URL.Query().Get("t") == "caps" {
			w.Write([]byte(`<caps><searching><search available="yes" supportedParams="q"/><movie-search available="yes" supportedParams="q,imdbid"/><tv-search available="yes" supportedParams="q,season,ep"/></searching></caps>`))
			return
		}
		item := func(title string, size int64) string {
			return fmt.Sprintf(`<item><title>%s</title><guid>%s/details/%s?apikey=sekret-key</guid><size>%d</size><pubDate>Mon, 14 Dec 2026 09:00:00 +0000</pubDate>
<enclosure url="%s/dl/%s.torrent?apikey=sekret-key" length="%d" type="application/x-bittorrent"/><torznab:attr name="seeders" value="40"/><torznab:attr name="peers" value="45"/></item>`, title, srv.URL, title, size, srv.URL, title, size)
		}
		fmt.Fprintf(w, `<rss xmlns:torznab="http://torznab.com/schemas/2015/feed"><channel>%s%s%s</channel></rss>`,
			item("The.Matrix.1999.1080p.WEB-DL.x264-GOOD", 3<<30), item("The.Matrix.1999.CAM.x264-BAD", 1<<30), item("Another.Film.2001.1080p.WEB-DL.x264-NOPE", 3<<30))
	}))
	t.Cleanup(srv.Close)
	return srv
}

type fakeQbit struct {
	*httptest.Server
	mu      sync.Mutex
	added   int
	deleted []string
}

func newFakeQbit(t *testing.T) *fakeQbit {
	t.Helper()
	q := &fakeQbit{}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v2/auth/login", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		if r.Form.Get("password") != "qb-pass" {
			w.Write([]byte("Fails."))
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "SID", Value: "s", Path: "/"})
		w.Write([]byte("Ok."))
	})
	mux.HandleFunc("/api/v2/app/version", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("v5")) })
	mux.HandleFunc("/api/v2/torrents/add", func(w http.ResponseWriter, r *http.Request) {
		q.mu.Lock()
		q.added++
		q.mu.Unlock()
		w.Write([]byte("Ok."))
	})
	mux.HandleFunc("/api/v2/torrents/info", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("[]")) })
	mux.HandleFunc("/api/v2/torrents/delete", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		q.mu.Lock()
		q.deleted = append(q.deleted, r.Form.Get("hashes"))
		q.mu.Unlock()
	})
	q.Server = httptest.NewServer(mux)
	t.Cleanup(q.Close)
	return q
}

func TestIndexersClientsAndInteractiveSearch(t *testing.T) {
	e := newEnv(t)
	e.setup()
	e.withTMDB()
	tz := fakeTorznab(t)
	qb := newFakeQbit(t)

	var item struct {
		ID int64 `json:"id"`
	}
	if r := e.do("POST", "/api/v1/library", map[string]any{"media_type": "movie", "tmdb_id": testutil.MatrixID, "search_on_add": false}, nil); r.code != 200 {
		t.Fatalf("add: %d %s", r.code, r.body)
	} else {
		r.json(t, &item)
	}
	base := fmt.Sprintf("/api/v1/library/%d", item.ID)

	// Nothing to search with yet.
	if r := e.do("GET", base+"/releases", nil, nil); r.code != http.StatusPreconditionFailed {
		t.Errorf("no indexers: %d %s", r.code, r.body)
	}

	// ---- indexer
	ix := map[string]any{"name": "Fake", "protocol": "torznab", "url": tz.URL, "config": map[string]any{"api_key": "sekret-key"}, "rate_limit_rpm": 0}
	if r := e.do("POST", "/api/v1/indexers/test", ix, nil); r.code != 200 {
		t.Fatalf("test before save: %d %s", r.code, r.body)
	}
	bad := map[string]any{"name": "Fake", "protocol": "torznab", "url": tz.URL, "config": map[string]any{"api_key": "wrong"}}
	if r := e.do("POST", "/api/v1/indexers/test", bad, nil); r.code != http.StatusBadGateway || !strings.Contains(string(r.body), "credentials") {
		t.Errorf("bad key: %d %s", r.code, r.body)
	}
	var saved struct {
		ID     int64          `json:"id"`
		Config map[string]any `json:"config"`
	}
	r := e.do("POST", "/api/v1/indexers", ix, nil)
	if r.code != 200 {
		t.Fatalf("create indexer: %d %s", r.code, r.body)
	}
	r.json(t, &saved)
	if saved.Config["api_key"] != secrets.Mask || strings.Contains(string(r.body), "sekret-key") {
		t.Errorf("api key not masked: %s", r.body)
	}
	// Testing a saved indexer with the mask still in the form works.
	masked := map[string]any{"id": saved.ID, "protocol": "torznab", "url": tz.URL, "config": map[string]any{"api_key": secrets.Mask}}
	if r := e.do("POST", "/api/v1/indexers/test", masked, nil); r.code != 200 {
		t.Errorf("test with mask: %d %s", r.code, r.body)
	}
	for _, broken := range []map[string]any{
		{"name": "X", "protocol": "gopher", "url": tz.URL},
		{"name": "X", "protocol": "torznab", "url": "ftp://nope"},
		{"name": "X", "protocol": "torznab", "url": tz.URL, "cron_override": "every tuesday"},
		{"name": "X", "protocol": "cardigann", "definition_yaml": ""},
		{"name": "X", "protocol": "cardigann", "definition_yaml": "id: x\nlinks: [http://a/]\n"},
	} {
		if r := e.do("POST", "/api/v1/indexers", broken, nil); r.code != 400 {
			t.Errorf("%v accepted: %d %s", broken, r.code, r.body)
		}
	}
	def := "id: demo\nname: Demo\nlinks: [http://demo/]\nsettings:\n  - {name: cookie, type: text, label: Cookie}\nsearch:\n  path: s\n  rows: {selector: tr}\n  fields:\n    title: {selector: a}\n"
	if r := e.do("POST", "/api/v1/indexers/definition", map[string]any{"yaml": def}, nil); r.code != 200 || !strings.Contains(string(r.body), `"label":"Cookie"`) {
		t.Errorf("definition: %d %s", r.code, r.body)
	}

	// ---- download client
	cl := map[string]any{"name": "qB", "kind": "qbittorrent", "config": map[string]any{"url": qb.URL, "username": "admin", "password": "qb-pass"}}
	if r := e.do("POST", "/api/v1/download-clients/test", cl, nil); r.code != 200 {
		t.Fatalf("client test: %d %s", r.code, r.body)
	}
	if r := e.do("POST", "/api/v1/download-clients/test", map[string]any{"kind": "qbittorrent", "config": map[string]any{"url": qb.URL, "password": "no"}}, nil); r.code != http.StatusBadGateway {
		t.Errorf("bad client password: %d %s", r.code, r.body)
	}
	if r := e.do("POST", "/api/v1/download-clients", map[string]any{"name": "Z", "kind": "qbittorrent", "config": map[string]any{"url": "not a url"}}, nil); r.code != 400 {
		t.Errorf("bad client url accepted: %d", r.code)
	}
	r = e.do("POST", "/api/v1/download-clients", cl, nil)
	if r.code != 200 || strings.Contains(string(r.body), "qb-pass") || !strings.Contains(string(r.body), `"protocol":"torrent"`) {
		t.Fatalf("create client: %d %s", r.code, r.body)
	}

	// ---- interactive search
	var found struct {
		Candidates []struct {
			Title    string `json:"title"`
			Token    string `json:"token"`
			Decision struct {
				Accepted   bool     `json:"accepted"`
				Rejections []string `json:"rejections"`
			} `json:"decision"`
		} `json:"candidates"`
	}
	r = e.do("GET", base+"/releases", nil, nil)
	if r.code != 200 {
		t.Fatalf("releases: %d %s", r.code, r.body)
	}
	r.json(t, &found)
	if strings.Contains(string(r.body), "sekret-key") || strings.Contains(string(r.body), "/dl/") {
		t.Errorf("download links or keys leaked to the browser: %s", r.body)
	}
	if len(found.Candidates) != 2 || !found.Candidates[0].Decision.Accepted || found.Candidates[1].Decision.Accepted || found.Candidates[0].Token == "" {
		t.Fatalf("candidates: %+v", found.Candidates)
	}
	if !strings.Contains(strings.Join(found.Candidates[1].Decision.Rejections, " "), "CAM") {
		t.Errorf("cam rejection reason missing: %v", found.Candidates[1].Decision.Rejections)
	}

	// Roles: a requester sees none of this; an editor can search and grab.
	req := e.as(auth.RoleRequester)
	for _, path := range []string{"/api/v1/queue", "/api/v1/indexers", "/api/v1/download-clients", base + "/releases", "/api/v1/history", "/api/v1/settings/downloads"} {
		if r := req.do("GET", path, nil, nil); r.code != http.StatusForbidden {
			t.Errorf("requester GET %s: %d", path, r.code)
		}
	}
	ed := e.as(auth.RoleEditor)
	if r := ed.do("GET", "/api/v1/indexers", nil, nil); r.code != http.StatusForbidden {
		t.Errorf("editor should not read indexer settings: %d", r.code)
	}
	if r := ed.do("POST", base+"/grab", map[string]any{"token": "made-up"}, nil); r.code != http.StatusGone {
		t.Errorf("unknown token: %d %s", r.code, r.body)
	}
	if r := ed.do("POST", base+"/grab", map[string]any{"token": found.Candidates[0].Token}, nil); r.code != 200 {
		t.Fatalf("grab: %d %s", r.code, r.body)
	}
	if qb.added != 1 {
		t.Errorf("qBittorrent received %d adds", qb.added)
	}
	var queue []struct {
		ID        int64  `json:"id"`
		Title     string `json:"release_title"`
		Status    string `json:"status"`
		ItemTitle string `json:"item_title"`
		Client    string `json:"client_name"`
		// What the download client calls the job, for apps that read the half-finished file.
		ClientItem any     `json:"client_item_id"`
		ClientKind *string `json:"client_kind"`
	}
	ed.do("GET", "/api/v1/queue", nil, nil).json(t, &queue)
	if len(queue) != 1 || queue[0].Status != "queued" || queue[0].ItemTitle != "The Matrix" || queue[0].Client != "qB" {
		t.Fatalf("queue: %+v", queue)
	}
	var stored string
	_ = e.app.DB.QueryRow(`SELECT client_item_id FROM queue_items WHERE id = ?`, queue[0].ID).Scan(&stored)
	if got, isText := queue[0].ClientItem.(string); !isText || got == "" || got != stored {
		t.Errorf("queue client_item_id: %#v, stored %q", queue[0].ClientItem, stored)
	}
	if queue[0].ClientKind == nil || *queue[0].ClientKind != "qbittorrent" {
		t.Errorf("queue client_kind: %v", queue[0].ClientKind)
	}
	var lib struct {
		Item struct {
			Status string `json:"status"`
		} `json:"item"`
	}
	e.do("GET", base, nil, nil).json(t, &lib)
	if lib.Item.Status != "downloading" {
		t.Errorf("item status %q", lib.Item.Status)
	}
	var out struct {
		Note string `json:"note"`
	}
	e.do("POST", base+"/search", map[string]any{}, nil).json(t, &out)
	if out.Note != "already downloading" {
		t.Errorf("automatic search note: %q", out.Note)
	}
	if r := e.do("GET", "/api/v1/history", nil, nil); !strings.Contains(string(r.body), `"event":"grabbed"`) || strings.Contains(string(r.body), "sekret-key") {
		t.Errorf("history: %s", r.body)
	}

	// Remove and blocklist: gone from the client, barred from future grabs.
	if r := ed.do("DELETE", fmt.Sprintf("/api/v1/queue/%d?blocklist=true", queue[0].ID), nil, nil); r.code != 204 {
		t.Fatalf("remove: %d %s", r.code, r.body)
	}
	if len(qb.deleted) != 1 {
		t.Errorf("not removed from the client")
	}
	if r := e.do("GET", "/api/v1/blocklist", nil, nil); !strings.Contains(string(r.body), "x264-GOOD") {
		t.Errorf("blocklist: %s", r.body)
	}
	if r := e.do("PUT", "/api/v1/settings/downloads", map[string]any{"max_retries": 99}, nil); r.code != 400 {
		t.Errorf("silly retries accepted: %d", r.code)
	}
	if r := e.do("PUT", "/api/v1/settings/downloads", map[string]any{"stall_minutes": 90}, nil); r.code != 200 || !strings.Contains(string(r.body), `"stall_minutes":90`) || !strings.Contains(string(r.body), `"max_retries":3`) {
		t.Errorf("partial settings update: %d %s", r.code, r.body)
	}
}

func TestSubtitleSettingsMasked(t *testing.T) {
	e := newEnv(t)
	e.setup()
	body := map[string]any{"enabled": true, "languages": []string{"en"}, "min_score": 70, "providers": map[string]any{"opensubtitles": map[string]any{"api_key": "os-key", "username": "me", "password": "os-pass"}}}
	r := e.do("PUT", "/api/v1/settings/subtitles", body, nil)
	if r.code != 200 || strings.Contains(string(r.body), "os-key") || strings.Contains(string(r.body), "os-pass") || !strings.Contains(string(r.body), `"username":"me"`) {
		t.Fatalf("save: %d %s", r.code, r.body)
	}
	// Sending the masks back keeps the stored secrets.
	body["providers"] = map[string]any{"opensubtitles": map[string]any{"api_key": secrets.Mask, "username": "me2", "password": secrets.Mask}}
	if r := e.do("PUT", "/api/v1/settings/subtitles", body, nil); r.code != 200 {
		t.Fatalf("resave: %d %s", r.code, r.body)
	}
	c := e.app.Subs.Config(t.Context())
	if p := c.Providers["opensubtitles"]; p["api_key"] != "os-key" || p["password"] != "os-pass" || p["username"] != "me2" {
		t.Errorf("secrets lost on resave: %v", p)
	}
	body["languages"] = []string{"english"}
	if r := e.do("PUT", "/api/v1/settings/subtitles", body, nil); r.code != 400 {
		t.Errorf("bad language accepted: %d", r.code)
	}
	if r := e.as(auth.RoleEditor).do("GET", "/api/v1/settings/subtitles", nil, nil); r.code != http.StatusForbidden {
		t.Errorf("editor read subtitle settings: %d", r.code)
	}
	if r := e.do("GET", "/api/v1/files/1/subtitles", nil, nil); r.code != 200 || strings.TrimSpace(string(r.body)) != "[]" {
		t.Errorf("tracks for unknown file: %d %s", r.code, r.body)
	}
}
