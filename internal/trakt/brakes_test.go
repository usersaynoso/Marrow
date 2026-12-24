package trakt

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"testing"

	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/events"
	"github.com/usersaynoso/marrow/internal/secrets"
	"github.com/usersaynoso/marrow/internal/settings"
	"github.com/usersaynoso/marrow/internal/watched"
)

// films adds n films to the library, watched on Trakt, as items 1000 and on
// (TMDB 5000 and on).
func (e *env) films(n int) (refs []watched.Ref) {
	e.Helper()
	for i := range n {
		e.exec(`INSERT INTO media_items (id, media_type, title, tmdb_id, added_at, updated_at) VALUES (?, 'movie', ?, ?, 1, 1)`, 1000+i, "Title "+string(rune('A'+i%26)), 5000+i)
		refs = append(refs, watched.Ref{ItemID: int64(1000 + i)})
		e.trakt.films[int64(5000+i)] = []int64{db.Now() - 9000}
	}
	return refs
}

// series adds n series of two episodes, watched on Trakt.
func (e *env) series(n int) (refs []watched.Ref) {
	e.Helper()
	for i := range n {
		id := int64(2000 + i)
		e.exec(`INSERT INTO media_items (id, media_type, title, tvdb_id, added_at, updated_at) VALUES (?, 'tv', 'Series', ?, 1, 1)`, id, id)
		e.exec(`INSERT INTO seasons (id, media_item_id, season_number) VALUES (?, ?, 1)`, id, id)
		e.trakt.shows[id] = map[[2]int][]int64{}
		for n := range 2 {
			ep := id*10 + int64(n)
			e.exec(`INSERT INTO episodes (id, media_item_id, season_id, season_number, episode_number, title) VALUES (?, ?, ?, 1, ?, '')`, ep, id, id, n+1)
			refs = append(refs, watched.Ref{ItemID: id, EpisodeID: ep})
			e.trakt.shows[id][[2]int{1, n + 1}] = []int64{db.Now() - 9000}
		}
	}
	return refs
}

func (e *env) marked(refs []watched.Ref) (n int) {
	e.Helper()
	for _, r := range refs {
		if e.here(1, r) {
			n++
		}
	}
	return n
}

func (e *env) restart() {
	e.Helper()
	old := e.svc
	old.Close()
	hub := events.NewHub()
	e.svc = New(e.db, secrets.NewWithKey(make([]byte, 32)), settings.New(e.db), &watched.Service{DB: e.db, Hub: hub}, hub, slog.New(slog.NewTextHandler(io.Discard, nil)))
	e.svc.BuiltIn, e.svc.Client = old.BuiltIn, old.Client
	e.Cleanup(e.svc.Close)
}

func (e *env) review(side string) int {
	e.Helper()
	for _, r := range e.status(1).Reviews {
		if r.Side == side {
			if len(r.Titles) == 0 || len(r.Titles) > sampleTitles {
				e.Errorf("titles: %v", r.Titles)
			}
			return r.Count
		}
	}
	return 0
}

func (e *env) decide(side string, goAhead bool) {
	e.Helper()
	if err := e.svc.Decide(e.ctx, 1, side, goAhead); err != nil {
		e.Fatal(err)
	}
}

// massGone has 30 films watched on both sides, and then none of them on Trakt.
func massGone(t *testing.T) (*env, []watched.Ref) {
	e := newEnv(t)
	refs := e.films(30)
	e.connect(1)
	e.sync()
	if n := e.marked(refs); n != 30 {
		t.Fatalf("%d marked", n)
	}
	e.later(1000)
	e.trakt.with(func() {
		for i := range 30 {
			delete(e.trakt.films, int64(5000+i))
		}
		e.trakt.films[101] = []int64{db.Now()}
		e.trakt.films[999] = []int64{db.Now()}
	})
	e.mark(ep1, 0)
	e.sync()
	if n := e.marked(refs); n != 30 || e.review("here") != 30 {
		t.Fatalf("%d still marked, %d asked about", n, e.review("here"))
	}
	// The rest went both ways all the same.
	e.want(film, true, 1)
	e.want(ep1, true, 1)
	return e, refs
}

func TestManyGoneFromTraktIsAskedAbout(t *testing.T) {
	e, refs := massGone(t)
	e.restart()
	e.sync()
	if e.marked(refs) != 30 || e.review("here") != 30 {
		t.Fatal("the question did not outlast a restart")
	}
	// Other changes go on, one more film gone from Trakt among them.
	e.later(1000)
	e.trakt.with(func() { delete(e.trakt.films, 101) })
	e.mark(film2, 0)
	e.sync()
	e.want(film, false, 0)
	e.want(film2, true, 1)
	if e.review("here") != 30 {
		t.Errorf("now %d asked about", e.review("here"))
	}
	e.decide("here", true)
	e.sync()
	if e.marked(refs) != 0 || e.review("here") != 0 {
		t.Errorf("%d still marked", e.marked(refs))
	}
	if err := e.svc.Decide(e.ctx, 1, "here", true); !errors.Is(err, ErrNoReview) {
		t.Errorf("answered twice: %v", err)
	}
	if e.trakt.count("POST /sync/history/remove") != 0 {
		t.Error("something was taken off Trakt")
	}
}

func TestKeepingWhatTraktLost(t *testing.T) {
	e, refs := massGone(t)
	e.decide("here", false)
	for range 3 {
		e.sync()
		e.later(1000)
		e.trakt.with(func() {})
	}
	if e.marked(refs) != 30 || e.review("here") != 0 {
		t.Errorf("%d marked, %d asked about", e.marked(refs), e.review("here"))
	}
	for i := range 30 {
		if n := len(e.trakt.films[int64(5000+i)]); n != 1 {
			t.Fatalf("film %d has %d plays on Trakt", i, n)
		}
	}
}

func TestComingBackOnTraktAnswersTheQuestion(t *testing.T) {
	e, refs := massGone(t)
	e.trakt.with(func() {
		for i := range 30 {
			e.trakt.films[int64(5000+i)] = []int64{db.Now() - 10000}
		}
	})
	e.sync()
	if e.marked(refs) != 30 || e.review("here") != 0 {
		t.Errorf("%d marked, %d asked about", e.marked(refs), e.review("here"))
	}
}

// massUnmarked has 30 films on both sides, and then all unmarked here.
func massUnmarked(t *testing.T) (*env, []watched.Ref) {
	e := newEnv(t)
	refs := e.films(30)
	e.connect(1)
	e.sync()
	e.later(1000)
	if _, err := e.svc.Watched.MarkUnwatched(e.ctx, 1, refs, watched.SourceMarrow); err != nil {
		t.Fatal(err)
	}
	e.mark(film, 0)
	if err := e.svc.Push(e.ctx, 1); err != nil {
		t.Fatal(err)
	}
	if n := e.trakt.count("POST /sync/history/remove"); n != 0 || e.review("there") != 30 {
		t.Fatalf("%d removals sent, %d asked about", n, e.review("there"))
	}
	e.want(film, true, 1)
	return e, refs
}

func TestManyUnmarkedHereIsAskedAbout(t *testing.T) {
	e, refs := massUnmarked(t)
	e.restart()
	e.later(1000)
	e.unmark(film) // one on its own is not held up
	e.sync()
	e.want(film, false, 0)
	if e.review("there") != 30 || len(e.trakt.films) != 30 || e.marked(refs) != 0 {
		t.Fatalf("%d asked about, %d left on Trakt", e.review("there"), len(e.trakt.films))
	}
	// Changing one's mind about one takes it out of the question.
	e.mark(refs[0], 0)
	if e.review("there") != 29 {
		t.Errorf("%d asked about", e.review("there"))
	}
	e.decide("there", true)
	e.restart() // agreed to, but not sent yet
	e.sync()
	if len(e.trakt.films) != 1 || e.review("there") != 0 || e.marked(refs) != 1 {
		t.Errorf("%d left on Trakt, %d asked about, %d marked", len(e.trakt.films), e.review("there"), e.marked(refs))
	}
}

func TestLeavingThemOnTrakt(t *testing.T) {
	e, refs := massUnmarked(t)
	e.decide("there", false)
	for range 3 {
		e.sync()
		e.later(1000)
		e.trakt.with(func() {})
	}
	if e.review("there") != 0 || e.marked(refs) != 0 || len(e.trakt.films) != 31 || e.trakt.count("POST /sync/history/remove") != 0 {
		t.Errorf("%d asked about, %d marked, %d on Trakt", e.review("there"), e.marked(refs), len(e.trakt.films))
	}
}

func TestAMassChangeDoesNotSlipThroughALittleAtATime(t *testing.T) {
	e := newEnv(t)
	e.trakt.perPage = 250
	refs := e.series(maxChecks*2 + 5)
	keep := e.films(400) // so that what is checked in one sync is under the limit
	e.connect(1)
	e.sync()
	if e.marked(refs) != 90 {
		t.Fatalf("%d marked", e.marked(refs))
	}
	e.later(1000)
	e.trakt.with(func() { clear(e.trakt.shows) })
	for i, want := range []int{40, 80, 90, 90} {
		n := e.trakt.count("GET /sync/history/shows/")
		e.sync()
		if e.marked(refs) != 90 || e.review("here") != want {
			t.Errorf("sync %d: %d marked, %d asked about, want %d", i, e.marked(refs), e.review("here"), want)
		}
		if n = e.trakt.count("GET /sync/history/shows/") - n; n > maxChecks {
			t.Errorf("%d histories read", n)
		}
	}
	e.decide("here", true)
	if e.marked(refs) != 0 || e.marked(keep) != 400 {
		t.Error("not what was asked about")
	}
}

func TestFewAreNotAskedAbout(t *testing.T) {
	for _, c := range []struct {
		n, total int
		want     bool
	}{{20, 20, false}, {21, 21, true}, {21, 209, true}, {21, 210, false}, {500, 10000, false}} {
		if many(c.n, c.total) != c.want {
			t.Errorf("%+v", c)
		}
	}
}

func TestNoFilmsAtAllIsAskedAbout(t *testing.T) {
	e := newEnv(t)
	refs := e.films(8)
	e.connect(1)
	e.sync()
	e.later(1000)
	e.trakt.instead["/sync/watched/movies"] = func(w http.ResponseWriter, _ *http.Request) bool {
		w.Header().Set("X-Pagination-Page-Count", "0")
		w.Header().Set("X-Pagination-Item-Count", "0")
		_, _ = w.Write([]byte(`[]`))
		return true
	}
	e.trakt.with(func() {})
	e.sync()
	if e.marked(refs) != 8 || e.review("here") != 8 {
		t.Errorf("%d marked, %d asked about", e.marked(refs), e.review("here"))
	}
}

func TestNothingIsSentBeforeTheChoice(t *testing.T) {
	e := newEnv(t)
	now := db.Now()
	e.trakt.films[101], e.trakt.films[103] = []int64{now - 500}, []int64{now - 500}
	e.mark(film, now-500)
	e.mark(ep1, now-500)
	e.mark(ep2, now-500)
	a, err := e.svc.Begin(e.ctx, 1, "")
	if err != nil {
		t.Fatal(err)
	}
	e.ready(1)
	if err := e.svc.Finish(e.ctx, 1, "", a.ID); err != nil {
		t.Fatal(err)
	}
	e.sync()
	_ = e.svc.Push(e.ctx, 1)
	_ = e.svc.Task(e.ctx)
	st := e.status(1)
	if st.Started || st.Preview == nil || *st.Preview != (Preview{Send: 2, Take: 1}) {
		t.Fatalf("%+v %+v", st, st.Preview)
	}
	if e.trakt.count("POST /sync") != 0 || e.here(1, film2) {
		t.Error("it did more than look")
	}
	e.later(100)
	e.choose(1, BothWays)
	e.sync()
	e.want(film, true, 1)
	e.want(film2, true, 1)
	e.want(ep1, true, 1)
	e.want(ep2, true, 1)
}

func TestFromTraktOnly(t *testing.T) {
	e := newEnv(t)
	e.trakt.films[101] = []int64{db.Now() - 5000}
	e.mark(film2, 0)
	e.connect(1)
	e.choose(1, FromTrakt)
	e.sync()
	e.later(1000)
	e.unmark(film)
	e.mark(ep1, 0)
	n := len(e.trakt.calls)
	_ = e.svc.Push(e.ctx, 1)
	if len(e.trakt.calls) != n {
		t.Error("a change here had Trakt asked")
	}
	e.trakt.with(func() { e.trakt.films[555] = []int64{1000} })
	e.sync()
	_ = e.svc.Task(e.ctx)
	if e.trakt.count("POST /sync") != 0 {
		t.Errorf("wrote to Trakt: %v", e.trakt.calls)
	}
	e.want(film, false, 1)
	e.want(film2, true, 0)
	// Both ways again: a first sync, which only adds.
	e.later(1000)
	e.choose(1, BothWays)
	e.sync()
	e.want(film, true, 1)
	e.want(film2, true, 1)
	e.want(ep1, true, 1)
	if e.trakt.count("POST /sync/history/remove") != 0 {
		t.Error("changing direction took something off Trakt")
	}
}

func TestToTraktOnly(t *testing.T) {
	e := newEnv(t)
	e.trakt.films[101] = []int64{db.Now() - 5000}
	e.trakt.films[103] = []int64{db.Now() - 5000}
	e.mark(film, db.Now()-5000)
	e.mark(ep1, 0)
	e.connect(1)
	e.choose(1, ToTrakt)
	e.sync()
	e.want(film, true, 1) // not a second viewing
	e.want(film2, false, 1)
	e.want(ep1, true, 1)
	e.later(1000)
	e.trakt.with(func() { delete(e.trakt.films, 101) })
	e.unmark(ep1)
	e.sync()
	e.want(film, true, 0) // gone there, untouched here
	e.want(ep1, false, 0)
	// Unmarked here, but watched again there since: not taken off unseen.
	e.mark(ep2, 0)
	e.sync()
	e.later(1000)
	e.unmark(ep2)
	e.later(500)
	e.trakt.with(func() {
		e.trakt.shows[202][[2]int{1, 2}] = append(e.trakt.shows[202][[2]int{1, 2}], db.Now())
	})
	e.sync()
	e.want(ep2, false, 2)
}

func TestChoosingTheSameAgainChangesNothing(t *testing.T) {
	e := newEnv(t)
	e.connect(1)
	e.sync()
	e.choose(1, BothWays)
	if l, _ := e.svc.link(e.ctx, 1); l.lastRead == 0 {
		t.Error("started over")
	}
}

func TestAHiddenSeasonStaysMarked(t *testing.T) {
	e := newEnv(t)
	e.exec(`INSERT INTO seasons (id, media_item_id, season_number) VALUES (9, 2, 2)`)
	e.exec(`INSERT INTO episodes (id, media_item_id, season_id, season_number, episode_number, title) VALUES (9, 2, 9, 2, 1, '')`)
	other := watched.Ref{ItemID: 2, EpisodeID: 9}
	at := db.Now() - 5000
	e.trakt.shows[202] = map[[2]int][]int64{{1, 1}: {at}, {1, 2}: {at}, {2, 1}: {at}}
	e.connect(1)
	e.sync()
	e.later(1000)
	e.trakt.with(func() { e.trakt.hidden[[2]int64{202, 1}] = true })
	e.sync()
	e.want(ep1, true, 1)
	e.want(ep2, true, 1)
	if n := e.trakt.count("GET /sync/history/shows/202"); n != 2 { // two small pages
		t.Errorf("asked %d times", n)
	}
	e.sync()
	if n := e.trakt.count("GET /sync/history/shows/202"); n != 2 {
		t.Error("asked again though nothing changed")
	}
	// The whole series left out of the list is no different.
	e.trakt.with(func() { e.trakt.hidden[[2]int64{202, 2}] = true })
	e.trakt.instead["/sync/watched/shows"] = func(w http.ResponseWriter, _ *http.Request) bool {
		w.Header().Set("X-Pagination-Page-Count", "0")
		w.Header().Set("X-Pagination-Item-Count", "0")
		_, _ = w.Write([]byte(`[]`))
		return true
	}
	e.sync()
	e.want(ep1, true, 1)
	if !e.here(1, other) {
		t.Error("unmarked")
	}
	// Taken off in earnest while hidden: gone from the history too.
	e.trakt.with(func() { delete(e.trakt.shows[202], [2]int{1, 1}) })
	e.sync()
	e.want(ep1, false, 0)
	e.want(ep2, true, 1)
}

func TestSpecialsMissingFromOneSeries(t *testing.T) {
	e := newEnv(t)
	at := db.Now() - 5000
	e.trakt.shows[202] = map[[2]int][]int64{{1, 1}: {at}, {0, 1}: {at}}
	e.trakt.shows[777] = map[[2]int][]int64{{0, 1}: {at}} // another's are listed
	e.connect(1)
	e.sync()
	e.later(1000)
	e.trakt.with(func() { e.trakt.hidden[[2]int64{202, 0}] = true })
	e.sync()
	e.want(extra, true, 1)
}

func TestNoHistoryNoUnmarking(t *testing.T) {
	for name, answer := range map[string]func(http.ResponseWriter, *http.Request) bool{
		"not found":   func(w http.ResponseWriter, _ *http.Request) bool { w.WriteHeader(404); return true },
		"empty":       func(w http.ResponseWriter, _ *http.Request) bool { _, _ = w.Write([]byte(`[]`)); return true },
		"no episodes": func(w http.ResponseWriter, _ *http.Request) bool { _, _ = w.Write([]byte(`[{"id":1}]`)); return true },
		"contradictory": func(w http.ResponseWriter, _ *http.Request) bool {
			w.Header().Set("X-Pagination-Page-Count", "0")
			w.Header().Set("X-Pagination-Item-Count", "0")
			_, _ = w.Write([]byte(`[]`))
			return true
		},
	} {
		e := newEnv(t)
		at := db.Now() - 5000
		e.trakt.shows[202] = map[[2]int][]int64{{1, 1}: {at}, {1, 2}: {at}}
		e.connect(1)
		e.sync()
		e.later(1000)
		e.trakt.instead["/sync/history/shows/202"] = answer
		e.trakt.with(func() { delete(e.trakt.shows[202], [2]int{1, 1}) })
		e.sync()
		if !e.here(1, ep1) {
			t.Errorf("%s: unmarked", name)
		}
	}
}

func TestAHiddenSeasonIsNotSentAgain(t *testing.T) {
	e := newEnv(t)
	at := db.Now() - 5000
	e.trakt.shows[202] = map[[2]int][]int64{{1, 1}: {at}, {0, 1}: {at}}
	e.trakt.hidden[[2]int64{202, 1}] = true
	e.mark(ep1, at)
	e.mark(ep2, at)
	e.later(100)
	e.connect(1)
	e.sync()
	e.want(ep1, true, 1)
	e.want(ep2, true, 1)
}

func TestAChangeOfMindIsNotAViewing(t *testing.T) {
	e := newEnv(t)
	at := db.Now() - 5000
	e.trakt.films[101] = []int64{at, at - 100}
	e.connect(1)
	e.sync()
	e.unmark(film)
	e.mark(film, 0)
	_ = e.svc.Push(e.ctx, 1)
	e.sync()
	e.want(film, true, 2)
	if e.trakt.count("POST /sync") != 0 {
		t.Errorf("sent %v", e.trakt.calls)
	}
	// The same for one just sent, which Trakt has not been read since.
	e.mark(film2, 0)
	_ = e.svc.Push(e.ctx, 1)
	e.unmark(film2)
	e.mark(film2, 0)
	_ = e.svc.Push(e.ctx, 1)
	e.want(film2, true, 1)
	// If the removal had gone out, the viewing goes back with its own date.
	e.unmark(film)
	_ = e.svc.Push(e.ctx, 1)
	e.want(film, false, 0)
	e.mark(film, 0)
	_ = e.svc.Push(e.ctx, 1)
	e.want(film, true, 1)
	if !slices.Equal(e.trakt.films[101], []int64{at}) {
		t.Errorf("dated %v, want %d", e.trakt.films[101], at)
	}
}

func TestMarkedAndUnmarkedAtOnceSendsNothing(t *testing.T) {
	e := newEnv(t)
	e.connect(1)
	e.sync()
	e.mark(film, 0)
	e.unmark(film)
	_ = e.svc.Push(e.ctx, 1)
	if e.trakt.count("POST /sync") != 0 {
		t.Error("sent something")
	}
}

func TestReviewsAreOnesOwn(t *testing.T) {
	e, _ := massGone(t)
	if err := e.svc.Decide(e.ctx, 2, "here", true); !errors.Is(err, ErrNotLinked) {
		t.Errorf("bob: %v", err)
	}
	if e.review("here") != 30 {
		t.Error("answered by someone else")
	}
}
