package engine

import (
	"context"
	"testing"
	"time"

	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/indexer"
)

// Deleting a file with "never grab this release again" ticked bars the
// release and fetches a different one, but only for a monitored title.
func TestRejectingAFilesReleaseFetchesAnother(t *testing.T) {
	for _, monitored := range []bool{true, false} {
		r := newRig(t)
		ctx := context.Background()
		id := r.movie()
		const bad, good = "The.Matrix.1999.1080p.WEB-DL.x264-BAD", "The.Matrix.1999.1080p.WEB-DL.x264-GOOD"
		r.ix.results = []indexer.Result{res(bad, 3, 60)}
		if out, err := r.e.SearchItem(ctx, id, false); err != nil || len(out.Grabbed) != 1 {
			t.Fatalf("first grab: %+v %v", out, err)
		}
		// It is imported, then deleted.
		r.exec(`UPDATE queue_items SET status = 'imported'`)
		file := r.exec(`INSERT INTO media_files (media_item_id, storage_key, size_bytes, release_title, created_at) VALUES (?, 'a.mkv', 1, ?, ?)`, id, bad, db.Now())
		own := r.exec(`INSERT INTO media_files (media_item_id, storage_key, size_bytes, release_title, created_at) VALUES (?, 'b.mkv', 1, 'My own rip', ?)`, id, db.Now())
		r.exec(`UPDATE media_items SET monitored = ? WHERE id = ?`, monitored, id)
		if _, ok := r.e.ReleaseOfFile(ctx, own); ok {
			t.Error("a file Marrow did not download has a release to block")
		}
		rel, ok := r.e.ReleaseOfFile(ctx, file)
		if !ok || rel.Title != bad || rel.ItemID != id || rel.Monitored != monitored {
			t.Fatalf("release of the file: %+v %v", rel, ok)
		}
		r.exec(`DELETE FROM media_files`)
		_ = r.e.Library.RecomputeStatus(ctx, id)
		r.ix.results = []indexer.Result{res(bad, 3, 60), res(good, 4, 30)}
		r.e.RejectRelease(ctx, rel)
		if got := r.one(`SELECT release_title FROM blocklist`); got != bad {
			t.Fatalf("blocklist: %q", got)
		}
		latest := func() string { return r.one(`SELECT release_title FROM queue_items ORDER BY id DESC LIMIT 1`) }
		if monitored {
			waitFor(t, "another release to be grabbed", func() bool { return latest() == good })
			continue
		}
		time.Sleep(150 * time.Millisecond)
		if got := latest(); got != bad {
			t.Errorf("an unmonitored title was searched and grabbed %q", got)
		}
	}
}
