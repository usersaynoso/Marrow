package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/usersaynoso/marrow/internal/auth"
	"github.com/usersaynoso/marrow/internal/metadata"
	"github.com/usersaynoso/marrow/internal/testutil"
)

// withTMDB points the env's metadata client at a fake TMDB.
func (e *testEnv) withTMDB() *testutil.FakeTMDB {
	e.t.Helper()
	f := testutil.NewFakeTMDB(e.t)
	e.app.Meta.BaseURL = f.URL
	e.app.Meta.HTTP = http.DefaultClient
	if err := e.app.SaveMetadataConfig(context.Background(), metadata.Config{TMDBKey: "testkey", Language: "en-GB", Region: "GB"}); err != nil {
		e.t.Fatal(err)
	}
	return f
}

func TestMetadataSettingsAreMaskedAndGated(t *testing.T) {
	e := newEnv(t)
	e.setup()
	// No key yet: searching says so rather than failing obscurely.
	if r := e.do("GET", "/api/v1/metadata/search?q=matrix", nil, nil); r.code != http.StatusPreconditionFailed {
		t.Fatalf("search without a key: %d %s", r.code, r.body)
	}
	f := e.withTMDB()
	r := e.do("GET", "/api/v1/settings/metadata", nil, nil)
	if r.code != 200 || strings.Contains(string(r.body), "testkey") || !strings.Contains(string(r.body), "********") {
		t.Fatalf("key not masked: %s", r.body)
	}
	// Saving the mask back keeps the stored key.
	if r := e.do("PUT", "/api/v1/settings/metadata", map[string]any{"tmdb_api_key": "********", "language": "en-GB", "region": "GB"}, nil); r.code != 200 {
		t.Fatalf("put: %d %s", r.code, r.body)
	}
	if got := e.app.MetadataConfig(context.Background()).TMDBKey; got != "testkey" {
		t.Fatalf("key lost on masked save: %q", got)
	}
	var raw string
	_ = e.app.DB.QueryRow(`SELECT value FROM settings WHERE key = 'metadata'`).Scan(&raw)
	if strings.Contains(raw, "testkey") {
		t.Fatal("TMDB key stored in clear text")
	}
	if r := e.as(auth.RoleEditor).do("GET", "/api/v1/settings/metadata", nil, nil); r.code != http.StatusForbidden {
		t.Fatalf("editor read metadata settings: %d", r.code)
	}
	// Responses are cached: the same search twice hits TMDB once.
	before := f.Hits.Load()
	e.do("GET", "/api/v1/metadata/search?q=matrix&type=movie", nil, nil)
	e.do("GET", "/api/v1/metadata/search?q=matrix&type=movie", nil, nil)
	if got := f.Hits.Load() - before; got != 1 {
		t.Fatalf("expected one upstream hit, got %d", got)
	}
}

func TestLibraryMovieAndSeries(t *testing.T) {
	e := newEnv(t)
	e.setup()
	e.withTMDB()

	// ---- film
	r := e.do("POST", "/api/v1/library", map[string]any{"media_type": "movie", "tmdb_id": testutil.MatrixID}, nil)
	var added struct {
		ID      int64 `json:"id"`
		Created bool  `json:"created"`
	}
	r.json(t, &added)
	if r.code != 200 || !added.Created {
		t.Fatalf("add film: %d %s", r.code, r.body)
	}
	// Adding again is a no-op that returns the same id.
	r = e.do("POST", "/api/v1/library", map[string]any{"media_type": "movie", "tmdb_id": testutil.MatrixID}, nil)
	var again struct {
		ID      int64 `json:"id"`
		Created bool  `json:"created"`
	}
	r.json(t, &again)
	if again.ID != added.ID || again.Created {
		t.Fatalf("duplicate add: %s", r.body)
	}
	var film struct {
		Item struct {
			Title          string   `json:"title"`
			Year           int      `json:"year"`
			Status         string   `json:"status"`
			RuntimeSeconds int      `json:"runtime_seconds"`
			IMDB           string   `json:"imdb_id"`
			DigitalDate    string   `json:"digital_date"`
			PhysicalDate   string   `json:"physical_date"`
			Folder         string   `json:"folder"`
			Monitored      bool     `json:"monitored"`
			PresetID       *int64   `json:"preset_id"`
			Aliases        []string `json:"aliases"`
			PosterURL      string   `json:"poster_url"`
		} `json:"item"`
	}
	e.do("GET", fmt.Sprintf("/api/v1/library/%d", added.ID), nil, nil).json(t, &film)
	it := film.Item
	if it.Title != "The Matrix" || it.Year != 1999 || it.RuntimeSeconds != 136*60 || it.IMDB != "tt0133093" || it.Status != "wanted" || !it.Monitored {
		t.Fatalf("film wrong: %+v", it)
	}
	if it.DigitalDate != "1999-11-01" || it.PhysicalDate != "1999-09-21" { // GB digital; US physical as the fallback
		t.Fatalf("release dates wrong: %+v", it)
	}
	if it.Folder != "The Matrix (1999)" || it.PresetID == nil || len(it.Aliases) != 1 || it.Aliases[0] != "Matrix" {
		t.Fatalf("film defaults wrong: %+v", it)
	}
	if it.PosterURL != "/api/v1/img/tmdb/w342/matrix.jpg" {
		t.Fatalf("poster not proxied: %s", it.PosterURL)
	}
	// An unreleased film is not wanted yet.
	r = e.do("POST", "/api/v1/library", map[string]any{"media_type": "movie", "tmdb_id": testutil.FutureFilmID}, nil)
	r.json(t, &added)
	var st string
	_ = e.app.DB.QueryRow(`SELECT status FROM media_items WHERE id = ?`, added.ID).Scan(&st)
	if st != "unreleased" {
		t.Fatalf("future film status %q", st)
	}

	// ---- series
	r = e.do("POST", "/api/v1/library", map[string]any{"media_type": "tv", "tmdb_id": testutil.BreakingBadID}, nil)
	r.json(t, &added)
	if r.code != 200 {
		t.Fatalf("add series: %d %s", r.code, r.body)
	}
	type episode struct {
		ID        int64  `json:"id"`
		Number    int    `json:"episode_number"`
		DVDEp     *int   `json:"dvd_episode"`
		Absolute  *int   `json:"absolute_number"`
		Monitored bool   `json:"monitored"`
		Status    string `json:"status"`
	}
	type series struct {
		Item struct {
			Status string `json:"status"`
			TVDB   int64  `json:"tvdb_id"`
		} `json:"item"`
		Seasons []struct {
			Number    int       `json:"season_number"`
			Monitored bool      `json:"monitored"`
			Episodes  []episode `json:"episodes"`
		} `json:"seasons"`
	}
	get := func() series {
		var s series
		e.do("GET", fmt.Sprintf("/api/v1/library/%d", added.ID), nil, nil).json(t, &s)
		return s
	}
	s := get()
	if len(s.Seasons) != 3 || s.Item.TVDB != 81189 || s.Item.Status != "wanted" {
		t.Fatalf("series wrong: %+v", s)
	}
	// Season 0 is off by default; the rest are on.
	if s.Seasons[0].Number != 0 || s.Seasons[0].Monitored || s.Seasons[0].Episodes[0].Monitored {
		t.Fatalf("specials must be unmonitored by default: %+v", s.Seasons[0])
	}
	if !s.Seasons[1].Monitored || !s.Seasons[2].Episodes[1].Monitored {
		t.Fatal("regular seasons should be monitored")
	}
	// DVD order swaps episodes 1 and 2; absolute numbers run across seasons.
	e1, e2 := s.Seasons[1].Episodes[0], s.Seasons[1].Episodes[1]
	if e1.DVDEp == nil || *e1.DVDEp != 2 || e2.DVDEp == nil || *e2.DVDEp != 1 {
		t.Fatalf("DVD ordering not applied: %+v %+v", e1, e2)
	}
	if a := s.Seasons[2].Episodes[0].Absolute; a == nil || *a != 4 {
		t.Fatalf("absolute numbering wrong: %v", a)
	}
	if s.Seasons[2].Episodes[1].Status != "unreleased" || s.Seasons[2].Episodes[0].Status != "wanted" {
		t.Fatalf("episode status wrong: %+v", s.Seasons[2].Episodes)
	}

	// Monitor modes.
	count := func() (n int) {
		_ = e.app.DB.QueryRow(`SELECT COUNT(*) FROM episodes WHERE media_item_id = ? AND monitored = 1`, added.ID).Scan(&n)
		return
	}
	for mode, want := range map[string]int{"all": 5, "none": 0, "pilot": 1, "first_season": 3, "latest_season": 2, "future": 1, "missing": 5, "existing": 0} {
		if r := e.do("PATCH", fmt.Sprintf("/api/v1/library/%d", added.ID), map[string]any{"monitor_mode": mode}, nil); r.code != 200 {
			t.Fatalf("mode %s: %d %s", mode, r.code, r.body)
		}
		if got := count(); got != want {
			t.Errorf("monitor mode %s: %d episodes monitored, want %d", mode, got, want)
		}
	}
	// Enabling specials brings season 0 in under "all".
	e.do("PATCH", fmt.Sprintf("/api/v1/library/%d", added.ID), map[string]any{"monitor_mode": "all"}, nil)
	e.do("PATCH", fmt.Sprintf("/api/v1/library/%d", added.ID), map[string]any{"specials_enabled": true}, nil)
	if got := count(); got != 6 {
		t.Errorf("with specials: %d monitored, want 6", got)
	}
	// Per-season and per-episode toggles.
	e.do("PUT", fmt.Sprintf("/api/v1/library/%d/seasons/1", added.ID), map[string]any{"monitored": false}, nil)
	if got := count(); got != 3 {
		t.Errorf("after season off: %d", got)
	}
	e.do("PUT", fmt.Sprintf("/api/v1/library/%d/episodes", added.ID), map[string]any{"ids": []int64{e1.ID}, "monitored": true}, nil)
	if s := get(); !s.Seasons[1].Monitored || count() != 4 {
		t.Errorf("episode toggle should switch its season back on")
	}
	if r := e.do("PATCH", fmt.Sprintf("/api/v1/library/%d", added.ID), map[string]any{"ordering_type": "sideways"}, nil); r.code != 400 {
		t.Errorf("bad ordering accepted: %d", r.code)
	}
	if r := e.do("PATCH", fmt.Sprintf("/api/v1/library/%d", added.ID), map[string]any{"ordering_type": "dvd"}, nil); r.code != 200 {
		t.Errorf("ordering change: %d %s", r.code, r.body)
	}

	// RBAC: requesters cannot add or delete; viewers can read.
	req := e.as(auth.RoleRequester)
	if r := req.do("POST", "/api/v1/library", map[string]any{"media_type": "movie", "tmdb_id": testutil.MatrixID}, nil); r.code != http.StatusForbidden {
		t.Errorf("requester added to the library: %d", r.code)
	}
	if r := req.do("GET", "/api/v1/library", nil, nil); r.code != 200 {
		t.Errorf("requester could not list: %d", r.code)
	}

	// Delete with exclusion blocks re-adding.
	if r := e.do("DELETE", fmt.Sprintf("/api/v1/library/%d?exclude=1", added.ID), nil, nil); r.code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", r.code, r.body)
	}
	if r := e.do("POST", "/api/v1/library", map[string]any{"media_type": "tv", "tmdb_id": testutil.BreakingBadID}, nil); r.code != http.StatusConflict {
		t.Fatalf("excluded title was re-added: %d %s", r.code, r.body)
	}
	var eps int
	_ = e.app.DB.QueryRow(`SELECT COUNT(*) FROM episodes`).Scan(&eps)
	if eps != 0 {
		t.Fatalf("episodes left behind after delete: %d", eps)
	}
}

func TestRequestsQuotaAndApproval(t *testing.T) {
	e := newEnv(t)
	e.setup()
	e.withTMDB()
	if r := e.do("PUT", "/api/v1/settings/requests", map[string]any{"default_quota": 1, "default_quota_days": 7}, nil); r.code != 200 {
		t.Fatalf("settings: %d %s", r.code, r.body)
	}
	user := e.as(auth.RoleRequester)
	viewer := e.as(auth.RoleViewer)
	if r := viewer.do("POST", "/api/v1/requests", map[string]any{"media_type": "movie", "tmdb_id": testutil.MatrixID}, nil); r.code != http.StatusForbidden {
		t.Fatalf("viewer made a request: %d", r.code)
	}
	r := user.do("POST", "/api/v1/requests", map[string]any{"media_type": "movie", "tmdb_id": testutil.MatrixID}, nil)
	var made struct {
		ID     int64  `json:"id"`
		Status string `json:"status"`
	}
	r.json(t, &made)
	if r.code != 200 || made.Status != "pending" {
		t.Fatalf("request: %d %s", r.code, r.body)
	}
	// Nothing reaches the library until someone approves.
	var n int
	_ = e.app.DB.QueryRow(`SELECT COUNT(*) FROM media_items`).Scan(&n)
	if n != 0 {
		t.Fatal("pending request already added to the library")
	}
	if r := user.do("POST", "/api/v1/requests", map[string]any{"media_type": "movie", "tmdb_id": testutil.MatrixID}, nil); r.code != http.StatusConflict {
		t.Fatalf("duplicate request: %d", r.code)
	}
	// Quota of one is now spent.
	if r := user.do("POST", "/api/v1/requests", map[string]any{"media_type": "tv", "tmdb_id": testutil.BreakingBadID}, nil); r.code != http.StatusTooManyRequests {
		t.Fatalf("quota not enforced: %d %s", r.code, r.body)
	}
	var q struct {
		Limit, Used, Remaining int
	}
	user.do("GET", "/api/v1/requests/quota", nil, nil).json(t, &q)
	if q.Limit != 1 || q.Used != 1 || q.Remaining != 0 {
		t.Fatalf("quota: %+v", q)
	}
	// Requesters see only their own, and cannot approve.
	if r := user.do("POST", fmt.Sprintf("/api/v1/requests/%d/approve", made.ID), nil, nil); r.code != http.StatusForbidden {
		t.Fatalf("requester approved: %d", r.code)
	}
	if r := e.do("POST", fmt.Sprintf("/api/v1/requests/%d/approve", made.ID), nil, nil); r.code != 200 {
		t.Fatalf("approve: %d %s", r.code, r.body)
	}
	var status string
	var itemID int64
	_ = e.app.DB.QueryRow(`SELECT status, media_item_id FROM media_requests WHERE id = ?`, made.ID).Scan(&status, &itemID)
	if status != "approved" || itemID == 0 {
		t.Fatalf("after approval: %s %d", status, itemID)
	}
	if r := e.do("POST", fmt.Sprintf("/api/v1/requests/%d/approve", made.ID), nil, nil); r.code != http.StatusConflict {
		t.Fatalf("double approval: %d", r.code)
	}
	// The request turns "available" when the item does.
	_, _ = e.app.DB.Exec(`UPDATE media_items SET status = 'available' WHERE id = ?`, itemID)
	e.app.Requests.SyncAvailability(context.Background())
	_ = e.app.DB.QueryRow(`SELECT status FROM media_requests WHERE id = ?`, made.ID).Scan(&status)
	if status != "available" {
		t.Fatalf("request not marked available: %s", status)
	}
	// A denied request frees the quota.
	_, _ = e.app.DB.Exec(`UPDATE users SET request_quota = 2 WHERE username = 'user-requester'`)
	r = user.do("POST", "/api/v1/requests", map[string]any{"media_type": "tv", "tmdb_id": testutil.BreakingBadID, "seasons": []int{2}}, nil)
	r.json(t, &made)
	if r.code != 200 {
		t.Fatalf("second request: %d %s", r.code, r.body)
	}
	if r := e.do("POST", fmt.Sprintf("/api/v1/requests/%d/deny", made.ID), map[string]any{"note": "not this one"}, nil); r.code != 200 {
		t.Fatalf("deny: %d %s", r.code, r.body)
	}
	user.do("GET", "/api/v1/requests/quota", nil, nil).json(t, &q)
	if q.Used != 1 {
		t.Fatalf("denied request still counts: %+v", q)
	}
	// A season request monitors only that season.
	r = user.do("POST", "/api/v1/requests", map[string]any{"media_type": "tv", "tmdb_id": testutil.BreakingBadID, "seasons": []int{2}}, nil)
	r.json(t, &made)
	if r.code != 200 {
		t.Fatalf("re-request after denial: %d %s", r.code, r.body)
	}
	e.do("POST", fmt.Sprintf("/api/v1/requests/%d/approve", made.ID), nil, nil)
	var s1, s2 int
	_ = e.app.DB.QueryRow(`SELECT COALESCE(SUM(season_number = 1 AND monitored), 0), COALESCE(SUM(season_number = 2 AND monitored), 0) FROM episodes`).Scan(&s1, &s2)
	if s1 != 0 || s2 != 2 {
		t.Fatalf("season request monitoring: s1=%d s2=%d", s1, s2)
	}
	// Editors are approved on the spot.
	ed := e.as(auth.RoleEditor)
	r = ed.do("POST", "/api/v1/requests", map[string]any{"media_type": "movie", "tmdb_id": testutil.FutureFilmID}, nil)
	r.json(t, &made)
	if made.Status != "approved" {
		t.Fatalf("editor request not auto-approved: %s", r.body)
	}
	var mine []map[string]any
	user.do("GET", "/api/v1/requests", nil, nil).json(t, &mine)
	if len(mine) != 3 {
		t.Fatalf("requester should see only their own 3 requests, got %d", len(mine))
	}
}

func TestImportListsAndExclusions(t *testing.T) {
	e := newEnv(t)
	e.setup()
	e.withTMDB()
	// Exclude one of the two films on TMDB list 42.
	if r := e.do("POST", "/api/v1/exclusions", map[string]any{"media_type": "movie", "tmdb_id": testutil.FutureFilmID, "title": "Not Out Yet"}, nil); r.code != 200 {
		t.Fatalf("exclusion: %d %s", r.code, r.body)
	}
	r := e.do("POST", "/api/v1/import-lists", map[string]any{"name": "My list", "kind": "tmdb", "media_type": "movie", "config": map[string]any{"source": "list", "list_id": "42"}}, nil)
	var list struct {
		ID int64 `json:"id"`
	}
	r.json(t, &list)
	if r.code != 200 {
		t.Fatalf("create list: %d %s", r.code, r.body)
	}
	r = e.do("POST", fmt.Sprintf("/api/v1/import-lists/%d/sync", list.ID), nil, nil)
	var res struct{ Seen, Added, Existing, Excluded int }
	r.json(t, &res)
	if r.code != 200 || res.Seen != 2 || res.Added != 1 || res.Excluded != 1 {
		t.Fatalf("sync: %d %s", r.code, r.body)
	}
	r = e.do("POST", fmt.Sprintf("/api/v1/import-lists/%d/sync", list.ID), nil, nil)
	r.json(t, &res)
	if res.Added != 0 || res.Existing != 1 {
		t.Fatalf("second sync should add nothing: %s", r.body)
	}

	// RSS: one item carries an IMDb id, one only a release-style title.
	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<?xml version="1.0"?><rss><channel>
			<item><title>Something</title><link>https://www.imdb.com/title/tt0903747/</link></item>
			<item><title>The.Matrix.1999.1080p.BluRay.x264-GRP</title></item>
			<item><title>Nobody Has Heard Of This 2031</title></item></channel></rss>`)
	}))
	defer feed.Close()
	e.app.Lists.HTTP = http.DefaultClient
	// The SSRF guard refuses a feed on a private address.
	if _, err := e.app.Lists.Fetch(context.Background(), "rss", map[string]any{"url": feed.URL}, ""); err == nil {
		t.Fatal("RSS list fetched a loopback address")
	}
	if r := e.do("POST", "/api/v1/import-lists", map[string]any{"name": "x", "kind": "carrier-pigeon"}, nil); r.code != 400 {
		t.Fatalf("unknown kind accepted: %d", r.code)
	}
	// List secrets are masked on the way out.
	r = e.do("POST", "/api/v1/import-lists", map[string]any{"name": "Plex", "kind": "plex_watchlist", "config": map[string]any{"token": "plex-secret-token"}}, nil)
	if r.code != 200 || strings.Contains(string(r.body), "plex-secret-token") {
		t.Fatalf("plex token leaked: %s", r.body)
	}
}

func TestPortalTilesAndSearch(t *testing.T) {
	e := newEnv(t)
	e.setup()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusUnauthorized) }))
	defer up.Close()
	mk := func(title, url, role string) {
		if r := e.do("POST", "/api/v1/portal/tiles", map[string]any{"title": title, "url": url, "min_role": role, "embed": true}, nil); r.code != 200 {
			t.Fatalf("tile %s: %d %s", title, r.code, r.body)
		}
	}
	mk("Plex", up.URL, "viewer")
	mk("Router admin", "http://127.0.0.1:1", "admin")
	if r := e.do("POST", "/api/v1/portal/tiles", map[string]any{"title": "Bad", "url": "javascript:alert(1)"}, nil); r.code != 400 {
		t.Fatalf("javascript: URL accepted: %d", r.code)
	}
	if r := e.do("POST", "/api/v1/portal/check", nil, nil); r.code != 200 {
		t.Fatalf("check: %d %s", r.code, r.body)
	}
	var tiles []struct {
		Title  string `json:"title"`
		Health string `json:"health_status"`
		Embed  bool   `json:"embed"`
	}
	e.do("GET", "/api/v1/portal", nil, nil).json(t, &tiles)
	if len(tiles) != 2 || tiles[0].Health != "up" || tiles[1].Health != "down" || !tiles[0].Embed {
		t.Fatalf("tiles: %+v", tiles)
	}
	// A viewer sees only the tile their role allows, and cannot manage tiles.
	v := e.as(auth.RoleViewer)
	v.do("GET", "/api/v1/portal", nil, nil).json(t, &tiles)
	if len(tiles) != 1 || tiles[0].Title != "Plex" {
		t.Fatalf("viewer tiles: %+v", tiles)
	}
	if r := v.do("GET", "/api/v1/portal/tiles", nil, nil); r.code != http.StatusForbidden {
		t.Fatalf("viewer listed tile config: %d", r.code)
	}
	e.withTMDB()
	e.do("POST", "/api/v1/library", map[string]any{"media_type": "movie", "tmdb_id": testutil.MatrixID}, nil)
	var found struct {
		Library  []map[string]any `json:"library"`
		Tiles    []map[string]any `json:"tiles"`
		Discover []map[string]any `json:"discover"`
	}
	e.do("GET", "/api/v1/search?q=matrix", nil, nil).json(t, &found)
	if len(found.Library) != 1 || len(found.Discover) != 1 || found.Discover[0]["library_id"] == nil {
		t.Fatalf("search: %+v", found)
	}
	e.do("GET", "/api/v1/search?q=router", nil, nil).json(t, &found)
	if len(found.Tiles) != 1 {
		t.Fatalf("admin tile search: %+v", found.Tiles)
	}
	v.do("GET", "/api/v1/search?q=router", nil, nil).json(t, &found)
	if len(found.Tiles) != 0 {
		t.Fatal("viewer found an admin-only tile through search")
	}
	// Viewers get no discover results: they cannot request.
	v.do("GET", "/api/v1/search?q=matrix", nil, nil).json(t, &found)
	if len(found.Discover) != 0 || len(found.Library) != 1 {
		t.Fatalf("viewer search: %+v", found)
	}
}

func TestPresetsAPI(t *testing.T) {
	e := newEnv(t)
	e.setup()
	var presets []struct {
		ID      int64    `json:"id"`
		Name    string   `json:"name"`
		Builtin bool     `json:"is_builtin"`
		Rate    *float64 `json:"max_gb_per_hour"`
	}
	e.do("GET", "/api/v1/presets", nil, nil).json(t, &presets)
	if len(presets) < 4 || presets[0].Name != "1080p - Smallest File" || !presets[0].Builtin || *presets[0].Rate != 3 {
		t.Fatalf("built-ins: %+v", presets)
	}
	id := presets[0].ID
	// Evaluate: 3 GB/hour over two hours caps at 6 GiB.
	r := e.do("POST", "/api/v1/presets/evaluate", map[string]any{"preset_id": id, "runtime_minutes": 120, "candidates": []map[string]any{
		{"title": "Film.2020.1080p.WEB-DL.x264-A", "size_gb": 5}, {"title": "Film.2020.1080p.WEB-DL.x264-B", "size_gb": 7}, {"title": "Film.2020.HDCAM.x264-C", "size_gb": 2},
	}}, nil)
	var ev struct {
		MaxBytes int64 `json:"max_bytes"`
		Ranked   []struct {
			Decision struct {
				Accepted   bool     `json:"accepted"`
				Rejections []string `json:"rejections"`
			} `json:"decision"`
		} `json:"ranked"`
	}
	r.json(t, &ev)
	if r.code != 200 || ev.MaxBytes != 6<<30 || len(ev.Ranked) != 3 || !ev.Ranked[0].Decision.Accepted || ev.Ranked[1].Decision.Accepted || ev.Ranked[2].Decision.Accepted {
		t.Fatalf("evaluate: %d %s", r.code, r.body)
	}
	// Clone, edit, delete.
	r = e.do("POST", fmt.Sprintf("/api/v1/presets/%d/clone", id), map[string]any{"name": "Mine"}, nil)
	var clone struct {
		ID      int64 `json:"id"`
		Builtin bool  `json:"is_builtin"`
	}
	r.json(t, &clone)
	if r.code != 200 || clone.Builtin {
		t.Fatalf("clone: %d %s", r.code, r.body)
	}
	r = e.do("PUT", fmt.Sprintf("/api/v1/presets/%d", clone.ID), map[string]any{"name": "Mine", "max_gb_per_hour": 1.5, "ladder": []map[string]any{{"resolution": 720, "source": "webdl"}}, "hard_blocks": map[string]any{"cam": false}}, nil)
	if r.code != 200 || !strings.Contains(string(r.body), `"max_gb_per_hour":1.5`) || !strings.Contains(string(r.body), `"cam":false`) || !strings.Contains(string(r.body), `"ts":true`) {
		t.Fatalf("edit: %d %s", r.code, r.body)
	}
	if r := e.do("PUT", fmt.Sprintf("/api/v1/presets/%d", clone.ID), map[string]any{"name": "1080p - Smallest File"}, nil); r.code != 400 {
		t.Fatalf("duplicate name accepted: %d", r.code)
	}
	if r := e.as(auth.RoleEditor).do("DELETE", fmt.Sprintf("/api/v1/presets/%d", clone.ID), nil, nil); r.code != http.StatusForbidden {
		t.Fatalf("editor deleted a preset: %d", r.code)
	}
	if r := e.do("DELETE", fmt.Sprintf("/api/v1/presets/%d", clone.ID), nil, nil); r.code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", r.code, r.body)
	}
	r = e.do("POST", "/api/v1/release/parse", map[string]any{"title": "Show.S02E05.720p.HDTV.x264-GRP"}, nil)
	if !strings.Contains(string(r.body), `"season":2`) || !strings.Contains(string(r.body), `"resolution":720`) {
		t.Fatalf("parse: %s", r.body)
	}
}
