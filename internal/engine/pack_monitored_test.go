package engine

import (
	"context"
	"testing"

	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/indexer"
)

// Two of three episodes are monitored and in the library. The unmonitored
// one has no file, which must not make a whole pack look like something new:
// it is fetched only when its copies really are smaller.
func TestPackIsJudgedOnTheMonitoredEpisodes(t *testing.T) {
	for _, c := range []struct {
		name string
		gb   float64
		want int
	}{
		{"same size per episode", 6, 0},
		{"far smaller per episode", 3, 1},
	} {
		r := newRig(t)
		ctx := context.Background()
		r.exec(`UPDATE presets SET tie_breakers_json = json_set(tie_breakers_json, '$.smaller_replaces', json('true'))`)
		id, eps := r.series(false)
		r.ix.results = []indexer.Result{res("Breaking.Bad.S01.1080p.WEB-DL.x264-PACK", c.gb, 70)}
		cands, _, err := r.e.Candidates(ctx, Target{ItemID: id})
		if err != nil || len(cands) != 1 || !cands[0].Decision.Accepted {
			t.Fatalf("%s: with nothing on disk the pack should be wanted: %+v %v", c.name, cands, err)
		}
		for _, ep := range eps[:2] {
			r.exec(`INSERT INTO media_files (media_item_id, episode_id, storage_key, size_bytes, quality_tier, created_at) VALUES (?, ?, ?, ?, ?, ?)`, id, ep, itoa(ep)+".mkv", int64(2)<<30, cands[0].Decision.Tier, db.Now())
		}
		r.exec(`UPDATE episodes SET status = 'available' WHERE id IN (?, ?)`, eps[0], eps[1])
		r.exec(`UPDATE episodes SET monitored = 0 WHERE id = ?`, eps[2])
		out, err := r.e.SearchForBetter(ctx, id)
		if err != nil || len(out.Grabbed) != c.want {
			t.Errorf("%s: grabbed %v, want %d (%v)", c.name, out.Grabbed, c.want, err)
		}
	}
}
