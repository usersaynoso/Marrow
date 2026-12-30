package engine

import (
	"context"
	"testing"
	"time"

	"github.com/usersaynoso/marrow/internal/download"
	"github.com/usersaynoso/marrow/internal/indexer"
)

// A hybrid torrent is added by its v1 hash and then listed by qBittorrent
// under its v2 one. It is the same download, not one that disappeared.
func TestHybridTorrentIsFollowedToItsOtherID(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	id := r.movie()
	r.ix.results = []indexer.Result{res("The.Matrix.1999.1080p.WEBRip.x265-SMALL", 2.2, 40)}
	completed := make(chan int64, 1)
	r.e.OnCompleted = func(_ context.Context, q int64) { completed <- q }
	out, err := r.e.SearchItem(ctx, id, false)
	if err != nil || len(out.Grabbed) != 1 {
		t.Fatalf("search: %v %+v", err, out)
	}
	v1 := r.one(`SELECT client_item_id FROM queue_items`)

	r.cl.mu.Lock()
	it := r.cl.items[v1]
	delete(r.cl.items, v1)
	it.ID, it.Aliases, it.Progress = "v2hash", []string{v1}, 0.5
	r.cl.items["v2hash"] = it
	r.cl.mu.Unlock()

	r.advance(10 * time.Minute)
	if err := r.e.PollQueue(ctx); err != nil {
		t.Fatal(err)
	}
	if s := r.one(`SELECT status FROM queue_items`); s != "downloading" {
		t.Fatalf("status %q, want downloading", s)
	}
	if got := r.one(`SELECT client_item_id FROM queue_items`); got != "v2hash" {
		t.Errorf("client ID %q, want the one the client uses", got)
	}

	r.cl.set("v2hash", func(i *download.Item) { i.State = download.StateCompleted })
	if err := r.e.PollQueue(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-completed:
	default:
		t.Error("the finished download was not handed to the importer")
	}
}
