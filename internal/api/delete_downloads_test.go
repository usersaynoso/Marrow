package api

import (
	"context"
	"fmt"
	"testing"

	"github.com/usersaynoso/marrow/internal/download"
)

// Deleting a title takes its unfinished downloads out of the download
// client. Before, the queue rows went with the title and the downloads
// carried on with nothing waiting for them.
func TestDeletingATitleRemovesItsDownloads(t *testing.T) {
	e := newEnv(t)
	e.setup()
	ctx := context.Background()
	cl := &remote{}
	e.app.Engine.NewClient = func(download.Config) (download.Client, error) { return cl, nil }
	res, err := e.app.DB.ExecContext(ctx, `INSERT INTO download_clients (name, kind) VALUES ('qBittorrent', 'qbittorrent')`)
	if err != nil {
		t.Fatal(err)
	}
	client, _ := res.LastInsertId()
	item := func(title string, tmdb int) int64 {
		r, err := e.app.DB.ExecContext(ctx, `INSERT INTO media_items (media_type, tmdb_id, title, year, added_at, updated_at) VALUES ('movie', ?, ?, 2020, 1, 1)`, tmdb, title)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := r.LastInsertId()
		return id
	}
	queue := func(itemID int64, hash, status string) {
		if _, err := e.app.DB.ExecContext(ctx, `INSERT INTO queue_items (media_item_id, download_client_id, client_item_id, release_title, protocol, status, added_at, updated_at) VALUES (?, ?, ?, 'A.Release', 'torrent', ?, 1, 1)`, itemID, client, hash, status); err != nil {
			t.Fatal(err)
		}
	}
	one, two, three, keep := item("One", 1), item("Two", 2), item("Three", 3), item("Keep", 4)
	queue(one, "aaa", "downloading")
	queue(one, "done", "imported") // finished and in the library: not the client's to lose
	queue(two, "bbb", "queued")
	queue(three, "ccc", "failed")
	queue(keep, "zzz", "downloading")

	// One at a time.
	if r := e.do("DELETE", fmt.Sprintf("/api/v1/library/%d", one), nil, nil); r.code != 204 {
		t.Fatalf("delete: %d %s", r.code, r.body)
	}
	if got := cl.removed; len(got) != 1 || got[0] != "aaa" {
		t.Fatalf("removed from the client: %v", got)
	}
	// Several at once.
	if r := e.do("POST", "/api/v1/library/bulk", map[string]any{"ids": []int64{two, three}, "delete": true}, nil); r.code != 200 {
		t.Fatalf("bulk delete: %d %s", r.code, r.body)
	}
	if got := cl.removed; len(got) != 3 || got[1] != "bbb" || got[2] != "ccc" {
		t.Fatalf("removed from the client after the bulk delete: %v", got)
	}
	var left int
	_ = e.app.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM queue_items`).Scan(&left)
	if left != 1 {
		t.Fatalf("%d queue rows left, want the one for the title that was kept", left)
	}
}
