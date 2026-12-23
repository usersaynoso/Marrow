package engine

import (
	"context"
	"testing"
	"time"

	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/indexer"
)

// A film already in the library, and a release of the same quality at a little
// over half the size. A preset that says "replace with a smaller copy" has
// it fetched, by the scheduled search as well as by one asked for.
func TestSmallerCopyIsFetchedWhereThePresetAsks(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	id := r.movie()
	r.ix.results = []indexer.Result{res("The.Matrix.1999.1080p.WEB-DL.x264-SMALL", 3, 60)}

	cands, _, err := r.e.Candidates(ctx, Target{ItemID: id})
	if err != nil || len(cands) != 1 || !cands[0].Decision.Accepted {
		t.Fatalf("with nothing on disk the release should be wanted: %+v %v", cands, err)
	}
	tier := cands[0].Decision.Tier
	r.exec(`INSERT INTO media_files (media_item_id, storage_key, size_bytes, quality_tier, created_at) VALUES (?, 'Films/The Matrix (1999)/The Matrix.mkv', ?, ?, ?)`, id, int64(11)<<29, tier, db.Now())
	r.exec(`UPDATE media_items SET status = 'available', monitored = 1 WHERE id = ?`, id)
	grabs := func() string { return r.one(`SELECT COUNT(*) FROM grab_history WHERE event = 'grabbed'`) }
	searched := func() string { return r.one(`SELECT COALESCE(last_search_at, 0) FROM media_items WHERE id = ?`, id) }

	// The preset does not ask for it: nothing, asked for or scheduled.
	out, err := r.e.SearchForBetter(ctx, id)
	if err != nil || len(out.Grabbed) != 0 || grabs() != "0" {
		t.Fatalf("the toggle is off, yet: %+v %v", out, err)
	}
	r.exec(`UPDATE media_items SET last_search_at = NULL WHERE id = ?`, id)
	if err := r.e.SearchWanted(ctx, 10); err != nil || grabs() != "0" || searched() != "0" {
		t.Fatalf("the toggle is off, yet the scheduled search looked at a title that has its file: %v grabs %s searched %s", err, grabs(), searched())
	}

	r.exec(`UPDATE presets SET tie_breakers_json = json_set(tie_breakers_json, '$.smaller_replaces', json('true')) WHERE id = ?`, r.presetID("1080p - Smallest File"))
	p, err := r.e.Presets.Get(ctx, r.presetID("1080p - Smallest File"))
	if err != nil || !p.TieBreakers.SmallerReplaces {
		t.Fatalf("the preset did not keep the setting: %+v %v", p, err)
	}

	// Searched within the last week: the scheduled search leaves it alone.
	r.exec(`UPDATE media_items SET last_search_at = ? WHERE id = ?`, r.e.Now().Add(-6*24*time.Hour).Unix(), id)
	before := searched()
	if err := r.e.SearchWanted(ctx, 10); err != nil || grabs() != "0" || searched() != before {
		t.Fatalf("a title searched six days ago was searched again: %v grabs %s", err, grabs())
	}
	// A title that is not monitored is left alone too.
	r.exec(`UPDATE media_items SET last_search_at = NULL, monitored = 0 WHERE id = ?`, id)
	if err := r.e.SearchWanted(ctx, 10); err != nil || grabs() != "0" {
		t.Fatalf("an unmonitored title was shrunk: %v grabs %s", err, grabs())
	}
	// Due and monitored: the scheduled search fetches the smaller copy.
	r.exec(`UPDATE media_items SET last_search_at = ?, monitored = 1 WHERE id = ?`, r.e.Now().Add(-8*24*time.Hour).Unix(), id)
	if err := r.e.SearchWanted(ctx, 10); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the scheduled search to grab the smaller copy", func() bool { return grabs() == "1" })
	// With that download under way, another pass grabs nothing more.
	r.exec(`UPDATE media_items SET last_search_at = NULL WHERE id = ?`, id)
	if err := r.e.SearchWanted(ctx, 10); err != nil || grabs() != "1" {
		t.Fatalf("a second copy was grabbed while the first was downloading: %v grabs %s", err, grabs())
	}

	// A release that is barely smaller is left alone.
	r2 := newRig(t)
	id2 := r2.movie()
	r2.exec(`UPDATE presets SET tie_breakers_json = json_set(tie_breakers_json, '$.smaller_replaces', json('true'))`)
	r2.exec(`INSERT INTO media_files (media_item_id, storage_key, size_bytes, quality_tier, created_at) VALUES (?, 'k', ?, ?, ?)`, id2, int64(3)<<30+int64(200)<<20, tier, db.Now())
	r2.ix.results = r.ix.results
	out, err = r2.e.SearchForBetter(ctx, id2)
	if err != nil || len(out.Grabbed) != 0 {
		t.Fatalf("a copy that is only a little smaller was fetched: %+v %v", out, err)
	}
}
