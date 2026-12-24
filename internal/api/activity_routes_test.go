package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/usersaynoso/marrow/internal/auth"
	"github.com/usersaynoso/marrow/internal/download"
)

func (e *testEnv) insert(q string, args ...any) int64 {
	e.t.Helper()
	res, err := e.app.DB.ExecContext(context.Background(), q, args...)
	if err != nil {
		e.t.Fatalf("%s: %v", q, err)
	}
	id, _ := res.LastInsertId()
	return id
}

func (e *testEnv) title(mediaType, title string) int64 {
	return e.insert(`INSERT INTO media_items (media_type, title, status, added_at, updated_at) VALUES (?, ?, 'wanted', 1, 1)`, mediaType, title)
}

func TestEpisodeLabel(t *testing.T) {
	c := func(season int, numbers ...int) (out []episodeCode) {
		for _, n := range numbers {
			out = append(out, episodeCode{season, n})
		}
		return
	}
	for _, tc := range []struct {
		eps  []episodeCode
		pack bool
		want string
	}{
		{nil, false, ""},
		{c(2, 5), false, "S02E05"},
		{c(2, 6, 5, 7), false, "S02E05-E07"},
		{c(2, 1, 3), false, "S02E01, S02E03"},
		{c(1, 1, 3, 5, 7, 8), false, "S01E01, S01E03, S01E05 and 2 more"},
		{append(c(1, 10), c(2, 1)...), false, "S01E10, S02E01"},
		{c(2, 1, 2, 3), true, "Season 2"},
		{c(0, 1, 2), true, "Specials"},
		{append(append(c(1, 1), c(2, 1)...), c(3, 1)...), true, "Seasons 1 to 3"},
		{append(c(1, 1), c(3, 1)...), true, "Seasons 1, 3"},
	} {
		if got := episodeLabel(tc.eps, tc.pack); got != tc.want {
			t.Errorf("%v pack=%v: %q, want %q", tc.eps, tc.pack, got, tc.want)
		}
	}
}

func TestQueueSaysWhichEpisodes(t *testing.T) {
	e := newEnv(t)
	e.setup()
	show, film := e.title("tv", "Show"), e.title("movie", "Film")
	season := e.insert(`INSERT INTO seasons (media_item_id, season_number) VALUES (?, 2)`, show)
	var eps []int64
	for n := 1; n <= 3; n++ {
		eps = append(eps, e.insert(`INSERT INTO episodes (media_item_id, season_id, season_number, episode_number) VALUES (?, ?, 2, ?)`, show, season, n))
	}
	ids := fmt.Sprintf("[%d,%d,%d]", eps[0], eps[1], eps[2])
	add := func(item int64, title, ids string) {
		e.insert(`INSERT INTO queue_items (media_item_id, episode_ids, release_title, added_at, updated_at) VALUES (?, ?, ?, 1, 1)`, item, ids, title)
	}
	add(show, "Show.S02.1080p.WEB-DL.x264-GRP", ids)
	add(show, "Show.S02E02.1080p.WEB-DL.x264-GRP", fmt.Sprintf("[%d]", eps[1]))
	add(film, "Film.2020.1080p.WEB-DL.x264-GRP", "[]")
	var queue []struct {
		Title string `json:"release_title"`
		Label string `json:"episode_label"`
		Speed *int64 `json:"speed"`
	}
	e.do("GET", "/api/v1/queue", nil, nil).json(t, &queue)
	got := map[string]string{}
	for _, q := range queue {
		got[strings.Split(q.Title, ".1080p")[0]] = q.Label
		if q.Speed != nil {
			t.Errorf("%s has a speed nobody reported", q.Title)
		}
	}
	if len(got) != 3 || got["Show.S02"] != "Season 2" || got["Show.S02E02"] != "S02E02" || got["Film.2020"] != "" {
		t.Errorf("labels: %v", got)
	}
}

func TestQueueBulk(t *testing.T) {
	e := newEnv(t)
	e.setup()
	cl := &remote{}
	e.app.Engine.NewClient = func(download.Config) (download.Client, error) { return cl, nil }
	client := e.insert(`INSERT INTO download_clients (name, kind) VALUES ('NZBGet', 'nzbget')`)
	add := func(n, status string) int64 {
		return e.insert(`INSERT INTO queue_items (download_client_id, client_item_id, release_title, status, added_at, updated_at) VALUES (?, ?, ?, ?, 1, 1)`, client, n, "Rel."+n, status)
	}
	a, b, done := add("1", "downloading"), add("2", "downloading"), add("3", "imported")
	const path = "/api/v1/queue/bulk"
	for _, role := range []auth.Role{auth.RoleViewer, auth.RoleRequester} {
		o := e.as(role)
		if r := o.do("POST", path, map[string]any{"ids": []int64{a}, "action": "pause"}, nil); r.code != http.StatusForbidden {
			t.Errorf("%s: %d", role, r.code)
		}
		// The side menu's counter is not for them either.
		if r := o.do("GET", "/api/v1/queue", nil, nil); r.code != http.StatusForbidden {
			t.Errorf("%s read the queue: %d", role, r.code)
		}
	}
	ed := e.as(auth.RoleEditor)
	type result struct{ Done, Skipped, Failed int }
	act := func(action string, ids ...int64) (out result) {
		t.Helper()
		r := ed.do("POST", path, map[string]any{"ids": ids, "action": action}, nil)
		if r.code != 200 {
			t.Fatalf("%s: %d %s", action, r.code, r.body)
		}
		r.json(t, &out)
		return
	}
	if got := act("pause", a, b, b, done); got != (result{2, 1, 0}) {
		t.Errorf("pause: %+v", got)
	}
	if got := act("resume", a); got != (result{1, 0, 0}) || strings.Join(cl.did, ",") != "pause 1,pause 2,resume 1" {
		t.Errorf("resume: %+v, asked %v", got, cl.did)
	}
	if got := act("import", a, done); got != (result{0, 2, 0}) {
		t.Errorf("import: %+v", got)
	}
	if got := act("retry", a, done); got != (result{0, 2, 0}) {
		t.Errorf("retry: %+v", got)
	}
	if got := act("remove", a, b, done); got != (result{3, 0, 0}) || len(cl.removed) != 2 {
		t.Errorf("remove: %+v, removed %v", got, cl.removed)
	}
	many := make([]int64, maxBulk+1)
	for i := range many {
		many[i] = int64(i + 1)
	}
	for _, bad := range []map[string]any{{"ids": []int64{}, "action": "pause"}, {"ids": []int64{-1}, "action": "pause"}, {"ids": []int64{a}, "action": "explode"}, {"ids": many, "action": "pause"}} {
		if r := ed.do("POST", path, bad, nil); r.code != http.StatusBadRequest {
			t.Errorf("%v: %d", bad["action"], r.code)
		}
	}
}

func TestHistoryFiltersAndPaging(t *testing.T) {
	e := newEnv(t)
	e.setup()
	film, other := e.title("movie", "The Matrix"), e.title("movie", "Heat")
	add := func(item any, event, title string) int64 {
		return e.insert(`INSERT INTO grab_history (media_item_id, event, release_title, created_at) VALUES (?, ?, ?, 1)`, item, event, title)
	}
	for i := range 5 {
		add(film, "grabbed", fmt.Sprintf("The.Matrix.1999.%d", i))
	}
	add(film, "imported", "The.Matrix.1999.4")
	add(other, "failed", "Heat.100%.Real_x")
	add(nil, "grabbed", "Lost.Title")
	type row struct {
		ID       int64  `json:"id"`
		Event    string `json:"event"`
		Title    string `json:"release_title"`
		CanBlock bool   `json:"can_block"`
		Blocked  bool   `json:"blocked"`
	}
	list := func(query string) (rows []row) {
		t.Helper()
		r := e.do("GET", "/api/v1/history?"+query, nil, nil)
		if r.code != 200 {
			t.Fatalf("%s: %d %s", query, r.code, r.body)
		}
		r.json(t, &rows)
		return
	}
	for query, want := range map[string]int{"": 8, "event=grabbed": 6, "q=the+matrix": 6, "q=matrix&event=imported": 1, "q=100%25": 1, "q=real_x": 1, "q=1_99": 0, "q=lost": 1, fmt.Sprintf("item=%d", other): 1, "q=nothing": 0} {
		if got := list(query); len(got) != want {
			t.Errorf("%q: %d rows, want %d", query, len(got), want)
		}
	}
	// Pages meet exactly, even when something is recorded in between.
	first := list("limit=3")
	add(film, "trashed", "New")
	second := list(fmt.Sprintf("limit=3&before=%d", first[2].ID))
	if len(second) != 3 || second[0].ID != first[2].ID-1 {
		t.Errorf("second page: %+v after %+v", second, first)
	}
	for _, bad := range []string{"event=explode", "before=x", "before=-1", "q=" + strings.Repeat("a", 201), "q=" + strings.Repeat("a+", 21)} {
		if r := e.do("GET", "/api/v1/history?"+bad, nil, nil); r.code != http.StatusBadRequest {
			t.Errorf("%.20s: %d", bad, r.code)
		}
	}
	var counts map[string]int
	e.do("GET", "/api/v1/history/events?q=matrix", nil, nil).json(t, &counts)
	if counts["grabbed"] != 5 || counts["imported"] != 1 || counts["trashed"] != 1 || len(counts) != 3 {
		t.Errorf("counts: %v", counts)
	}

	// Blocking from the history shows on every entry for that release.
	imp := list("event=imported")[0]
	if !imp.CanBlock || imp.Blocked {
		t.Fatalf("before: %+v", imp)
	}
	if list("q=lost")[0].CanBlock {
		t.Error("a release of a title that is gone can be blocked")
	}
	if r := e.as(auth.RoleViewer).do("POST", fmt.Sprintf("/api/v1/history/%d/block", imp.ID), nil, nil); r.code != http.StatusForbidden {
		t.Errorf("a viewer blocked a release: %d", r.code)
	}
	if r := e.do("POST", fmt.Sprintf("/api/v1/history/%d/block", imp.ID), nil, nil); r.code != http.StatusNoContent {
		t.Fatalf("block: %d %s", r.code, r.body)
	}
	if got := list("q=1999.4"); len(got) != 2 || !got[0].Blocked || !got[1].Blocked {
		t.Errorf("after: %+v", got)
	}
	if r := e.do("POST", "/api/v1/history/9999/block", nil, nil); r.code != http.StatusConflict {
		t.Errorf("a missing entry: %d", r.code)
	}
}

func TestBlocklistFilterAndAllow(t *testing.T) {
	e := newEnv(t)
	e.setup()
	film := e.title("movie", "The Matrix")
	var ids []int64
	for _, n := range []string{"The.Matrix.A", "The.Matrix.B", "Other.C"} {
		ids = append(ids, e.insert(`INSERT INTO blocklist (media_item_id, release_title, created_at) VALUES (?, ?, 1)`, film, n))
	}
	count := func(q string) int {
		var rows []any
		e.do("GET", "/api/v1/blocklist?q="+q, nil, nil).json(t, &rows)
		return len(rows)
	}
	if count("") != 3 || count("matrix+a") != 3 || count("matrix.a") != 1 || count("zzz") != 0 {
		t.Errorf("filter: %d %d %d %d", count(""), count("matrix+a"), count("matrix.a"), count("zzz"))
	}
	body := map[string]any{"ids": []int64{ids[0], ids[2], 999}}
	if r := e.as(auth.RoleRequester).do("POST", "/api/v1/blocklist/allow", body, nil); r.code != http.StatusForbidden {
		t.Errorf("a requester: %d", r.code)
	}
	var out struct{ Allowed int }
	e.as(auth.RoleEditor).do("POST", "/api/v1/blocklist/allow", body, nil).json(t, &out)
	if out.Allowed != 2 || count("") != 1 {
		t.Errorf("allowed %d, %d left", out.Allowed, count(""))
	}
	if r := e.do("POST", "/api/v1/blocklist/allow", map[string]any{"ids": []int64{}}, nil); r.code != http.StatusBadRequest {
		t.Errorf("nothing chosen: %d", r.code)
	}
}
