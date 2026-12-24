package api

import (
	"context"
	"testing"
)

func TestLibraryListCarriesWhatTheFiltersNeed(t *testing.T) {
	e := newEnv(t)
	e.setup()
	ctx := context.Background()
	exec := func(q string, args ...any) int64 {
		t.Helper()
		r, err := e.app.DB.ExecContext(ctx, q, args...)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := r.LastInsertId()
		return id
	}
	film := exec(`INSERT INTO media_items (media_type, tmdb_id, title, sort_title, year, status, monitored, genres_json, root_path, added_at, updated_at) VALUES ('movie', 1, 'The Film', 'film', 2020, 'available', 0, '["Drama","Crime"]', '/films', 1, 1)`)
	exec(`INSERT INTO media_items (media_type, tmdb_id, title, sort_title, year, added_at, updated_at) VALUES ('movie', 2, 'Another', 'another', 2021, 2, 1)`)
	exec(`INSERT INTO media_files (media_item_id, storage_key, size_bytes, created_at) VALUES (?, 'a.mkv', 700, 1)`, film)
	exec(`INSERT INTO media_files (media_item_id, storage_key, size_bytes, trashed_at, created_at) VALUES (?, 'b.mkv', 900, 5, 1)`, film)
	show := exec(`INSERT INTO media_items (media_type, tmdb_id, title, sort_title, year, series_status, added_at, updated_at) VALUES ('tv', 3, 'Show', 'show', 2022, 'continuing', 1, 1)`)
	for season, statuses := range map[int][]string{0: {"available", "available", "wanted"}, 1: {"available", "wanted", "wanted", "unreleased"}} {
		sid := exec(`INSERT INTO seasons (media_item_id, season_number) VALUES (?, ?)`, show, season)
		for i, st := range statuses {
			exec(`INSERT INTO episodes (media_item_id, season_id, season_number, episode_number, status) VALUES (?, ?, ?, ?, ?)`, show, sid, season, i+1, st)
		}
	}

	type row struct {
		Title     string   `json:"title"`
		Monitored bool     `json:"monitored"`
		Genres    []string `json:"genres"`
		Root      string   `json:"root_path"`
		Size      int64    `json:"size_bytes"`
		Count     int      `json:"episode_count"`
		Have      int      `json:"episode_have"`
		Missing   int      `json:"episode_missing"`
	}
	list := func(q string) []row {
		t.Helper()
		var out []row
		r := e.do("GET", "/api/v1/library"+q, nil, nil)
		if r.code != 200 {
			t.Fatalf("list %s: %d %s", q, r.code, r.body)
		}
		r.json(t, &out)
		return out
	}

	films := list("?type=movie")
	if len(films) != 2 || films[0].Title != "Another" || films[1].Title != "The Film" {
		t.Fatalf("films are not in title order: %+v", films)
	}
	if f := films[1]; f.Monitored || len(f.Genres) != 2 || f.Genres[0] != "Drama" || f.Root != "/films" || f.Size != 700 {
		t.Fatalf("film row wrong: %+v", f)
	}
	if films[0].Genres == nil || len(films[0].Genres) != 0 {
		t.Fatalf("a film with no genres should answer an empty list: %+v", films[0])
	}
	// Specials count towards nothing, and an episode still to come is not missing.
	shows := list("?type=tv")
	if len(shows) != 1 || shows[0].Count != 4 || shows[0].Have != 1 || shows[0].Missing != 2 {
		t.Fatalf("episode numbers wrong: %+v", shows)
	}
	if got := list("?type=movie&monitored=0"); len(got) != 1 || got[0].Title != "The Film" {
		t.Fatalf("unmonitored: %+v", got)
	}
}

func TestLibraryListOfOneTypeIsWhole(t *testing.T) {
	e := newEnv(t)
	e.setup()
	if _, err := e.app.DB.ExecContext(context.Background(), `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 5200)
		INSERT INTO media_items (media_type, tmdb_id, title, added_at, updated_at) SELECT 'movie', i, 'Film ' || i, 1, 1 FROM n`); err != nil {
		t.Fatal(err)
	}
	var out []struct {
		ID int64 `json:"id"`
	}
	e.do("GET", "/api/v1/library?type=movie", nil, nil).json(t, &out)
	if len(out) != 5200 {
		t.Fatalf("the list was cut to %d", len(out))
	}
}
