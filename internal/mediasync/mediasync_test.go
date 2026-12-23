package mediasync

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/secrets"
)

// These mocks follow the documented shapes of the Plex and Jellyfin/Emby
// APIs. They have not been checked against live servers.

type recorder struct {
	mu    sync.Mutex
	calls []string
	body  map[string]any
}

func (r *recorder) add(s string) {
	r.mu.Lock()
	r.calls = append(r.calls, s)
	r.mu.Unlock()
}

func plexServer(t *testing.T, rec *recorder) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/identity" && r.Header.Get("X-Plex-Token") != "tok" {
			w.WriteHeader(401)
			return
		}
		rec.add(r.Method + " " + r.URL.Path + "?" + r.URL.RawQuery)
		switch {
		case r.URL.Path == "/identity":
			_, _ = io.WriteString(w, `{"MediaContainer":{"machineIdentifier":"abc123","version":"1.40.0"}}`)
		case r.URL.Path == "/library/sections":
			_, _ = io.WriteString(w, `{"MediaContainer":{"Directory":[
				{"key":"1","title":"Films","type":"movie","Location":[{"path":"/data/films"}]},
				{"key":"2","title":"TV","type":"show","Location":[{"path":"/data/tv"}]}]}}`)
		case r.URL.Path == "/library/sections/1/all":
			if r.URL.Query().Get("title") == "Heat" {
				_, _ = io.WriteString(w, `{"MediaContainer":{"Metadata":[{"ratingKey":"900","title":"Heat","year":1972},{"ratingKey":"901","title":"Heat","year":1995}]}}`)
				return
			}
			_, _ = io.WriteString(w, `{"MediaContainer":{}}`)
		case strings.HasSuffix(r.URL.Path, "/refresh"):
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func embyServer(t *testing.T, rec *recorder) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Emby-Token") != "key" {
			w.WriteHeader(401)
			return
		}
		rec.add(r.Method + " " + r.URL.Path)
		switch r.URL.Path {
		case "/System/Info":
			_, _ = io.WriteString(w, `{"ServerName":"den","Version":"10.9.0","Id":"srv9"}`)
		case "/Library/Media/Updated":
			rec.mu.Lock()
			_ = json.NewDecoder(r.Body).Decode(&rec.body)
			rec.mu.Unlock()
			w.WriteHeader(204)
		case "/Items":
			_, _ = io.WriteString(w, `{"Items":[{"Id":"a1","Name":"Heat","ProductionYear":1972,"ProviderIds":{"Tmdb":"1"}},{"Id":"a2","Name":"Heat","ProductionYear":1995,"ProviderIds":{"Tmdb":"949"}}]}`)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newService(t *testing.T) (*Service, *db.DB, *secrets.Box) {
	d, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	box := secrets.NewWithKey([]byte(strings.Repeat("k", 32)))
	return &Service{DB: d, Box: box, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), HTTP: http.DefaultClient}, d, box
}

func addTarget(t *testing.T, d *db.DB, box *secrets.Box, name, kind string, cfg map[string]any) {
	enc, _ := box.EncryptJSON(cfg)
	if _, err := d.ExecContext(context.Background(), `INSERT INTO sync_targets (name, kind, config_enc, enabled) VALUES (?, ?, ?, 1)`, name, kind, enc); err != nil {
		t.Fatal(err)
	}
}

func TestPlex(t *testing.T) {
	rec := &recorder{}
	srv := plexServer(t, rec)
	s, d, box := newService(t)
	ctx := context.Background()
	cfg := map[string]any{"url": srv.URL + "/", "token": "tok", "public_url": "https://plex.example.org", "path_from": "/mnt/media", "path_to": "/data"}
	target, err := FromConfig("plex", cfg)
	if err != nil {
		t.Fatal(err)
	}
	msg, err := s.Test(ctx, target)
	if err != nil || !strings.Contains(msg, "Plex 1.40.0, 2 libraries") {
		t.Errorf("test: %q %v", msg, err)
	}
	bad := target
	bad.Token = "wrong"
	if _, err := s.Test(ctx, bad); err == nil || !strings.Contains(err.Error(), "refused the token") {
		t.Errorf("wrong token: %v", err)
	}

	addTarget(t, d, box, "Plex", "plex", cfg)
	rec.calls = nil
	s.Refresh(ctx, "/mnt/media/films/Heat (1995)")
	last := rec.calls[len(rec.calls)-1]
	if !strings.HasPrefix(last, "GET /library/sections/1/refresh?") || !strings.Contains(last, "path=%2Fdata%2Ffilms%2FHeat+%281995%29") {
		t.Errorf("refresh call: %v", rec.calls)
	}
	// A folder no Plex library covers refreshes nothing.
	rec.calls = nil
	s.Refresh(ctx, "/somewhere/else")
	for _, c := range rec.calls {
		if strings.Contains(c, "/refresh") {
			t.Errorf("refreshed an unrelated folder: %s", c)
		}
	}

	links := s.Links(ctx, "movie", "Heat", 1995, 949)
	want := "https://plex.example.org/web/index.html#!/server/abc123/details?key=%2Flibrary%2Fmetadata%2F901"
	if len(links) != 1 || links[0].URL != want || links[0].Server != "Plex" {
		t.Errorf("links: %+v", links)
	}
	if got := s.Links(ctx, "movie", "Not There", 2000, 1); len(got) != 0 {
		t.Errorf("a missing title has links: %+v", got)
	}
}

func TestJellyfinAndEmby(t *testing.T) {
	rec := &recorder{}
	srv := embyServer(t, rec)
	s, d, box := newService(t)
	ctx := context.Background()
	jf, _ := FromConfig("jellyfin", map[string]any{"url": srv.URL, "token": "key"})
	if msg, err := s.Test(ctx, jf); err != nil || msg != "Jellyfin 10.9.0 (den)" {
		t.Errorf("test: %q %v", msg, err)
	}
	addTarget(t, d, box, "Jelly", "jellyfin", map[string]any{"url": srv.URL, "token": "key"})
	addTarget(t, d, box, "Emby", "emby", map[string]any{"url": srv.URL, "token": "key", "path_from": "/mnt", "path_to": "/srv"})
	addTarget(t, d, box, "Broken", "emby", map[string]any{"url": "not a url", "token": "key"})

	s.Refresh(ctx, "/mnt/tv/Fargo (2014)/Season 01")
	updates, _ := rec.body["Updates"].([]any)
	if len(updates) != 1 || updates[0].(map[string]any)["Path"] != "/srv/tv/Fargo (2014)/Season 01" {
		t.Errorf("update body: %+v", rec.body)
	}

	links := s.Links(ctx, "movie", "Heat", 1995, 949)
	if len(links) != 2 {
		t.Fatalf("links: %+v", links)
	}
	if links[0].URL != srv.URL+"/web/index.html#!/details?id=a2&serverId=srv9" {
		t.Errorf("jellyfin link: %s", links[0].URL)
	}
	if links[1].URL != srv.URL+"/web/index.html#!/item?id=a2&serverId=srv9" {
		t.Errorf("emby link: %s", links[1].URL)
	}
	// Without a TMDB match it falls back to title and year.
	if l := s.Links(ctx, "movie", "Heat", 1972, 0); len(l) != 2 || !strings.Contains(l[0].URL, "id=a1") {
		t.Errorf("fallback: %+v", l)
	}
}

func TestFromConfigValidation(t *testing.T) {
	for name, cfg := range map[string]map[string]any{
		"no url":       {"token": "x"},
		"bad scheme":   {"url": "ftp://x", "token": "x"},
		"no token":     {"url": "http://x"},
		"half mapping": {"url": "http://x", "token": "x", "path_from": "/a"},
	} {
		if _, err := FromConfig("plex", cfg); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if _, err := FromConfig("kodi", map[string]any{"url": "http://x", "token": "x"}); err == nil {
		t.Error("an unknown kind was accepted")
	}
	tg := Target{PathFrom: "/mnt/media", PathTo: "/data"}
	for in, want := range map[string]string{"/mnt/media": "/data", "/mnt/media/a": "/data/a", "/mnt/mediaX/a": "/mnt/mediaX/a", "/other": "/other"} {
		if got := tg.mapPath(in); got != want {
			t.Errorf("mapPath(%q) = %q, want %q", in, got, want)
		}
	}
}
