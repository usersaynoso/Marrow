package engine

import (
	"context"
	"testing"

	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/indexer"
)

// A film already in the library, and a release of the same quality at a little
// over half the size. Only a search asked for by hand on a preset that says
// "replace with a smaller copy" fetches it.
func TestSmallerCopyIsOnlyFetchedByHand(t *testing.T) {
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
	grabs := func() string { return r.one(`SELECT COUNT(*) FROM grab_history WHERE event = 'grabbed'`) }

	// The preset does not ask for it: nothing, even by hand.
	out, err := r.e.SearchForBetter(ctx, id)
	if err != nil || len(out.Grabbed) != 0 || grabs() != "0" {
		t.Fatalf("the toggle is off, yet: %+v %v", out, err)
	}

	r.exec(`UPDATE presets SET tie_breakers_json = json_set(tie_breakers_json, '$.smaller_replaces', json('true')) WHERE id = ?`, r.presetID("1080p - Smallest File"))
	p, err := r.e.Presets.Get(ctx, r.presetID("1080p - Smallest File"))
	if err != nil || !p.TieBreakers.SmallerReplaces {
		t.Fatalf("the preset did not keep the setting: %+v %v", p, err)
	}

	// A search of many titles at once (the Wanted page) is not "by hand".
	out, err = r.e.SearchItem(ctx, id, true)
	if err != nil || len(out.Grabbed) != 0 || grabs() != "0" {
		t.Fatalf("a bulk upgrade search fetched a smaller copy: %+v %v", out, err)
	}
	// The interactive list shows it as wanted.
	cands, _, err = r.e.Candidates(ctx, Target{ItemID: id})
	if err != nil || len(cands) != 1 || !cands[0].Decision.Accepted {
		t.Fatalf("the hand-picked list should offer the smaller copy: %+v %v", cands, err)
	}
	// And "Search for an upgrade" on the title fetches it.
	out, err = r.e.SearchForBetter(ctx, id)
	if err != nil || len(out.Grabbed) != 1 {
		t.Fatalf("the smaller copy was not fetched: %+v %v", out, err)
	}
	waitFor(t, "the grab to be written down", func() bool { return grabs() == "1" })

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
