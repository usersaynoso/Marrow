package api

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/usersaynoso/marrow/internal/auth"
	"github.com/usersaynoso/marrow/internal/mediainfo"
	"github.com/usersaynoso/marrow/internal/testutil"
)

func (e *testEnv) waitImport() importStatus {
	e.t.Helper()
	var st importStatus
	for i := 0; i < 400; i++ {
		e.do("GET", "/api/v1/import/status", nil, nil).json(e.t, &st)
		if !st.Running && st.FinishedAt > 0 {
			return st
		}
		time.Sleep(25 * time.Millisecond)
	}
	e.t.Fatalf("the import never finished: %+v", st)
	return st
}

func TestNotificationsBackupsTunnelDoctor(t *testing.T) {
	e := newEnv(t)
	e.setup()
	editor := e.as(auth.RoleEditor)

	// ---- notifications
	got := make(chan string, 4)
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got <- r.Header.Get("X-Marrow-Signature")
	}))
	defer hook.Close()
	e.app.Notify.Client = http.DefaultClient
	var meta struct {
		Kinds  []any `json:"kinds"`
		Events []any `json:"events"`
	}
	e.do("GET", "/api/v1/notifications/meta", nil, nil).json(t, &meta)
	if len(meta.Kinds) != 7 || len(meta.Events) < 6 {
		t.Errorf("meta: %+v", meta)
	}
	if r := e.do("POST", "/api/v1/notification-channels", map[string]any{"name": "D", "kind": "discord", "config": map[string]any{}}, nil); r.code != 400 {
		t.Errorf("discord with no webhook: %d %s", r.code, r.body)
	}
	if r := e.do("POST", "/api/v1/notification-channels", map[string]any{"name": "W", "kind": "webhook", "config": map[string]any{"url": hook.URL}, "events_json": []string{"nonsense"}}, nil); r.code != 400 {
		t.Errorf("unknown event: %d %s", r.code, r.body)
	}
	r := e.do("POST", "/api/v1/notification-channels", map[string]any{"name": "W", "kind": "webhook", "enabled": true, "config": map[string]any{"url": hook.URL, "secret": "hook-secret-value"}, "events_json": []string{"grab", "import"}}, nil)
	if r.code != 200 || strings.Contains(string(r.body), "hook-secret-value") {
		t.Fatalf("create channel: %d %s", r.code, r.body)
	}
	var ch struct {
		ID int64 `json:"id"`
	}
	r.json(t, &ch)
	if r := e.do("POST", "/api/v1/notification-channels/test", map[string]any{"id": ch.ID}, nil); r.code != 200 {
		t.Fatalf("test channel: %d %s", r.code, r.body)
	}
	select {
	case sig := <-got:
		if !strings.HasPrefix(sig, "sha256=") {
			t.Errorf("the test message was not signed: %q", sig)
		}
	case <-time.After(3 * time.Second):
		t.Error("no test message arrived")
	}
	if r := editor.do("GET", "/api/v1/notification-channels", nil, nil); r.code != 403 {
		t.Errorf("editor read channels: %d", r.code)
	}

	// ---- backups
	if r := editor.do("POST", "/api/v1/backups", nil, nil); r.code != 403 {
		t.Errorf("editor made a backup: %d", r.code)
	}
	var bk struct {
		Entries []struct {
			ID   int64  `json:"id"`
			Name string `json:"name"`
			Size int64  `json:"size_bytes"`
		} `json:"entries"`
		Config struct {
			Keep int `json:"keep"`
		} `json:"config"`
	}
	r = e.do("POST", "/api/v1/backups", nil, nil)
	r.json(t, &bk)
	if r.code != 200 || len(bk.Entries) != 1 || bk.Entries[0].Size == 0 {
		t.Fatalf("create backup: %d %s", r.code, r.body)
	}
	r = e.do("GET", fmt.Sprintf("/api/v1/backups/%d/download", bk.Entries[0].ID), nil, nil)
	zr, err := zip.NewReader(bytes.NewReader(r.body), int64(len(r.body)))
	if r.code != 200 || err != nil || len(zr.File) < 2 {
		t.Fatalf("download backup: %d %v", r.code, err)
	}
	for _, f := range zr.File {
		if f.Name == "master.key" {
			t.Error("the backup holds the master key without being asked to")
		}
	}
	if r := e.do("PUT", "/api/v1/settings/backups", map[string]any{"enabled": true, "interval_hours": 12, "keep": 3}, nil); r.code != 200 || !strings.Contains(string(r.body), `"keep":3`) {
		t.Errorf("save backup settings: %d %s", r.code, r.body)
	}
	if r := e.do("PUT", "/api/v1/settings/backups", map[string]any{"enabled": true, "interval_hours": 0, "keep": 0}, nil); r.code != 400 {
		t.Errorf("nonsense backup settings: %d %s", r.code, r.body)
	}
	if r := e.do("DELETE", fmt.Sprintf("/api/v1/backups/%d", bk.Entries[0].ID), nil, nil); r.code != 204 {
		t.Errorf("delete backup: %d %s", r.code, r.body)
	}
	if r := e.do("DELETE", "/api/v1/backups/999", nil, nil); r.code != 404 {
		t.Errorf("delete a missing backup: %d", r.code)
	}

	// ---- tunnel
	r = e.do("GET", "/api/v1/tunnel", nil, nil)
	if r.code != 200 || !strings.Contains(string(r.body), `"mode":"off"`) {
		t.Fatalf("tunnel: %d %s", r.code, r.body)
	}
	if r := e.do("PUT", "/api/v1/tunnel", map[string]any{"mode": "token"}, nil); r.code != 400 {
		t.Errorf("token mode with no token: %d %s", r.code, r.body)
	}
	if r := e.do("PUT", "/api/v1/tunnel", map[string]any{"mode": "sideways"}, nil); r.code != 400 {
		t.Errorf("unknown mode: %d", r.code)
	}
	if r := editor.do("GET", "/api/v1/tunnel", nil, nil); r.code != 403 {
		t.Errorf("editor read the tunnel: %d", r.code)
	}

	// ---- doctor
	var rep struct {
		Worst   string `json:"worst"`
		Results []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"results"`
	}
	r = e.do("GET", "/api/v1/doctor", nil, nil)
	r.json(t, &rep)
	if r.code != 200 || len(rep.Results) < 10 || rep.Worst == "" {
		t.Fatalf("doctor: %d %s", r.code, r.body)
	}
	if r := e.do("GET", "/api/v1/doctor/summary", nil, nil); r.code != 200 || !strings.Contains(string(r.body), "worst") {
		t.Errorf("summary: %d %s", r.code, r.body)
	}
	r = e.do("GET", "/api/v1/doctor/bundle", nil, nil)
	zr, err = zip.NewReader(bytes.NewReader(r.body), int64(len(r.body)))
	if r.code != 200 || err != nil || len(zr.File) < 2 {
		t.Fatalf("bundle: %d %v", r.code, err)
	}
	if bytes.Contains(r.body, []byte("hook-secret-value")) {
		t.Error("the bundle holds a secret")
	}
	if r := editor.do("GET", "/api/v1/doctor/bundle", nil, nil); r.code != 403 {
		t.Errorf("editor took a bundle: %d", r.code)
	}
}

func TestCalendarWantedAndBulk(t *testing.T) {
	e := newEnv(t)
	e.setup()
	e.withTMDB()
	no := false
	ids := map[string]int64{}
	for name, body := range map[string]map[string]any{
		"film": {"media_type": "movie", "tmdb_id": testutil.MatrixID, "search_on_add": no},
		"show": {"media_type": "tv", "tmdb_id": testutil.BreakingBadID, "search_on_add": no},
	} {
		var added struct {
			ID int64 `json:"id"`
		}
		r := e.do("POST", "/api/v1/library", body, nil)
		r.json(t, &added)
		if r.code != 200 || added.ID == 0 {
			t.Fatalf("add %s: %d %s", name, r.code, r.body)
		}
		ids[name] = added.ID
	}

	// ---- calendar
	var cal []struct {
		Date    string `json:"date"`
		Kind    string `json:"kind"`
		Title   string `json:"title"`
		Season  int    `json:"season"`
		Episode int    `json:"episode"`
	}
	e.do("GET", "/api/v1/calendar?from=2008-01-01&to=2008-12-31", nil, nil).json(t, &cal)
	if len(cal) != 3 || cal[0].Date != "2008-01-20" || cal[0].Kind != "episode" || cal[0].Title != "Breaking Bad" || cal[2].Episode != 3 {
		t.Errorf("2008: %+v", cal)
	}
	e.do("GET", "/api/v1/calendar?from=1999-01-01&to=1999-12-31", nil, nil).json(t, &cal)
	kinds := map[string]string{}
	for _, c := range cal {
		kinds[c.Kind] = c.Date
	}
	if kinds["cinema"] != "1999-03-31" || len(cal) < 2 {
		t.Errorf("1999: %+v", cal)
	}
	// Specials are left out.
	e.do("GET", "/api/v1/calendar?from=2009-02-01&to=2009-02-28", nil, nil).json(t, &cal)
	if len(cal) != 0 {
		t.Errorf("specials on the calendar: %+v", cal)
	}
	for _, q := range []string{"", "?from=2008-01-01", "?from=2008-13-01&to=2008-12-31", "?from=2008-02-01&to=2008-01-01", "?from=2000-01-01&to=2008-01-01"} {
		if r := e.do("GET", "/api/v1/calendar"+q, nil, nil); r.code != 400 {
			t.Errorf("calendar%s: %d", q, r.code)
		}
	}
	var feed struct {
		URL string `json:"url"`
	}
	e.do("GET", "/api/v1/calendar/feed", nil, nil).json(t, &feed)
	i := strings.Index(feed.URL, "/feeds/calendar/")
	if i < 0 || !strings.HasSuffix(feed.URL, ".ics") {
		t.Fatalf("feed url: %q", feed.URL)
	}
	feedPath := feed.URL[i:]
	// The same address comes back each time.
	var again struct {
		URL string `json:"url"`
	}
	e.do("GET", "/api/v1/calendar/feed", nil, nil).json(t, &again)
	if again.URL != feed.URL {
		t.Error("the feed address changed between reads")
	}
	anon := &testEnv{t: t, app: e.app, srv: e.srv, h: e.h, remote: "203.0.113.9:1000"}
	// Give the future episode a near date so the feed has something in it.
	soon := time.Now().AddDate(0, 0, 5).Format("2006-01-02")
	if _, err := e.app.DB.Exec(`UPDATE episodes SET air_date = ?, title = 'Semi; colon, comma' WHERE media_item_id = ? AND season_number = 2 AND episode_number = 2`, soon, ids["show"]); err != nil {
		t.Fatal(err)
	}
	r := anon.do("GET", feedPath, nil, nil)
	body := string(r.body)
	if r.code != 200 || !strings.HasPrefix(r.hdr.Get("Content-Type"), "text/calendar") || !strings.Contains(body, "BEGIN:VCALENDAR") ||
		!strings.Contains(body, `SUMMARY:Breaking Bad 2x02 - Semi\; colon\, comma`) || !strings.Contains(body, "DTSTART;VALUE=DATE:"+strings.ReplaceAll(soon, "-", "")) {
		t.Fatalf("feed: %d %s", r.code, body)
	}
	if r := anon.do("GET", "/feeds/calendar/"+strings.Repeat("0", 48)+".ics", nil, nil); r.code != 404 {
		t.Errorf("a wrong feed token: %d", r.code)
	}
	if r := anon.do("GET", "/api/v1/calendar?from=2008-01-01&to=2008-12-31", nil, nil); r.code != 401 {
		t.Errorf("anonymous calendar: %d", r.code)
	}
	e.do("POST", "/api/v1/calendar/feed/reset", nil, nil).json(t, &again)
	if again.URL == feed.URL {
		t.Error("reset kept the old address")
	}
	if r := anon.do("GET", feedPath, nil, nil); r.code != 404 {
		t.Errorf("the old feed address still works: %d", r.code)
	}

	// ---- wanted
	var wanted struct {
		Kind    string `json:"kind"`
		Missing int    `json:"missing"`
		Cutoff  int    `json:"cutoff"`
		Rows    []struct {
			ItemID  int64  `json:"item_id"`
			Title   string `json:"title"`
			Season  *int   `json:"season_number"`
			Episode *int   `json:"episode_number"`
		} `json:"rows"`
	}
	r = e.do("GET", "/api/v1/wanted", nil, nil)
	r.json(t, &wanted)
	// The film, three episodes of season 1 and the first of season 2.
	if r.code != 200 || wanted.Kind != "missing" || wanted.Missing != 5 || len(wanted.Rows) != 5 {
		t.Fatalf("wanted: %d %s", r.code, r.body)
	}
	r = e.do("GET", "/api/v1/wanted?kind=cutoff", nil, nil)
	r.json(t, &wanted)
	if r.code != 200 || wanted.Kind != "cutoff" || len(wanted.Rows) != 0 {
		t.Fatalf("cutoff: %d %s", r.code, r.body)
	}
	// A file below its preset's cutoff shows up as an upgrade candidate.
	if _, err := e.app.DB.Exec(`UPDATE presets SET upgrade_enabled = 1, upgrade_cutoff_tier = 5 WHERE id = (SELECT preset_id FROM media_items WHERE id = ?)`, ids["film"]); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.DB.Exec(`INSERT INTO media_files (media_item_id, storage_backend_id, storage_key, size_bytes, resolution, source, quality_tier, created_at) VALUES (?, 1, '/x/matrix.mkv', 100, 720, 'hdtv', 1, 1)`, ids["film"]); err != nil {
		t.Fatal(err)
	}
	r = e.do("GET", "/api/v1/wanted?kind=cutoff", nil, nil)
	r.json(t, &wanted)
	if len(wanted.Rows) != 1 || wanted.Rows[0].Title != "The Matrix" || wanted.Cutoff != 1 {
		t.Fatalf("cutoff with a poor file: %s", r.body)
	}
	if r := e.do("POST", "/api/v1/wanted/search", map[string]any{"item_ids": []int64{}}, nil); r.code != 400 {
		t.Errorf("search nothing: %d", r.code)
	}
	viewer := e.as(auth.RoleViewer)
	if r := viewer.do("GET", "/api/v1/wanted", nil, nil); r.code != 403 {
		t.Errorf("viewer read wanted: %d", r.code)
	}

	// ---- mass editor
	both := []int64{ids["film"], ids["show"]}
	if r := e.do("POST", "/api/v1/library/bulk", map[string]any{"ids": both}, nil); r.code != 400 {
		t.Errorf("bulk with nothing to change: %d", r.code)
	}
	if r := e.do("POST", "/api/v1/library/bulk", map[string]any{"ids": both, "preset_id": 9999}, nil); r.code != 400 {
		t.Errorf("bulk with a missing preset: %d", r.code)
	}
	if r := e.do("POST", "/api/v1/library/bulk", map[string]any{"ids": both, "monitor_mode": "sideways"}, nil); r.code != 400 {
		t.Errorf("bulk with a bad monitor mode: %d", r.code)
	}
	r = e.do("POST", "/api/v1/library/bulk", map[string]any{"ids": both, "monitored": false}, nil)
	if r.code != 200 || !strings.Contains(string(r.body), `"updated":2`) {
		t.Fatalf("bulk unmonitor: %d %s", r.code, r.body)
	}
	var n int
	_ = e.app.DB.QueryRow(`SELECT COUNT(*) FROM media_items WHERE monitored = 0`).Scan(&n)
	if n != 2 {
		t.Errorf("unmonitored titles: %d", n)
	}
	e.do("GET", "/api/v1/wanted", nil, nil).json(t, &wanted)
	if wanted.Missing != 0 {
		t.Errorf("unmonitored titles are still wanted: %d", wanted.Missing)
	}
	// A films folder is applied to films only.
	dir := t.TempDir()
	r = e.do("POST", "/api/v1/root-folders", map[string]any{"storage_backend_id": 1, "path": filepath.Join(dir, "Films"), "media_type": "movie"}, nil)
	var root struct {
		ID int64 `json:"id"`
	}
	r.json(t, &root)
	r = e.do("POST", "/api/v1/library/bulk", map[string]any{"ids": both, "root_folder_id": root.ID}, nil)
	if r.code != 200 || !strings.Contains(string(r.body), `"updated":1`) {
		t.Fatalf("bulk move: %d %s", r.code, r.body)
	}
	editor := e.as(auth.RoleEditor)
	if r := editor.do("POST", "/api/v1/library/bulk", map[string]any{"ids": both, "delete": true, "delete_files": true}, nil); r.code != 403 {
		t.Errorf("editor bulk-deleted files: %d", r.code)
	}
	r = editor.do("POST", "/api/v1/library/bulk", map[string]any{"ids": []int64{ids["show"]}, "delete": true}, nil)
	if r.code != 200 || !strings.Contains(string(r.body), `"deleted":1`) {
		t.Fatalf("bulk delete: %d %s", r.code, r.body)
	}
	_ = e.app.DB.QueryRow(`SELECT COUNT(*) FROM media_items`).Scan(&n)
	if n != 1 {
		t.Errorf("titles left: %d", n)
	}
}

func TestImportFromArrAndFolderScan(t *testing.T) {
	e := newEnv(t)
	e.setup()
	e.withTMDB()
	e.app.Importer.Probe = func(context.Context, string) (*mediainfo.Info, error) { return nil, mediainfo.ErrNoFFprobe }
	dir := t.TempDir()
	films, shows := filepath.Join(dir, "Films"), filepath.Join(dir, "TV")
	big := make([]byte, 21<<20)
	mk := func(p string) {
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, big, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mk(filepath.Join(films, "The Matrix (1999)", "The.Matrix.1999.1080p.BluRay.x264-GRP.mkv"))
	mk(filepath.Join(shows, "Breaking Bad", "Season 01", "Breaking.Bad.S01E01.720p.HDTV.x264-GRP.mkv"))
	mk(filepath.Join(shows, "Breaking Bad", "Season 01", "Breaking.Bad.S01E02.720p.HDTV.x264-GRP.mkv"))
	mk(filepath.Join(shows, "Breaking Bad", "Season 01", "mystery.mkv"))
	mk(filepath.Join(shows, "Nobody Knows This One (2031)", "file.mkv"))
	var filmRoot, tvRoot struct {
		ID int64 `json:"id"`
	}
	e.do("POST", "/api/v1/root-folders", map[string]any{"storage_backend_id": 1, "path": films, "media_type": "movie"}, nil).json(t, &filmRoot)
	e.do("POST", "/api/v1/root-folders", map[string]any{"storage_backend_id": 1, "path": shows, "media_type": "tv"}, nil).json(t, &tvRoot)
	if filmRoot.ID == 0 || tvRoot.ID == 0 {
		t.Fatal("root folders were not created")
	}

	// ---- Radarr, whose paths are the same films folder seen from its container
	arr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "arr-key-value" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/v3/system/status":
			w.Write([]byte(`{"appName":"Radarr","version":"5.0.0"}`))
		case "/api/v3/qualityprofile":
			w.Write([]byte(`[]`))
		case "/api/v3/movie":
			w.Write([]byte(`[{"title":"The Matrix","year":1999,"tmdbId":603,"monitored":true,"path":"/movies/The Matrix (1999)","hasFile":true},
				{"title":"Not Out Yet","year":2031,"tmdbId":9001,"monitored":false,"path":"/movies/Not Out Yet (2031)","hasFile":false}]`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer arr.Close()
	src := map[string]any{"kind": "radarr", "url": arr.URL, "api_key": "arr-key-value", "take_files": true, "path_from": "/movies", "path_to": films}
	var pre struct {
		Titles []struct {
			Title     string `json:"title"`
			InLibrary bool   `json:"in_library"`
			Reachable bool   `json:"files_reachable"`
			LocalPath string `json:"local_path"`
		} `json:"titles"`
		Reachable int `json:"files_reachable"`
	}
	r := e.do("POST", "/api/v1/import/arr/preview", src, nil)
	r.json(t, &pre)
	if r.code != 200 || len(pre.Titles) != 2 || pre.Reachable != 1 || !pre.Titles[1].Reachable || pre.Titles[1].InLibrary || strings.Contains(string(r.body), "arr-key-value") {
		t.Fatalf("preview: %d %s", r.code, r.body)
	}
	bad := map[string]any{"kind": "radarr", "url": arr.URL, "api_key": "wrong"}
	if r := e.do("POST", "/api/v1/import/arr/preview", bad, nil); r.code != http.StatusBadGateway || !strings.Contains(string(r.body), "API key was refused") {
		t.Errorf("bad key: %d %s", r.code, r.body)
	}
	if r := e.as(auth.RoleEditor).do("POST", "/api/v1/import/arr/preview", src, nil); r.code != 403 {
		t.Errorf("editor ran an import preview: %d", r.code)
	}
	if r := e.do("POST", "/api/v1/import/arr/run", src, nil); r.code != http.StatusAccepted {
		t.Fatalf("run: %d %s", r.code, r.body)
	}
	st := e.waitImport()
	if st.Added != 2 || st.Files != 1 || len(st.Problems) != 0 || st.Done != 2 {
		t.Fatalf("radarr import: %+v", st)
	}
	var key, status string
	var monitored bool
	if err := e.app.DB.QueryRow(`SELECT f.storage_key, m.status, m.monitored FROM media_files f JOIN media_items m ON m.id = f.media_item_id WHERE m.tmdb_id = 603`).Scan(&key, &status, &monitored); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(key, "The.Matrix.1999.1080p.BluRay.x264-GRP.mkv") || status != "available" || !monitored {
		t.Errorf("adopted film: %q %s %v", key, status, monitored)
	}
	_ = e.app.DB.QueryRow(`SELECT monitored FROM media_items WHERE tmdb_id = 9001`).Scan(&monitored)
	if monitored {
		t.Error("an unmonitored film came across monitored")
	}
	// Nothing moved, and running again changes nothing.
	if _, err := os.Stat(filepath.Join(films, "The Matrix (1999)", "The.Matrix.1999.1080p.BluRay.x264-GRP.mkv")); err != nil {
		t.Errorf("the film was moved: %v", err)
	}
	e.do("POST", "/api/v1/import/arr/run", src, nil)
	if st = e.waitImport(); st.Added != 0 || st.Existing != 2 || st.Files != 0 {
		t.Errorf("second run: %+v", st)
	}

	// ---- folder scan of the series folder
	var scan struct {
		Folders []struct {
			Name   string `json:"name"`
			Title  string `json:"title"`
			Videos int    `json:"videos"`
			ItemID int64  `json:"item_id"`
		} `json:"folders"`
		New int `json:"with_new_files"`
	}
	r = e.do("POST", "/api/v1/import/scan/preview", map[string]any{"root_folder_id": tvRoot.ID}, nil)
	r.json(t, &scan)
	if r.code != 200 || len(scan.Folders) != 2 || scan.Folders[0].Name != "Breaking Bad" || scan.Folders[0].Videos != 3 || scan.New != 2 {
		t.Fatalf("scan preview: %d %s", r.code, r.body)
	}
	if r := e.do("POST", "/api/v1/import/scan/preview", map[string]any{"root_folder_id": 999}, nil); r.code != 400 {
		t.Errorf("scan of a missing folder: %d", r.code)
	}
	if r := e.do("POST", "/api/v1/import/scan/run", map[string]any{"root_folder_id": tvRoot.ID}, nil); r.code != http.StatusAccepted {
		t.Fatalf("scan run: %d %s", r.code, r.body)
	}
	st = e.waitImport()
	if st.Added != 1 || st.Files != 2 || len(st.Problems) != 2 {
		t.Fatalf("scan: %+v", st)
	}
	joined := strings.Join(st.Problems, "\n")
	if !strings.Contains(joined, "mystery.mkv") || !strings.Contains(joined, "Nobody Knows This One (2031): no confident match") {
		t.Errorf("problems: %s", joined)
	}
	var have int
	_ = e.app.DB.QueryRow(`SELECT COUNT(*) FROM episodes e JOIN media_items m ON m.id = e.media_item_id WHERE m.tmdb_id = ? AND e.status = 'available'`, testutil.BreakingBadID).Scan(&have)
	if have != 2 {
		t.Errorf("episodes with files: %d", have)
	}
	var folder string
	_ = e.app.DB.QueryRow(`SELECT folder FROM media_items WHERE tmdb_id = ?`, testutil.BreakingBadID).Scan(&folder)
	if folder != "Breaking Bad" {
		t.Errorf("series folder: %q", folder)
	}
	// The preview now knows the folder and its files.
	e.do("POST", "/api/v1/import/scan/preview", map[string]any{"root_folder_id": tvRoot.ID}, nil).json(t, &scan)
	if scan.Folders[0].ItemID == 0 {
		t.Errorf("the scanned folder is not matched to its title: %+v", scan.Folders[0])
	}
}

func TestCompatShims(t *testing.T) {
	e := newEnv(t)
	e.setup()
	e.withTMDB()
	var key struct{ Key string }
	e.do("POST", "/api/v1/me/api-keys", map[string]any{"name": "bot", "scope": "admin"}, nil).json(t, &key)
	var ro struct{ Key string }
	e.do("POST", "/api/v1/me/api-keys", map[string]any{"name": "ro", "scope": "read"}, nil).json(t, &ro)
	bot := &testEnv{t: t, app: e.app, srv: e.srv, h: e.h, remote: "203.0.113.77:1000"}
	hdr := map[string]string{"X-Api-Key": key.Key, "X-Requested-With": ""}
	roHdr := map[string]string{"X-Api-Key": ro.Key, "X-Requested-With": ""}

	// ---- Radarr
	if r := bot.do("GET", "/compat/radarr/api/v3/system/status", nil, map[string]string{"X-Requested-With": ""}); r.code != 401 {
		t.Errorf("radarr without a key: %d", r.code)
	}
	if r := bot.do("GET", "/compat/radarr/api/v3/system/status?apikey="+key.Key, nil, map[string]string{"X-Requested-With": ""}); r.code != 200 || !strings.Contains(string(r.body), `"appName":"Radarr"`) {
		t.Errorf("radarr status: %d %s", r.code, r.body)
	}
	for _, p := range []string{"qualityprofile", "rootfolder", "tag", "health", "queue", "movie"} {
		if r := bot.do("GET", "/compat/radarr/api/v3/"+p, nil, hdr); r.code != 200 {
			t.Errorf("radarr %s: %d %s", p, r.code, r.body)
		}
	}
	r := bot.do("GET", "/compat/radarr/api/v3/movie/lookup?term=tmdb:603", nil, hdr)
	if r.code != 200 || !strings.Contains(string(r.body), `"tmdbId":603`) || !strings.Contains(string(r.body), `"title":"The Matrix"`) {
		t.Fatalf("radarr lookup: %d %s", r.code, r.body)
	}
	if r := bot.do("POST", "/compat/radarr/api/v3/movie", map[string]any{"tmdbId": 603, "monitored": true}, roHdr); r.code != 403 {
		t.Errorf("a read key added a film: %d", r.code)
	}
	r = bot.do("POST", "/compat/radarr/api/v3/movie", map[string]any{"tmdbId": 603, "qualityProfileId": 1, "monitored": true, "addOptions": map[string]any{"searchForMovie": false}}, hdr)
	var movie struct {
		ID        int64  `json:"id"`
		Title     string `json:"title"`
		Monitored bool   `json:"monitored"`
		HasFile   bool   `json:"hasFile"`
		Cinemas   string `json:"inCinemas"`
	}
	r.json(t, &movie)
	if r.code != 201 || movie.ID == 0 || movie.Title != "The Matrix" || !movie.Monitored || movie.HasFile || movie.Cinemas != "1999-03-31T00:00:00Z" {
		t.Fatalf("radarr add: %d %s", r.code, r.body)
	}
	if r := bot.do("POST", "/compat/radarr/api/v3/movie", map[string]any{"tmdbId": 603}, hdr); r.code != 400 || !strings.Contains(string(r.body), "already been added") {
		t.Errorf("radarr add twice: %d %s", r.code, r.body)
	}
	if r := bot.do("GET", "/compat/radarr/api/v3/movie?tmdbId=603", nil, hdr); !strings.Contains(string(r.body), `"tmdbId":603`) {
		t.Errorf("radarr list by tmdb: %s", r.body)
	}
	if r := bot.do("GET", "/compat/radarr/api/v3/movie?tmdbId=1", nil, hdr); strings.TrimSpace(string(r.body)) != "[]" {
		t.Errorf("radarr list of an unknown film: %s", r.body)
	}
	if r := bot.do("PUT", fmt.Sprintf("/compat/radarr/api/v3/movie/%d", movie.ID), map[string]any{"monitored": false}, hdr); r.code != 202 || !strings.Contains(string(r.body), `"monitored":false`) {
		t.Errorf("radarr update: %d %s", r.code, r.body)
	}
	if r := bot.do("POST", "/compat/radarr/api/v3/command", map[string]any{"name": "RefreshMovie", "movieIds": []int64{movie.ID}}, hdr); r.code != 201 {
		t.Errorf("radarr command: %d %s", r.code, r.body)
	}
	if r := bot.do("GET", "/compat/radarr/api/v3/movie/999", nil, hdr); r.code != 404 {
		t.Errorf("radarr missing film: %d", r.code)
	}
	if r := bot.do("DELETE", fmt.Sprintf("/compat/radarr/api/v3/movie/%d", movie.ID), nil, hdr); r.code != 200 {
		t.Errorf("radarr delete: %d %s", r.code, r.body)
	}

	// ---- Sonarr
	r = bot.do("GET", "/compat/sonarr/api/v3/series/lookup?term=tvdb:81189", nil, hdr)
	if r.code != 200 || !strings.Contains(string(r.body), `"tvdbId":81189`) || !strings.Contains(string(r.body), `"seasonNumber":2`) {
		t.Fatalf("sonarr lookup: %d %s", r.code, r.body)
	}
	r = bot.do("POST", "/compat/sonarr/api/v3/series", map[string]any{"tvdbId": 81189, "monitored": true,
		"seasons":    []map[string]any{{"seasonNumber": 0, "monitored": false}, {"seasonNumber": 1, "monitored": false}, {"seasonNumber": 2, "monitored": true}},
		"addOptions": map[string]any{"searchForMissingEpisodes": false}}, hdr)
	var series struct {
		ID      int64  `json:"id"`
		Title   string `json:"title"`
		TVDB    int64  `json:"tvdbId"`
		Seasons []struct {
			Number    int  `json:"seasonNumber"`
			Monitored bool `json:"monitored"`
		} `json:"seasons"`
		Statistics struct {
			Total int `json:"totalEpisodeCount"`
		} `json:"statistics"`
	}
	r.json(t, &series)
	if r.code != 201 || series.Title != "Breaking Bad" || series.TVDB != 81189 || len(series.Seasons) != 3 || series.Seasons[1].Monitored || !series.Seasons[2].Monitored || series.Statistics.Total != 5 {
		t.Fatalf("sonarr add: %d %s", r.code, r.body)
	}
	r = bot.do("PUT", fmt.Sprintf("/compat/sonarr/api/v3/series/%d", series.ID), map[string]any{"monitored": true, "seasons": []map[string]any{{"seasonNumber": 1, "monitored": true}}}, hdr)
	r.json(t, &series)
	if r.code != 202 || !series.Seasons[1].Monitored {
		t.Errorf("sonarr season update: %d %s", r.code, r.body)
	}
	if r := bot.do("GET", "/compat/sonarr/api/v3/series?tvdbId=81189", nil, hdr); !strings.Contains(string(r.body), `"title":"Breaking Bad"`) {
		t.Errorf("sonarr list: %s", r.body)
	}
	if r := bot.do("GET", "/compat/sonarr/api/v3/languageprofile", nil, hdr); r.code != 200 {
		t.Errorf("sonarr language profiles: %d", r.code)
	}
	if r := bot.do("DELETE", fmt.Sprintf("/compat/sonarr/api/v3/series/%d", series.ID), nil, hdr); r.code != 200 {
		t.Errorf("sonarr delete: %d", r.code)
	}
	// A film id is not a series.
	if r := bot.do("DELETE", "/compat/sonarr/api/v3/series/999", nil, hdr); r.code != 404 {
		t.Errorf("sonarr delete of nothing: %d", r.code)
	}

	// ---- Overseerr
	if r := bot.do("GET", "/compat/overseerr/api/v1/status", nil, map[string]string{"X-Requested-With": ""}); r.code != 200 {
		t.Errorf("overseerr status: %d", r.code)
	}
	if r := bot.do("GET", "/compat/overseerr/api/v1/auth/me", nil, hdr); r.code != 200 || !strings.Contains(string(r.body), `"permissions":2`) {
		t.Errorf("overseerr me: %d %s", r.code, r.body)
	}
	r = bot.do("GET", "/compat/overseerr/api/v1/search?query=the%20matrix", nil, hdr)
	if r.code != 200 || !strings.Contains(string(r.body), `"mediaType":"movie"`) || !strings.Contains(string(r.body), `"posterPath":"/matrix.jpg"`) {
		t.Fatalf("overseerr search: %d %s", r.code, r.body)
	}
	if r := bot.do("POST", "/compat/overseerr/api/v1/request", map[string]any{"mediaType": "movie", "mediaId": 603}, roHdr); r.code != 403 {
		t.Errorf("a read key made a request: %d", r.code)
	}
	r = bot.do("POST", "/compat/overseerr/api/v1/request", map[string]any{"mediaType": "movie", "mediaId": 603}, hdr)
	if r.code != 201 || !strings.Contains(string(r.body), `"tmdbId":603`) || !strings.Contains(string(r.body), `"status":2`) {
		t.Fatalf("overseerr request: %d %s", r.code, r.body)
	}
	r = bot.do("POST", "/compat/overseerr/api/v1/request", map[string]any{"mediaType": "tv", "mediaId": testutil.BreakingBadID, "seasons": []int{2}}, hdr)
	if r.code != 201 {
		t.Fatalf("overseerr series request: %d %s", r.code, r.body)
	}
	if r := bot.do("POST", "/compat/overseerr/api/v1/request", map[string]any{"mediaType": "movie", "mediaId": 603}, hdr); r.code != 409 {
		t.Errorf("overseerr duplicate request: %d %s", r.code, r.body)
	}
	r = bot.do("GET", "/compat/overseerr/api/v1/request?take=10", nil, hdr)
	if r.code != 200 || !strings.Contains(string(r.body), `"results":2`) {
		t.Errorf("overseerr requests: %d %s", r.code, r.body)
	}
	if r := bot.do("GET", "/compat/overseerr/api/v1/movie/603", nil, hdr); r.code != 200 || !strings.Contains(string(r.body), `"mediaInfo"`) {
		t.Errorf("overseerr film: %d %s", r.code, r.body)
	}
	if r := bot.do("GET", fmt.Sprintf("/compat/overseerr/api/v1/tv/%d", testutil.BreakingBadID), nil, hdr); r.code != 200 || !strings.Contains(string(r.body), `"tvdbId":81189`) {
		t.Errorf("overseerr series: %d %s", r.code, r.body)
	}
}
