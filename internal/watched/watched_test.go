package watched

import (
	"context"
	"errors"
	"testing"

	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/events"
)

type env struct {
	*testing.T
	ctx context.Context
	db  *db.DB
	svc *Service
	ev  <-chan events.Event
}

// newEnv has two people, a film (item 1, file 1) and a series (item 2) with
// episodes 1 to 3 of season 1. Episodes 1 and 2 share file "double"; episode
// 3 has no file.
func newEnv(t *testing.T) *env {
	t.Helper()
	d, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	e := &env{T: t, ctx: context.Background(), db: d}
	e.exec(`INSERT INTO users (id, username, created_at, updated_at) VALUES (1, 'ann', 1, 1), (2, 'bob', 1, 1)`)
	e.exec(`INSERT INTO media_items (id, media_type, title, added_at, updated_at) VALUES (1, 'movie', 'Film', 1, 1), (2, 'tv', 'Show', 1, 1)`)
	e.exec(`INSERT INTO seasons (id, media_item_id, season_number) VALUES (1, 2, 1)`)
	e.exec(`INSERT INTO episodes (id, media_item_id, season_id, season_number, episode_number, title) VALUES (1, 2, 1, 1, 1, 'One'), (2, 2, 1, 1, 2, 'Two'), (3, 2, 1, 1, 3, 'Three')`)
	e.exec(`INSERT INTO media_files (id, media_item_id, episode_id, storage_key, created_at) VALUES (1, 1, NULL, 'film', 1), (2, 2, 1, 'double', 1), (3, 2, 2, 'double', 1)`)
	hub := events.NewHub()
	ch, cancel := hub.Subscribe(64)
	t.Cleanup(cancel)
	e.svc, e.ev = &Service{DB: d, Hub: hub}, ch
	return e
}

func (e *env) exec(q string, args ...any) {
	e.Helper()
	if _, err := e.db.ExecContext(e.ctx, q, args...); err != nil {
		e.Fatal(err)
	}
}

func (e *env) save(user, file int64, at, duration float64, ended bool) {
	e.Helper()
	if err := e.svc.SavePosition(e.ctx, user, file, at, duration, ended); err != nil {
		e.Fatal(err)
	}
}

func (e *env) at(user, item int64) []Position {
	e.Helper()
	p, err := e.svc.Positions(e.ctx, user, item)
	if err != nil {
		e.Fatal(err)
	}
	return p
}

func (e *env) marks(user, item int64) []Mark {
	e.Helper()
	m, err := e.svc.List(e.ctx, user, item)
	if err != nil {
		e.Fatal(err)
	}
	return m
}

func (e *env) events() (n int) {
	for {
		select {
		case <-e.ev:
			n++
		default:
			return n
		}
	}
}

func (e *env) going(user int64) []PartWay {
	e.Helper()
	l, err := e.svc.Continue(e.ctx, user, 10)
	if err != nil {
		e.Fatal(err)
	}
	return l
}

func TestPositionsAndFinishing(t *testing.T) {
	e := newEnv(t)
	e.save(1, 1, 30, 6000, false)
	if len(e.at(1, 1)) != 0 {
		t.Error("half a minute in was worth keeping")
	}
	e.save(1, 1, 2472, 6000, false)
	if p := e.at(1, 1); len(p) != 1 || p[0].Seconds != 2472 || p[0].Duration != 6000 || p[0].FileID != 1 {
		t.Fatalf("position: %+v", p)
	}
	if len(e.at(2, 1)) != 0 || len(e.going(2)) != 0 {
		t.Error("another person sees the position")
	}
	if len(e.marks(1, 1)) != 0 || e.events() != 0 {
		t.Error("being part-way changed the watched state")
	}
	// A better copy replaces the file: the place is kept, for the new file.
	e.exec(`DELETE FROM media_files WHERE id = 1`)
	if len(e.going(1)) != 0 {
		t.Error("offered to carry on with no file")
	}
	e.exec(`INSERT INTO media_files (id, media_item_id, storage_key, created_at) VALUES (9, 1, 'better', 1)`)
	if l := e.going(1); len(l) != 1 || l[0].FileID != 9 || l[0].Position != 2472 || l[0].EpisodeID != nil {
		t.Fatalf("after an upgrade: %+v", l)
	}
	// Into the credits: watched, and the place is gone.
	e.save(1, 9, 5700, 6000, false)
	m := e.marks(1, 1)
	if len(e.at(1, 1)) != 0 || len(m) != 1 || !m[0].Watched || m[0].Source != SourceMarrow || m[0].WatchedAt == 0 || e.events() != 1 {
		t.Fatalf("finished: %+v", m)
	}
	e.save(1, 9, 5900, 6000, false)
	if e.events() != 0 {
		t.Error("sitting through the credits counted as another viewing")
	}
	// Watching again: still watched while part-way, and dated anew at the end.
	e.exec(`UPDATE watched SET watched_at = 100, updated_at = 100`)
	e.save(1, 9, 3000, 6000, false)
	if m := e.marks(1, 1); !m[0].Watched || len(e.going(1)) != 1 {
		t.Error("watching again lost the mark, or the place")
	}
	e.save(1, 9, 6000, 6000, true)
	if m := e.marks(1, 1); m[0].WatchedAt == 100 {
		t.Error("a second viewing kept the old date")
	}
	// Deleting the file does not lose the mark.
	e.exec(`DELETE FROM media_files WHERE id = 9`)
	if m := e.marks(1, 1); len(m) != 1 || !m[0].Watched {
		t.Error("deleting the file lost the mark")
	}
	if err := e.svc.SavePosition(e.ctx, 1, 9, 100, 200, false); !errors.Is(err, ErrNotFound) {
		t.Errorf("saving for a deleted file: %v", err)
	}
}

func TestSeriesAndContinue(t *testing.T) {
	e := newEnv(t)
	// One file, two episodes: both are begun, both are finished.
	e.save(1, 2, 600, 3000, false)
	if len(e.at(1, 2)) != 2 || len(e.going(1)) != 1 {
		t.Fatalf("a file with two episodes: %+v %+v", e.at(1, 2), e.going(1))
	}
	e.save(1, 2, 0, 0, true)
	if m := e.marks(1, 2); len(m) != 2 || !m[0].Watched || !m[1].Watched || len(e.going(1)) != 0 {
		t.Fatalf("finished: %+v", m)
	}
	// An episode left behind by watching a later one is no longer offered.
	e.save(2, 2, 600, 3000, false)
	e.exec(`UPDATE play_positions SET updated_at = 50`)
	if len(e.going(2)) != 1 {
		t.Fatal("not offered")
	}
	if n, err := e.svc.MarkWatched(e.ctx, 2, []Ref{{2, 3}}, 0, SourceMarrow); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	if len(e.going(2)) != 0 {
		t.Error("an episode before one already watched is still offered")
	}
	if err := e.svc.Forget(e.ctx, 2, 2); err != nil || len(e.at(2, 2)) != 0 || len(e.marks(2, 2)) != 1 {
		t.Error("forgetting should drop places and keep marks", err)
	}
}

func TestMarksByHand(t *testing.T) {
	e := newEnv(t)
	// No file is needed.
	n, err := e.svc.MarkWatched(e.ctx, 1, []Ref{{2, 1}, {2, 3}}, 500, SourceMarrow)
	if n != 2 || err != nil || e.events() != 1 {
		t.Fatal(n, err)
	}
	if n, _ = e.svc.MarkWatched(e.ctx, 1, []Ref{{2, 1}}, 900, SourceMarrow); n != 0 || e.marks(1, 2)[0].WatchedAt != 500 {
		t.Error("marking twice changed something")
	}
	for _, bad := range []Ref{{2, 0}, {1, 1}, {99, 0}, {2, 99}} {
		if n, err := e.svc.MarkWatched(e.ctx, 1, []Ref{{2, 2}, bad}, 0, SourceMarrow); n != 0 || !errors.Is(err, ErrNotFound) {
			t.Errorf("%+v: %d %v", bad, n, err)
		}
	}
	if len(e.marks(1, 2)) != 2 {
		t.Error("a refused request was half applied")
	}
	e.exec(`UPDATE watched SET updated_at = 1000`)
	if n, _ := e.svc.MarkUnwatched(e.ctx, 1, []Ref{{2, 1}, {2, 2}}, SourceMarrow); n != 1 {
		t.Errorf("unmarked %d", n)
	}
	// The change can be told from never having been watched.
	ch, _ := e.svc.ListChangedSince(e.ctx, 1, 1001)
	if len(ch) != 1 || ch[0].Watched || ch[0].EpisodeID != 1 || ch[0].WatchedAt != 500 {
		t.Errorf("changes: %+v", ch)
	}
	if ch, _ := e.svc.ListChangedSince(e.ctx, 2, 0); len(ch) != 0 {
		t.Error("another person's changes are listed")
	}
	// People and titles take their records with them.
	e.save(1, 1, 600, 6000, false)
	e.exec(`DELETE FROM users WHERE id = 1`)
	var left int
	_ = e.db.QueryRow(`SELECT (SELECT COUNT(*) FROM watched) + (SELECT COUNT(*) FROM play_positions)`).Scan(&left)
	if left != 0 {
		t.Errorf("%d rows outlived their owner", left)
	}
}

func TestSetFromRemote(t *testing.T) {
	e := newEnv(t)
	set := func(watched bool, at int64) int {
		t.Helper()
		n, err := e.svc.SetFromRemote(e.ctx, 1, "trakt", []RemoteMark{{Ref{1, 0}, watched, at}, {Ref{77, 0}, true, at}})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if set(false, 100) != 0 || len(e.marks(1, 1)) != 0 {
		t.Error("unmarking what was never marked left a row")
	}
	if set(true, 100) != 1 {
		t.Fatal("not applied")
	}
	if m := e.marks(1, 1)[0]; !m.Watched || m.WatchedAt != 100 || m.Source != "trakt" {
		t.Errorf("mark: %+v", m)
	}
	if set(true, 100) != 0 || e.events() != 1 {
		t.Error("the same mark again counted as a change")
	}
	// Unmarked here since: the older remote mark does not bring it back.
	if _, err := e.svc.MarkUnwatched(e.ctx, 1, []Ref{{1, 0}}, SourceMarrow); err != nil {
		t.Fatal(err)
	}
	if set(true, 100) != 0 || e.marks(1, 1)[0].Watched {
		t.Error("an old remote mark undid a newer change here")
	}
	later := db.Now() + 100
	if set(true, later) != 1 || !e.marks(1, 1)[0].Watched {
		t.Error("a newer viewing elsewhere was ignored")
	}
	if set(false, later-50) != 0 {
		t.Error("an older remote unmark won")
	}
	if set(false, later+50) != 1 || e.marks(1, 1)[0].Watched {
		t.Error("a newer remote unmark was ignored")
	}
}

func TestMarkingAgainAfterUnmarking(t *testing.T) {
	e := newEnv(t)
	film := []Ref{{ItemID: 1}}
	mark := func(at int64) int64 {
		t.Helper()
		if _, err := e.svc.MarkWatched(e.ctx, 1, film, at, SourceMarrow); err != nil {
			t.Fatal(err)
		}
		return e.marks(1, 1)[0].WatchedAt
	}
	unmark := func() {
		t.Helper()
		if _, err := e.svc.MarkUnwatched(e.ctx, 1, film, SourceMarrow); err != nil {
			t.Fatal(err)
		}
	}
	mark(1000)
	unmark()
	if at := mark(0); at != 1000 {
		t.Errorf("a change of mind is dated %d", at)
	}
	unmark()
	e.exec(`UPDATE watched SET updated_at = updated_at - 600`)
	if at := mark(0); at < db.Now()-5 {
		t.Errorf("marked again later, and dated %d", at)
	}
	unmark()
	if at := mark(2000); at != 2000 {
		t.Errorf("a date that was given became %d", at)
	}

	e.exec(`UPDATE watched SET source = 'trakt', updated_at = 5`)
	if n, err := e.svc.Reassert(e.ctx, 1, []Ref{{ItemID: 1}, {ItemID: 2, EpisodeID: 1}}); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if m := e.marks(1, 1)[0]; m.Source != SourceMarrow || m.WatchedAt != 2000 || m.UpdatedAt < db.Now()-5 {
		t.Errorf("%+v", m)
	}
}
