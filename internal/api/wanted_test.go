package api

import (
	"fmt"
	"testing"
	"time"

	"github.com/usersaynoso/marrow/internal/auth"
)

type wantedPage struct {
	Rows []struct {
		ItemID  int64  `json:"item_id"`
		Title   string `json:"title"`
		Count   int    `json:"count"`
		Episode *int64 `json:"episode_id"`
		Number  *int   `json:"episode_number"`
		Date    string `json:"date"`
	} `json:"rows"`
	Total   int `json:"total"`
	Titles  int `json:"titles"`
	Missing int `json:"missing"`
	Cutoff  int `json:"cutoff"`
}

func (p wantedPage) titles() string {
	s := ""
	for _, r := range p.Rows {
		s += r.Title + ";"
	}
	return s
}

func (e *testEnv) insert(q string, args ...any) int64 {
	e.t.Helper()
	r, err := e.app.DB.Exec(q, args...)
	if err != nil {
		e.t.Fatalf("%s: %v", q, err)
	}
	id, _ := r.LastInsertId()
	return id
}

func (e *testEnv) wantedFilm(title, date string, searched any) int64 {
	return e.insert(`INSERT INTO media_items (media_type, title, sort_title, year, release_date, status, last_search_at, added_at, updated_at) VALUES ('movie', ?, lower(?), 2020, ?, 'wanted', ?, 1, 1)`, title, title, date, searched)
}

func (e *testEnv) wantedShow(title string, episodes int) (int64, []int64) {
	id := e.insert(`INSERT INTO media_items (media_type, title, sort_title, year, status, added_at, updated_at) VALUES ('tv', ?, lower(?), 2020, 'wanted', 1, 1)`, title, title)
	sn := e.insert(`INSERT INTO seasons (media_item_id, season_number) VALUES (?, 1)`, id)
	var eps []int64
	for n := 1; n <= episodes; n++ {
		eps = append(eps, e.insert(`INSERT INTO episodes (media_item_id, season_id, season_number, episode_number, title, air_date, status) VALUES (?, ?, 1, ?, 'Ep', ?, 'wanted')`, id, sn, n, fmt.Sprintf("2021-01-%02d", n)))
	}
	return id, eps
}

func TestWantedFiltersSortsAndPages(t *testing.T) {
	e := newEnv(t)
	e.setup()
	get := func(q string) wantedPage {
		t.Helper()
		var p wantedPage
		r := e.do("GET", "/api/v1/wanted"+q, nil, nil)
		if r.code != 200 {
			t.Fatalf("wanted%s: %d %s", q, r.code, r.body)
		}
		r.json(t, &p)
		return p
	}
	e.wantedFilm("Zulu", "2024-01-01", 50)
	e.wantedFilm("100% Wolf", "2020-01-01", nil)
	long, _ := e.wantedShow("Long Show", 5)
	e.wantedShow("Short Show", 1)

	p := get("/titles")
	if p.titles() != "Zulu;Long Show;Short Show;100% Wolf;" || p.Total != 8 || p.Titles != 4 || p.Missing != 8 {
		t.Fatalf("titles: %+v", p)
	}
	// A title with one episode names it; one with several gives the count.
	if l, s := p.Rows[1], p.Rows[2]; l.Count != 5 || l.Episode != nil || l.Date != "2021-01-05" || s.Count != 1 || s.Episode == nil || *s.Number != 1 {
		t.Errorf("counts: %+v", p.Rows)
	}
	for q, want := range map[string]string{
		"/titles?sort=title":           "100% Wolf;Long Show;Short Show;Zulu;",
		"/titles?sort=searched":        "100% Wolf;Long Show;Short Show;Zulu;",
		"/titles?type=movie":           "Zulu;100% Wolf;",
		"/titles?type=tv":              "Long Show;Short Show;",
		"/titles?q=SHOW":               "Long Show;Short Show;",
		"/titles?q=%25":                "100% Wolf;", // a percent sign is not a wildcard
		"/titles?limit=2&offset=1":     "Long Show;Short Show;",
		"/titles?q=nothing":            "",
		"?type=movie&sort=title":       "100% Wolf;Zulu;",
		"?type=tv&sort=title&offset=5": "Short Show;",
	} {
		if got := get(q).titles(); got != want {
			t.Errorf("%s: %q, want %q", q, got, want)
		}
	}
	if p := get(fmt.Sprintf("?item=%d&sort=title&limit=2&offset=2", long)); len(p.Rows) != 2 || *p.Rows[0].Number != 3 || p.Total != 5 || p.Missing != 8 {
		t.Errorf("one title's episodes: %+v", p)
	}
	for _, q := range []string{"?type=music", "/titles?sort=size"} {
		if r := e.do("GET", "/api/v1/wanted"+q, nil, nil); r.code != 400 {
			t.Errorf("%s: %d", q, r.code)
		}
	}
	if r := e.as(auth.RoleRequester).do("GET", "/api/v1/wanted/titles", nil, nil); r.code != 403 {
		t.Errorf("a requester read wanted: %d", r.code)
	}
}

func TestWantedJudgesTheBestFile(t *testing.T) {
	e := newEnv(t)
	e.setup()
	e.insert(`UPDATE presets SET upgrade_enabled = 1, upgrade_cutoff_tier = 3`)
	film := func(title string, tiers ...int) {
		id := e.insert(`INSERT INTO media_items (media_type, title, sort_title, status, preset_id, added_at, updated_at) VALUES ('movie', ?, ?, 'available', (SELECT MIN(id) FROM presets), 1, 1)`, title, title)
		for _, n := range tiers {
			e.insert(`INSERT INTO media_files (media_item_id, storage_key, quality_tier, resolution, created_at) VALUES (?, 'x', ?, ?, 1)`, id, n, n*100)
		}
	}
	film("Met", 1, 3)
	film("Poor", 1, 2)
	var p wantedPage
	e.do("GET", "/api/v1/wanted/titles?kind=cutoff", nil, nil).json(t, &p)
	if p.titles() != "Poor;" || p.Rows[0].Count != 1 || p.Cutoff != 1 {
		t.Errorf("cutoff: %+v", p)
	}
}

func TestWantedStopMonitoring(t *testing.T) {
	e := newEnv(t)
	e.setup()
	film := e.wantedFilm("Film", "2020-01-01", nil)
	other := e.wantedFilm("Other", "2020-01-01", nil)
	show, eps := e.wantedShow("Show", 3)
	e.insert(`UPDATE episodes SET air_date = ?, status = 'unreleased' WHERE id = ?`, time.Now().AddDate(0, 1, 0).Format("2006-01-02"), eps[2])
	second, more := e.wantedShow("Second", 2)
	on := func(table string, id int64) (v bool) {
		_ = e.app.DB.QueryRow(`SELECT monitored FROM `+table+` WHERE id = ?`, id).Scan(&v)
		return v
	}
	if r := e.do("POST", "/api/v1/wanted/unmonitor", map[string]any{}, nil); r.code != 400 {
		t.Errorf("nothing chosen: %d", r.code)
	}
	if r := e.as(auth.RoleRequester).do("POST", "/api/v1/wanted/unmonitor", map[string]any{"item_ids": []int64{film}}, nil); r.code != 403 {
		t.Errorf("a requester changed the list: %d", r.code)
	}
	var out struct{ Films, Episodes int }
	r := e.as(auth.RoleEditor).do("POST", "/api/v1/wanted/unmonitor", map[string]any{"item_ids": []int64{film, show}, "episode_ids": []int64{more[0]}}, nil)
	r.json(t, &out)
	if r.code != 200 || out.Films != 1 || out.Episodes != 3 {
		t.Fatalf("unmonitor: %d %s", r.code, r.body)
	}
	if on("media_items", film) || !on("media_items", other) || on("episodes", eps[0]) || on("episodes", eps[1]) || on("episodes", more[0]) || !on("episodes", more[1]) {
		t.Error("the wrong things were changed")
	}
	// The series is still followed, and so is what has not aired yet.
	if !on("media_items", show) || !on("episodes", eps[2]) || !on("media_items", second) {
		t.Error("new episodes would no longer be fetched")
	}
	var p wantedPage
	e.do("GET", "/api/v1/wanted/titles?sort=title", nil, nil).json(t, &p)
	if p.titles() != "Other;Second;" {
		t.Errorf("left: %s", p.titles())
	}
}

// Wanted means monitored and missing. A title's stored status says "wanted"
// whether or not it is monitored.
func TestWantedLeavesOutWhatIsNotMonitored(t *testing.T) {
	e := newEnv(t)
	e.setup()
	e.insert(`UPDATE presets SET upgrade_enabled = 1, upgrade_cutoff_tier = 5`)
	poor := func(item int64, episode any) {
		e.insert(`UPDATE media_items SET preset_id = (SELECT MIN(id) FROM presets) WHERE id = ?`, item)
		e.insert(`INSERT INTO media_files (media_item_id, episode_id, storage_key, quality_tier, created_at) VALUES (?, ?, 'x', 1, 1)`, item, episode)
	}
	e.wantedFilm("On Film", "2020-01-01", nil)
	off := e.wantedFilm("Off Film", "2020-01-01", nil)
	poor(off, nil)
	show, eps := e.wantedShow("On Show", 3)
	offShow, offEps := e.wantedShow("Off Show", 2)
	poor(offShow, offEps[0])
	allOff, _ := e.wantedShow("Show With Nothing Monitored", 2)
	e.insert(`UPDATE media_items SET monitored = 0 WHERE id IN (?, ?)`, off, offShow)
	e.insert(`UPDATE episodes SET monitored = 0 WHERE id = ? OR media_item_id = ?`, eps[1], allOff)
	poor(show, eps[1])

	var p wantedPage
	e.do("GET", "/api/v1/wanted/titles?sort=title", nil, nil).json(t, &p)
	if p.titles() != "On Film;On Show;" || p.Titles != 2 || p.Total != 3 || p.Missing != 3 || p.Cutoff != 0 || p.Rows[1].Count != 2 {
		t.Errorf("titles: %+v", p)
	}
	e.do("GET", "/api/v1/wanted?sort=title", nil, nil).json(t, &p)
	if p.titles() != "On Film;On Show;On Show;" {
		t.Errorf("rows: %s", p.titles())
	}
	e.do("GET", "/api/v1/wanted/titles?kind=cutoff", nil, nil).json(t, &p)
	if len(p.Rows) != 0 {
		t.Errorf("could be better: %s", p.titles())
	}
	// Home's figure is the same one, for anyone signed in.
	var n struct{ Titles, Missing int }
	if r := e.as(auth.RoleViewer).do("GET", "/api/v1/wanted/count", nil, nil); r.code != 200 {
		t.Errorf("count: %d", r.code)
	} else if r.json(t, &n); n.Titles != 2 || n.Missing != 3 {
		t.Errorf("count: %+v", n)
	}
	var started struct{ Started int }
	e.do("POST", "/api/v1/wanted/search", map[string]any{"all": true}, nil).json(t, &started)
	if started.Started != 2 {
		t.Errorf("search all took %d titles", started.Started)
	}
	time.Sleep(100 * time.Millisecond)
}

func TestWantedSearches(t *testing.T) {
	e := newEnv(t)
	e.setup()
	show, eps := e.wantedShow("Show", 2)
	film := e.wantedFilm("Film", "2020-01-01", nil)
	path := fmt.Sprintf("/api/v1/library/%d/episodes/%d/search", show, eps[0])
	// No indexers: it says so, and an episode of something else is not found.
	if r := e.do("POST", path, map[string]any{}, nil); r.code != 412 {
		t.Errorf("episode search: %d %s", r.code, r.body)
	}
	if r := e.do("POST", fmt.Sprintf("/api/v1/library/%d/episodes/%d/search", film, eps[0]), nil, nil); r.code != 404 {
		t.Errorf("another title's episode: %d", r.code)
	}
	if r := e.as(auth.RoleRequester).do("POST", path, map[string]any{}, nil); r.code != 403 {
		t.Errorf("a requester searched: %d", r.code)
	}
	var out struct{ Started int }
	for _, c := range []struct {
		filter map[string]any
		want   int
	}{{nil, 2}, {map[string]any{"type": "movie"}, 1}, {map[string]any{"q": "sho"}, 1}} {
		r := e.do("POST", "/api/v1/wanted/search", map[string]any{"all": true, "filter": c.filter}, nil)
		r.json(t, &out)
		if r.code != 202 || out.Started != c.want {
			t.Errorf("search all %v: %d %s", c.filter, r.code, r.body)
		}
	}
	if r := e.do("POST", "/api/v1/wanted/search", map[string]any{"all": true, "filter": map[string]any{"q": "nothing"}}, nil); r.code != 400 {
		t.Errorf("search all of nothing: %d", r.code)
	}
	if r := e.do("POST", "/api/v1/wanted/search", map[string]any{"episode_ids": eps}, nil); r.code != 202 {
		t.Errorf("search episodes: %d %s", r.code, r.body)
	}
	// Background searches stop at once here, but let them end before the database closes.
	time.Sleep(100 * time.Millisecond)
}

func TestCalendarSaysWhatIsDownloading(t *testing.T) {
	e := newEnv(t)
	e.setup()
	show, eps := e.wantedShow("Show", 2)
	e.insert(`INSERT INTO queue_items (media_item_id, episode_ids, release_title, status, added_at, updated_at) VALUES (?, ?, 'R', 'downloading', 1, 1)`, show, fmt.Sprintf("[%d]", eps[1]))
	e.insert(`INSERT INTO queue_items (media_item_id, episode_ids, release_title, status, added_at, updated_at) VALUES (?, ?, 'R', 'failed', 1, 1)`, show, fmt.Sprintf("[%d]", eps[0]))
	var cal []struct{ Status string }
	e.do("GET", "/api/v1/calendar?from=2021-01-01&to=2021-01-31", nil, nil).json(t, &cal)
	if len(cal) != 2 || cal[0].Status != "wanted" || cal[1].Status != "downloading" {
		t.Errorf("calendar: %+v", cal)
	}
}
