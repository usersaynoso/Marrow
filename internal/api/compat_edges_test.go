package api

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/usersaynoso/marrow/internal/auth"
	"github.com/usersaynoso/marrow/internal/indexer"
)

func (e *testEnv) apiKey(scope string) map[string]string {
	e.t.Helper()
	var key struct{ Key string }
	e.do("POST", "/api/v1/me/api-keys", map[string]any{"name": "k-" + scope, "scope": scope}, nil).json(e.t, &key)
	if key.Key == "" {
		e.t.Fatalf("no %s key", scope)
	}
	return map[string]string{"X-Api-Key": key.Key, "X-Requested-With": ""}
}

// An address the shims do not know is a JSON 404 for every method, never the
// web page with a 200.
func TestCompatUnknownAddresses(t *testing.T) {
	e := newEnv(t)
	e.setup()
	hdr := e.apiKey("admin")
	for _, method := range []string{"GET", "POST", "PUT", "DELETE", "PATCH"} {
		for _, p := range []string{"/compat/radarr/api/v3/nothing", "/compat/sonarr/api/v3/Nothing/1", "/compat/overseerr/api/v1/nothing", "/compat/other"} {
			var body any
			if method != "GET" && method != "DELETE" {
				body = map[string]any{"a": 1}
			}
			r := e.do(method, p, body, hdr)
			if r.code != 404 || !strings.HasPrefix(r.hdr.Get("Content-Type"), "application/json") || strings.Contains(string(r.body), "<html") {
				t.Errorf("%s %s: %d %s %.60s", method, p, r.code, r.hdr.Get("Content-Type"), r.body)
			}
		}
	}
}

// Ids that are missing, zero, unknown or of the other kind change nothing.
func TestCompatUpdateIDs(t *testing.T) {
	e := newEnv(t)
	e.setup()
	e.withTMDB()
	hdr := e.apiKey("admin")
	var movie, series struct{ ID int64 }
	e.do("POST", "/compat/radarr/api/v3/movie", map[string]any{"tmdbId": 603, "monitored": false}, hdr).json(t, &movie)
	e.do("POST", "/compat/sonarr/api/v3/series", map[string]any{"tvdbId": 81189, "monitored": false}, hdr).json(t, &series)
	if movie.ID == 0 || series.ID == 0 {
		t.Fatal("setup failed")
	}
	monitored := func(id int64) string {
		var v string
		_ = e.app.DB.QueryRowContext(context.Background(), `SELECT monitored FROM media_items WHERE id = ?`, id).Scan(&v)
		return v
	}
	for name, c := range map[string]struct {
		path string
		body map[string]any
	}{
		"film, no id":               {"/compat/radarr/api/v3/movie", map[string]any{"monitored": true}},
		"film, id 0":                {"/compat/radarr/api/v3/movie", map[string]any{"id": 0, "monitored": true}},
		"film, unknown id":          {"/compat/radarr/api/v3/movie", map[string]any{"id": 9999, "monitored": true}},
		"film, a series id":         {"/compat/radarr/api/v3/movie", map[string]any{"id": series.ID, "monitored": true}},
		"film, a series id in path": {fmt.Sprintf("/compat/radarr/api/v3/movie/%d", series.ID), map[string]any{"monitored": true}},
		"film, not a number":        {"/compat/radarr/api/v3/movie/abc", map[string]any{"id": movie.ID, "monitored": true}},
		"series, no id":             {"/compat/sonarr/api/v3/series", map[string]any{"monitored": true}},
		"series, id 0":              {"/compat/sonarr/api/v3/series/0", map[string]any{"monitored": true}},
		"series, a film id":         {"/compat/sonarr/api/v3/series", map[string]any{"id": movie.ID, "monitored": true, "seasons": []map[string]any{{"seasonNumber": 1, "monitored": true}}}},
		"series, a film id in path": {fmt.Sprintf("/compat/sonarr/api/v3/series/%d", movie.ID), map[string]any{"monitored": true}},
	} {
		if r := e.do("PUT", c.path, c.body, hdr); r.code != 404 {
			t.Errorf("%s: %d %.80s", name, r.code, r.body)
		}
	}
	if monitored(movie.ID) != "0" || monitored(series.ID) != "0" {
		t.Errorf("a refused update changed something: film %s, series %s", monitored(movie.ID), monitored(series.ID))
	}
	// Mixed-case addresses with the id in the path still work.
	if r := e.do("PUT", fmt.Sprintf("/compat/radarr/api/v3/Movie/%d", movie.ID), map[string]any{"monitored": true}, hdr); r.code != 202 || monitored(movie.ID) != "1" {
		t.Errorf("film by path id: %d %s", r.code, r.body)
	}

	// Episodes: a missing or unknown series, and ids that do not exist.
	if r := e.do("GET", "/compat/sonarr/api/v3/episode", nil, hdr); r.code != 400 {
		t.Errorf("episode list without seriesId: %d", r.code)
	}
	if r := e.do("GET", fmt.Sprintf("/compat/sonarr/api/v3/episode?seriesId=%d", movie.ID), nil, hdr); r.code != 200 || strings.TrimSpace(string(r.body)) != "[]" {
		t.Errorf("episode list for a film id: %d %s", r.code, r.body)
	}
	if r := e.do("PUT", "/compat/sonarr/api/v3/episode/monitor", map[string]any{"episodeIds": []int64{0, 99999}, "monitored": true}, hdr); r.code != 202 || strings.TrimSpace(string(r.body)) != "[]" {
		t.Errorf("unknown episode ids: %d %s", r.code, r.body)
	}
	if r := e.do("PUT", "/compat/sonarr/api/v3/episode/monitor", map[string]any{"episodeIds": []int64{}}, hdr); r.code != 400 {
		t.Errorf("no episode ids: %d", r.code)
	}
}

// A viewer may read through the shims and change nothing.
func TestCompatRoles(t *testing.T) {
	e := newEnv(t)
	e.setup()
	e.withTMDB()
	admin := e.apiKey("admin")
	var series struct{ ID int64 }
	e.do("POST", "/compat/sonarr/api/v3/series", map[string]any{"tvdbId": 81189, "monitored": true}, admin).json(t, &series)
	viewer := e.as(auth.RoleViewer).apiKey("read")
	if r := e.do("GET", fmt.Sprintf("/compat/sonarr/api/v3/episode?seriesId=%d", series.ID), nil, viewer); r.code != 200 {
		t.Errorf("viewer could not list episodes: %d", r.code)
	}
	for _, c := range []struct {
		method, path string
		body         map[string]any
	}{
		{"PUT", "/compat/sonarr/api/v3/episode/monitor", map[string]any{"episodeIds": []int64{1}, "monitored": false}},
		{"PUT", "/compat/sonarr/api/v3/series", map[string]any{"id": series.ID, "monitored": false}},
		{"PUT", "/compat/radarr/api/v3/movie", map[string]any{"id": 1, "monitored": false}},
		{"POST", "/compat/sonarr/api/v3/tag", map[string]any{"label": "x"}},
		{"PUT", "/compat/radarr/api/v3/tag/1", map[string]any{"label": "x"}},
		{"POST", "/compat/sonarr/api/v3/command", map[string]any{"name": "MissingEpisodeSearch", "seriesId": series.ID}},
	} {
		if r := e.do(c.method, c.path, c.body, viewer); r.code != 403 {
			t.Errorf("viewer %s %s: %d %.80s", c.method, c.path, r.code, r.body)
		}
	}
	for _, p := range []string{"/compat/sonarr/api/v3/episode?seriesId=1", "/compat/radarr/api/v3/tag"} {
		anon := &testEnv{t: t, app: e.app, srv: e.srv, h: e.h, remote: "203.0.113.51:4000"}
		if r := anon.do("GET", p, nil, map[string]string{"X-Requested-With": ""}); r.code != 401 {
			t.Errorf("no key, %s: %d", p, r.code)
		}
	}
}

// Seerr, with "tag requests" on, lists the tags, makes one for the requester
// and sends its id with the title.
func TestCompatTags(t *testing.T) {
	e := newEnv(t)
	e.setup()
	e.withTMDB()
	hdr := e.apiKey("admin")
	type tag struct {
		ID    int64  `json:"id"`
		Label string `json:"label"`
	}
	for _, app := range []string{"radarr", "sonarr"} {
		base := "/compat/" + app + "/api/v3/tag"
		var made, again tag
		if r := e.do("POST", base, map[string]any{"label": "1-Chris"}, hdr); r.code != 201 {
			t.Fatalf("%s: create tag: %d %s", app, r.code, r.body)
		} else {
			r.json(t, &made)
		}
		if made.ID <= 0 || made.Label != "1-chris" {
			t.Errorf("%s: tag %+v", app, made)
		}
		// The same label again is the same tag.
		e.do("POST", base, map[string]any{"label": "1-chris"}, hdr).json(t, &again)
		if again.ID != made.ID {
			t.Errorf("%s: a second tag %d for the same label as %d", app, again.ID, made.ID)
		}
		var other tag
		e.do("POST", base, map[string]any{"label": "2-sarah"}, hdr).json(t, &other)
		if other.ID == made.ID || other.ID <= 0 {
			t.Errorf("%s: second tag id %d", app, other.ID)
		}
		if r := e.do("PUT", fmt.Sprintf("%s/%d", base, other.ID), map[string]any{"id": other.ID, "label": "2-sal"}, hdr); r.code != 202 {
			t.Errorf("%s: rename: %d %s", app, r.code, r.body)
		}
		if r := e.do("PUT", base+"/999", map[string]any{"id": 999, "label": "x"}, hdr); r.code != 404 {
			t.Errorf("%s: rename of an unknown tag: %d", app, r.code)
		}
		if r := e.do("POST", base, map[string]any{"label": " "}, hdr); r.code != 400 {
			t.Errorf("%s: empty label: %d", app, r.code)
		}
		var list []tag
		e.do("GET", base, nil, hdr).json(t, &list)
		if len(list) != 2 || list[0] != made || list[1].Label != "2-sal" {
			t.Errorf("%s: tags %+v", app, list)
		}
	}
	// A title added with tag ids is accepted.
	if r := e.do("POST", "/compat/radarr/api/v3/movie", map[string]any{"tmdbId": 603, "tags": []int64{1}}, hdr); r.code != 201 {
		t.Errorf("add with tags: %d %s", r.code, r.body)
	}
}

type recordingIndexer struct {
	mu      sync.Mutex
	queries []indexer.Query
}

func (f *recordingIndexer) Protocol() string           { return indexer.Torrent }
func (f *recordingIndexer) Test(context.Context) error { return nil }
func (f *recordingIndexer) Search(_ context.Context, q indexer.Query) ([]indexer.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queries = append(f.queries, q)
	return nil, nil
}
func (f *recordingIndexer) Download(context.Context, string) ([]byte, string, error) {
	return nil, "", nil
}
func (f *recordingIndexer) seen(tvdb int64) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, q := range f.queries {
		if q.TVDBID == tvdb {
			return true
		}
	}
	return false
}

// The search commands clients send after adding or updating a title really
// search for that title.
func TestCompatSearchCommands(t *testing.T) {
	e := newEnv(t)
	e.setup()
	e.withTMDB()
	hdr := e.apiKey("admin")
	ix := &recordingIndexer{}
	e.app.Engine.NewIndexer = func(indexer.Config) (indexer.Indexer, error) { return ix, nil }
	if _, err := e.app.DB.ExecContext(context.Background(), `INSERT INTO indexers (name, protocol, url, rate_limit_rpm) VALUES ('Fake', 'torznab', 'http://x', 0)`); err != nil {
		t.Fatal(err)
	}
	var series struct{ ID int64 }
	e.do("POST", "/compat/sonarr/api/v3/series", map[string]any{"tvdbId": 81189, "monitored": true}, hdr).json(t, &series)
	wait := func(what string) {
		t.Helper()
		for i := 0; i < 300; i++ {
			if ix.seen(81189) {
				ix.mu.Lock()
				ix.queries = nil
				ix.mu.Unlock()
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Errorf("%s did not search for the series", what)
	}
	// Seerr, after updating a series.
	if r := e.do("POST", "/compat/sonarr/api/v3/command", map[string]any{"name": "MissingEpisodeSearch", "seriesId": series.ID}, hdr); r.code != 201 {
		t.Fatalf("command: %d %s", r.code, r.body)
	}
	wait("MissingEpisodeSearch")
	// Phone apps, for chosen episodes: the ids are episodes, not the series.
	var eps []struct{ ID int64 }
	e.do("GET", fmt.Sprintf("/compat/sonarr/api/v3/episode?seriesId=%d", series.ID), nil, hdr).json(t, &eps)
	if len(eps) == 0 {
		t.Fatal("no episodes")
	}
	if r := e.do("POST", "/compat/sonarr/api/v3/command", map[string]any{"name": "EpisodeSearch", "episodeIds": []int64{eps[len(eps)/2].ID}}, hdr); r.code != 201 {
		t.Fatalf("command: %d %s", r.code, r.body)
	}
	wait("EpisodeSearch")
}
