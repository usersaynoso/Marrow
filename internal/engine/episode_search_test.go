package engine

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/usersaynoso/marrow/internal/indexer"
)

func TestSearchEpisodeTakesOnlyThatEpisode(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	id, eps := r.series(true) // packs first, which one episode ignores
	r.exec(`UPDATE episodes SET monitored = 0 WHERE id = ?`, eps[1])
	r.ix.results = []indexer.Result{
		res("Breaking.Bad.S01.1080p.WEB-DL.x264-PACK", 6, 70),
		res("Breaking.Bad.S01E01.1080p.WEB-DL.x264-ONE", 1.5, 70),
		res("Breaking.Bad.S01E02.1080p.WEB-DL.x264-TWO", 1.5, 70),
	}
	out, err := r.e.SearchEpisode(ctx, id, eps[1], false)
	if err != nil || len(out.Grabbed) != 1 || !strings.Contains(out.Grabbed[0], "S01E02") {
		t.Fatalf("%v %+v", err, out)
	}
	if len(r.ix.queries) != 1 || r.ix.queries[0].Episode == nil || *r.ix.queries[0].Episode != 2 {
		t.Fatalf("queries: %+v", r.ix.queries)
	}
	if got := r.one(`SELECT COUNT(*) FROM episodes WHERE last_search_at IS NOT NULL`); got != "1" {
		t.Errorf("%s episodes marked as searched", got)
	}
	if out, err := r.e.SearchEpisode(ctx, id, eps[1], false); err != nil || out.Note != "already downloading" {
		t.Errorf("a second search: %v %+v", err, out)
	}

	// Only a pack on offer: nothing is grabbed, and the reason is given.
	r.ix.results = r.ix.results[:1]
	if out, err := r.e.SearchEpisode(ctx, id, eps[2], false); err != nil || len(out.Grabbed) != 0 || out.Note == "" {
		t.Errorf("pack only: %v %+v", err, out)
	}
	r.exec(`INSERT INTO media_files (media_item_id, episode_id, storage_key, quality_tier, size_bytes, created_at) VALUES (?, ?, 'x', 1, 1, 1)`, id, eps[0])
	if out, err := r.e.SearchEpisode(ctx, id, eps[0], false); err != nil || out.Note != "already in the library" {
		t.Errorf("held episode: %v %+v", err, out)
	}
	r.exec(`UPDATE episodes SET status = 'unreleased' WHERE id = ?`, eps[2])
	if out, err := r.e.SearchEpisode(ctx, id, eps[2], false); err != nil || out.Note != "not released yet" {
		t.Errorf("unreleased: %v %+v", err, out)
	}
	if _, err := r.e.SearchEpisode(ctx, id, 9999, false); !errors.Is(err, ErrNoEpisode) {
		t.Errorf("a missing episode: %v", err)
	}
}
