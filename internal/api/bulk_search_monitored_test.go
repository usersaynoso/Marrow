package api

import (
	"context"
	"testing"
	"time"
)

// "Search all" on the library, and the Wanted page's bulk search, leave
// unmonitored titles alone. Before, they searched and fetched every title
// they were given, monitored or not.
func TestBulkSearchSkipsUnmonitoredTitles(t *testing.T) {
	e := newEnv(t)
	e.setup()
	ctx := context.Background()
	item := func(title string, tmdb int, monitored bool) int64 {
		r, err := e.app.DB.ExecContext(ctx, `INSERT INTO media_items (media_type, tmdb_id, title, year, status, monitored, added_at, updated_at) VALUES ('movie', ?, ?, 2020, 'wanted', ?, 1, 1)`, tmdb, title, monitored)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := r.LastInsertId()
		return id
	}
	searched := func(id int64) bool {
		var n int
		_ = e.app.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM media_items WHERE id = ? AND last_search_at IS NOT NULL`, id).Scan(&n)
		return n == 1
	}
	wait := func(id int64) {
		t.Helper()
		for range 100 {
			if searched(id) {
				return
			}
			time.Sleep(30 * time.Millisecond)
		}
		t.Fatalf("title %d was never searched", id)
	}

	// The unmonitored titles come first, so they would be reached first.
	off1, on1 := item("Off One", 1, false), item("On One", 2, true)
	if r := e.do("POST", "/api/v1/library/bulk", map[string]any{"ids": []int64{off1, on1}, "search": true}, nil); r.code != 200 {
		t.Fatalf("bulk search: %d %s", r.code, r.body)
	}
	wait(on1)
	if searched(off1) {
		t.Fatal("the library's bulk search searched an unmonitored title")
	}

	off2, on2 := item("Off Two", 3, false), item("On Two", 4, true)
	if r := e.do("POST", "/api/v1/wanted/search", map[string]any{"item_ids": []int64{off2, on2}}, nil); r.code != 202 {
		t.Fatalf("wanted search: %d %s", r.code, r.body)
	}
	wait(on2)
	if searched(off2) {
		t.Fatal("the Wanted page's bulk search searched an unmonitored title")
	}
}
