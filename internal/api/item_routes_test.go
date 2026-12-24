package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/usersaynoso/marrow/internal/auth"
	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/engine"
)

// addItem puts a bare title in the database.
func (e *testEnv) addItem(mediaType, title string, tmdb int) int64 {
	e.t.Helper()
	r, err := e.app.DB.ExecContext(context.Background(), `INSERT INTO media_items (media_type, tmdb_id, title, sort_title, year, status, added_at, updated_at) VALUES (?, ?, ?, lower(?), 2020, 'wanted', 1, 1)`, mediaType, tmdb, title, title)
	if err != nil {
		e.t.Fatal(err)
	}
	id, _ := r.LastInsertId()
	return id
}

func TestItemDownloads(t *testing.T) {
	e := newEnv(t)
	e.setup()
	show, other := e.addItem("tv", "A Show", 1), e.addItem("tv", "Another", 2)
	queue := func(item int64, title, status string, paused bool, reason, fault string, added int) {
		t.Helper()
		if _, err := e.app.DB.Exec(`INSERT INTO queue_items (media_item_id, episode_ids, client_item_id, release_title, status, paused, progress, quarantine_reason, error, added_at, updated_at) VALUES (?, '[4,5]', 'secrethash', ?, ?, ?, 0.25, ?, ?, ?, 1)`, item, title, status, paused, reason, fault, added); err != nil {
			t.Fatal(err)
		}
	}
	queue(show, "Show.One", "queued", true, "", "", 1)
	queue(show, "Show.Two", "downloading", false, "", "", 2)
	queue(show, "Show.Stuck", "quarantined", false, "cannot see /srv/private", "", 3)
	queue(show, "Show.Done", "imported", false, "", "", 4)
	queue(show, "Show.Bad", "failed", false, "", "broken", 5)
	if _, err := e.app.DB.Exec(`INSERT INTO queue_items (media_item_id, release_title, status, error, added_at, updated_at) VALUES (?, 'Show.JustFailed', 'failed', 'gone from /srv/private', 0, ?), (?, 'Show.FailedNow', 'failed', '', 0, ?)`, show, db.Now()-23*3600, show, db.Now()); err != nil {
		t.Fatal(err)
	}
	queue(other, "Another.One", "downloading", false, "", "", 6)

	type row struct {
		ID       int64   `json:"id"`
		Title    string  `json:"release_title"`
		Status   string  `json:"status"`
		Paused   bool    `json:"paused"`
		Progress float64 `json:"progress"`
		Episodes []int64 `json:"episode_ids"`
		Reason   string  `json:"reason"`
	}
	path := fmt.Sprintf("/api/v1/library/%d/downloads", show)
	get := func(e *testEnv) []row {
		t.Helper()
		r := e.do("GET", path, nil, nil)
		if r.code != 200 {
			t.Fatalf("downloads: %d %s", r.code, r.body)
		}
		var rows []row
		r.json(t, &rows)
		return rows
	}
	// Only this title's, the stuck one first, and the last day's failures at the end, newest first.
	rows := get(e)
	if len(rows) != 5 || rows[3].Title != "Show.FailedNow" || rows[4].Title != "Show.JustFailed" || rows[4].Reason != "gone from /srv/private" || rows[0].Title != "Show.Stuck" || rows[1].Title != "Show.One" || rows[2].Title != "Show.Two" {
		t.Fatalf("downloads: %+v", rows)
	}
	if rows[0].Reason != "cannot see /srv/private" || !rows[1].Paused || rows[2].Paused || rows[2].Progress != 0.25 || len(rows[2].Episodes) != 2 {
		t.Fatalf("downloads: %+v", rows)
	}

	// A viewer sees how far along it is, but not where files are on the server.
	viewer := e.as(auth.RoleViewer)
	if r := viewer.do("GET", "/api/v1/queue", nil, nil); r.code != http.StatusForbidden {
		t.Fatalf("a viewer read the whole queue: %d", r.code)
	}
	if rows := get(viewer); len(rows) != 5 || rows[0].Status != "quarantined" || rows[0].Reason != "" || rows[4].Reason != "" {
		t.Fatalf("viewer's downloads: %+v", rows)
	}
	if r := viewer.do("GET", path, nil, nil); strings.Contains(string(r.body), "secrethash") {
		t.Fatal("the client's own id was sent to a viewer")
	}

	quiet := e.addItem("movie", "Quiet", 3)
	if r := e.do("GET", fmt.Sprintf("/api/v1/library/%d/downloads", quiet), nil, nil); r.code != 200 || strings.TrimSpace(string(r.body)) != "[]" {
		t.Fatalf("nothing downloading: %d %s", r.code, r.body)
	}
	if r := e.do("GET", "/api/v1/library/9999/downloads", nil, nil); r.code != http.StatusNotFound {
		t.Fatalf("a missing title: %d", r.code)
	}
}

func TestItemNeighbours(t *testing.T) {
	e := newEnv(t)
	e.setup()
	c, a, show, b1, b2 := e.addItem("movie", "C", 1), e.addItem("movie", "A", 2), e.addItem("tv", "Ab", 1), e.addItem("movie", "B", 3), e.addItem("movie", "B", 4)
	type side struct {
		ID    int64  `json:"id"`
		Title string `json:"title"`
	}
	check := func(id, prev, next int64) {
		t.Helper()
		var got struct{ Previous, Next *side }
		r := e.do("GET", fmt.Sprintf("/api/v1/library/%d/neighbours", id), nil, nil)
		if r.code != 200 {
			t.Fatalf("neighbours: %d %s", r.code, r.body)
		}
		r.json(t, &got)
		of := func(s *side) int64 {
			if s == nil {
				return 0
			}
			return s.ID
		}
		if of(got.Previous) != prev || of(got.Next) != next {
			t.Errorf("neighbours of %d: %s, want %d and %d", id, r.body, prev, next)
		}
	}
	// Two films of the same name are both reached, and series are not mixed in.
	check(a, 0, b1)
	check(b1, a, b2)
	check(b2, b1, c)
	check(c, b2, 0)
	check(show, 0, 0)
	if r := e.do("GET", "/api/v1/library/9999/neighbours", nil, nil); r.code != http.StatusNotFound {
		t.Fatalf("a missing title: %d", r.code)
	}
}

// The button on a series page promises a search for its monitored, aired,
// missing episodes. That holds when the series itself is not monitored.
func TestSearchByHandIgnoresTheSeriesSwitch(t *testing.T) {
	e := newEnv(t)
	e.setup()
	ctx := context.Background()
	show := e.addItem("tv", "Off", 1)
	if _, err := e.app.DB.Exec(`UPDATE media_items SET monitored = 0 WHERE id = ?`, show); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.DB.Exec(`INSERT INTO seasons (id, media_item_id, season_number) VALUES (1, ?, 1)`, show); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.DB.Exec(`INSERT INTO episodes (media_item_id, season_id, season_number, episode_number, air_date, monitored, status) VALUES (?, 1, 1, 1, '2020-01-01', 1, 'wanted'), (?, 1, 1, 2, '2020-01-02', 0, 'wanted')`, show, show); err != nil {
		t.Fatal(err)
	}
	// It gets as far as asking the indexers, of which there are none.
	if _, err := e.app.Engine.SearchItem(ctx, show, false); !errors.Is(err, engine.ErrNoIndexers) {
		t.Fatalf("the monitored episode was not searched for: %v", err)
	}
	if _, err := e.app.DB.Exec(`UPDATE episodes SET monitored = 0`); err != nil {
		t.Fatal(err)
	}
	if out, err := e.app.Engine.SearchItem(ctx, show, false); err != nil || out.Searched != 0 {
		t.Fatalf("an unmonitored episode was searched for: %+v %v", out, err)
	}
}
