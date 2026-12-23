package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// Episodes switched off one by one in Sonarr stay off in Marrow, and one
// switched on inside an unmonitored season stays on.
func TestSonarrImportKeepsEpisodeMonitoring(t *testing.T) {
	e := newEnv(t)
	e.setup()
	e.withTMDB()
	var root struct {
		ID int64 `json:"id"`
	}
	e.do("POST", "/api/v1/root-folders", map[string]any{"storage_backend_id": 1, "path": t.TempDir(), "media_type": "tv"}, nil).json(t, &root)
	if root.ID == 0 {
		t.Fatal("no root folder")
	}
	arr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/system/status":
			w.Write([]byte(`{"appName":"Sonarr","version":"4.0.10"}`))
		case "/api/v3/qualityprofile":
			w.Write([]byte(`[]`))
		case "/api/v3/series":
			w.Write([]byte(`[{"id":5,"title":"Breaking Bad","year":2008,"tvdbId":81189,"monitored":true,"path":"/tv/Breaking Bad",
				"seasons":[{"seasonNumber":0,"monitored":false},{"seasonNumber":1,"monitored":true},{"seasonNumber":2,"monitored":false}]}]`))
		case "/api/v3/episode":
			w.Write([]byte(`[{"seasonNumber":1,"episodeNumber":1,"monitored":true},{"seasonNumber":1,"episodeNumber":2,"monitored":false},{"seasonNumber":1,"episodeNumber":3,"monitored":true},
				{"seasonNumber":2,"episodeNumber":1,"monitored":true},{"seasonNumber":2,"episodeNumber":2,"monitored":false}]`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer arr.Close()
	if r := e.do("POST", "/api/v1/import/arr/run", map[string]any{"kind": "sonarr", "url": arr.URL, "api_key": "k"}, nil); r.code != http.StatusAccepted {
		t.Fatalf("run: %d %s", r.code, r.body)
	}
	if st := e.waitImport(); st.Added != 1 || len(st.Problems) != 0 {
		t.Fatalf("import: %+v", st)
	}
	rows, err := e.app.DB.Query(`SELECT season_number, episode_number, monitored FROM episodes WHERE season_number > 0 ORDER BY season_number, episode_number`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := map[[2]int]bool{}
	for rows.Next() {
		var s, n int
		var on bool
		if err := rows.Scan(&s, &n, &on); err != nil {
			t.Fatal(err)
		}
		got[[2]int{s, n}] = on
	}
	for k, want := range map[[2]int]bool{{1, 1}: true, {1, 2}: false, {1, 3}: true, {2, 1}: true, {2, 2}: false} {
		if on, found := got[k]; !found || on != want {
			t.Errorf("S%02dE%02d: monitored=%v (found %v), want %v", k[0], k[1], on, found, want)
		}
	}
}
