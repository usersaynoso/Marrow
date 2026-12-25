package trakt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/events"
	"github.com/usersaynoso/marrow/internal/secrets"
	"github.com/usersaynoso/marrow/internal/settings"
	"github.com/usersaynoso/marrow/internal/watched"
)

// fake is a stand-in for Trakt that behaves as its documentation says. It
// has one account.
type fake struct {
	*testing.T
	mu       sync.Mutex
	access   string // the token that works now
	refresh  string
	issued   int
	approved int // 200 approved, or the status to answer a code check with
	films    map[int64][]int64
	shows    map[int64]map[[2]int][]int64
	stamp    int
	calls    []string
	bodies   []string
	// answers to give in place of the real thing, by path
	instead map[string]func(w http.ResponseWriter, r *http.Request) bool
	perPage int  // small, so that there are several pages
	noCount bool // leave the page counts out
	// seasons left out of the watched list, though their history is there
	hidden map[[2]int64]bool
}

func (f *fake) count(what string) (n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		if strings.HasPrefix(c, what) {
			n++
		}
	}
	return n
}

func (f *fake) with(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
	f.stamp++
}

func (f *fake) tokens(w http.ResponseWriter) {
	f.issued++
	f.access, f.refresh = fmt.Sprintf("access-token-%d", f.issued), fmt.Sprintf("refresh-token-%d", f.issued)
	_ = json.NewEncoder(w).Encode(map[string]any{"access_token": f.access, "refresh_token": f.refresh, "expires_in": 604800, "token_type": "bearer", "created_at": 1})
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)
	f.bodies = append(f.bodies, string(raw))
	if r.Header.Get("trakt-api-version") != "2" || r.Header.Get("trakt-api-key") == "" || !strings.HasPrefix(r.Header.Get("User-Agent"), "Marrow/") {
		f.Errorf("headers of %s: %v", r.URL.Path, r.Header)
	}
	if fn := f.instead[r.URL.Path]; fn != nil && fn(w, r) {
		return
	}
	var body map[string]string
	if strings.HasPrefix(r.URL.Path, "/oauth/") {
		_ = json.Unmarshal(raw, &body)
		if body["client_id"] == "" {
			f.Errorf("%s without a client_id", r.URL.Path)
		}
	} else if r.Header.Get("Authorization") != "Bearer "+f.access {
		w.WriteHeader(401)
		return
	}
	iso := func(at int64) string { return time.Unix(at, 0).UTC().Format("2006-01-02T15:04:05.000Z") }
	if id, is := strings.CutPrefix(r.URL.Path, "/sync/history/shows/"); is {
		n, _ := strconv.ParseInt(id, 10, 64)
		var all []any
		for at, plays := range f.shows[n] {
			for i, p := range plays {
				all = append(all, map[string]any{"id": at[0]*1000000 + at[1]*1000 + i + 1, "watched_at": iso(p), "action": "watch", "type": "episode", "episode": map[string]any{"season": at[0], "number": at[1]}})
			}
		}
		f.page(w, r, all)
		return
	}
	switch r.Method + " " + r.URL.Path {
	case "POST /oauth/device/code":
		_ = json.NewEncoder(w).Encode(map[string]any{"device_code": "device-code-secret", "user_code": "ABCD1234", "verification_url": "https://auth.trakt.tv/activate", "expires_in": 600, "interval": 5})
	case "POST /oauth/device/token":
		if body["code"] != "device-code-secret" {
			w.WriteHeader(404)
			return
		}
		if f.approved != 200 {
			w.WriteHeader(f.approved)
			return
		}
		f.tokens(w)
	case "POST /oauth/token":
		// The address registered with Trakt, spelled out: it must match exactly.
		if body["refresh_token"] != f.refresh || body["redirect_uri"] != "https://usersaynoso.github.io/Marrow/trakt" || body["grant_type"] != "refresh_token" {
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"no"}`))
			return
		}
		f.tokens(w)
	case "POST /oauth/revoke":
		_, _ = w.Write([]byte(`{}`))
	case "GET /users/settings":
		_, _ = w.Write([]byte(`{"user":{"username":"ann_on_trakt","ids":{"slug":"ann","uuid":"u-1"}}}`))
	case "GET /sync/last_activities":
		_, _ = fmt.Fprintf(w, `{"movies":{"watched_at":"m%d"},"episodes":{"watched_at":"e%d"}}`, f.stamp, f.stamp)
	case "GET /sync/watched/movies":
		var all []any
		for id, plays := range f.films {
			all = append(all, map[string]any{"last_watched_at": iso(slices.Max(plays)), "movie": map[string]any{"ids": map[string]any{"trakt": id, "tmdb": id, "imdb": nil}}})
		}
		f.page(w, r, all)
	case "GET /sync/watched/shows":
		if r.URL.Query().Get("extended") != "progress" {
			f.Error("shows asked for without their episodes")
		}
		var all []any
		for id, eps := range f.shows {
			seasons := map[int][]any{}
			order := slices.SortedFunc(maps.Keys(eps), func(a, b [2]int) int { return slices.Compare(a[:], b[:]) })
			for _, at := range order { // the same on every page
				plays := eps[at]
				if f.hidden[[2]int64{id, int64(at[0])}] {
					continue
				}
				seasons[at[0]] = append(seasons[at[0]], map[string]any{"number": at[1], "last_watched_at": iso(slices.Max(plays))})
			}
			list := []any{}
			for _, n := range slices.Sorted(maps.Keys(seasons)) {
				list = append(list, map[string]any{"number": n, "episodes": seasons[n]})
			}
			all = append(all, map[string]any{"reset_at": nil, "show": map[string]any{"ids": map[string]any{"trakt": id, "tvdb": id}}, "seasons": list})
		}
		f.page(w, r, all)
	case "POST /sync/history", "POST /sync/history/remove":
		f.change(raw, strings.HasSuffix(r.URL.Path, "remove"))
		_, _ = w.Write([]byte(`{}`))
	default:
		f.Errorf("unexpected request %s %s", r.Method, r.URL)
		w.WriteHeader(404)
	}
}

func (f *fake) page(w http.ResponseWriter, r *http.Request, all []any) {
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	limit = min(limit, f.perPage)
	if !f.noCount {
		w.Header().Set("X-Pagination-Page-Count", strconv.Itoa((len(all)+limit-1)/limit))
		w.Header().Set("X-Pagination-Item-Count", strconv.Itoa(len(all)))
	}
	// Map order changes between pages: sort by what they encode to.
	slices.SortFunc(all, func(a, b any) int {
		x, _ := json.Marshal(a)
		y, _ := json.Marshal(b)
		return strings.Compare(string(x), string(y))
	})
	from := min((page-1)*limit, len(all))
	_ = json.NewEncoder(w).Encode(append([]any{}, all[from:min(from+limit, len(all))]...))
}

func (f *fake) change(raw []byte, remove bool) {
	var in struct {
		Movies []struct {
			IDs       IDs    `json:"ids"`
			WatchedAt string `json:"watched_at"`
		} `json:"movies"`
		Shows []struct {
			IDs     IDs `json:"ids"`
			Seasons []struct {
				Number   int `json:"number"`
				Episodes []struct {
					Number    int    `json:"number"`
					WatchedAt string `json:"watched_at"`
				} `json:"episodes"`
			} `json:"seasons"`
		} `json:"shows"`
	}
	_ = json.Unmarshal(raw, &in)
	f.stamp++
	for _, m := range in.Movies {
		if remove {
			delete(f.films, m.IDs.TMDB)
		} else {
			f.films[m.IDs.TMDB] = append(f.films[m.IDs.TMDB], when(m.WatchedAt))
		}
	}
	for _, s := range in.Shows {
		if len(s.Seasons) == 0 {
			f.Error("a whole series was sent")
		}
		if f.shows[s.IDs.TVDB] == nil {
			f.shows[s.IDs.TVDB] = map[[2]int][]int64{}
		}
		for _, season := range s.Seasons {
			if len(season.Episodes) == 0 {
				f.Error("a whole season was sent")
			}
			for _, e := range season.Episodes {
				at := [2]int{season.Number, e.Number}
				if remove {
					delete(f.shows[s.IDs.TVDB], at)
				} else {
					f.shows[s.IDs.TVDB][at] = append(f.shows[s.IDs.TVDB][at], when(e.WatchedAt))
				}
			}
		}
		if len(f.shows[s.IDs.TVDB]) == 0 {
			delete(f.shows, s.IDs.TVDB)
		}
	}
}

type env struct {
	*testing.T
	ctx   context.Context
	db    *db.DB
	svc   *Service
	trakt *fake
	url   string
}

var (
	film  = watched.Ref{ItemID: 1}
	film2 = watched.Ref{ItemID: 3}
	ep1   = watched.Ref{ItemID: 2, EpisodeID: 1}
	ep2   = watched.Ref{ItemID: 2, EpisodeID: 2}
	extra = watched.Ref{ItemID: 2, EpisodeID: 3}
)

// newEnv has two people, two films (TMDB 101 and 103) and a series (TVDB
// 202) with two episodes and a special, shown in DVD order the other way
// round.
func newEnv(t *testing.T) *env {
	t.Helper()
	d, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	box := secrets.NewWithKey(make([]byte, 32))
	f := &fake{T: t, approved: 200, perPage: 2, films: map[int64][]int64{}, shows: map[int64]map[[2]int][]int64{}, instead: map[string]func(http.ResponseWriter, *http.Request) bool{}, hidden: map[[2]int64]bool{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	hub := events.NewHub()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := New(d, box, settings.New(d), &watched.Service{DB: d, Hub: hub}, hub, log)
	s.BuiltIn = "built-in-client-id"
	s.Client = &Client{API: srv.URL, Auth: srv.URL, HTTP: guarded(srv.Client())}
	t.Cleanup(s.Close)
	e := &env{T: t, ctx: context.Background(), db: d, svc: s, trakt: f, url: srv.URL}
	e.exec(`INSERT INTO users (id, username, created_at, updated_at) VALUES (1, 'ann', 1, 1), (2, 'bob', 1, 1)`)
	e.exec(`INSERT INTO media_items (id, media_type, title, tmdb_id, tvdb_id, ordering_type, added_at, updated_at) VALUES (1, 'movie', 'Film', 101, NULL, 'aired', 1, 1), (3, 'movie', 'Other', 103, NULL, 'aired', 1, 1), (2, 'tv', 'Show', NULL, 202, 'dvd', 1, 1)`)
	e.exec(`INSERT INTO seasons (id, media_item_id, season_number) VALUES (1, 2, 1), (2, 2, 0)`)
	e.exec(`INSERT INTO episodes (id, media_item_id, season_id, season_number, episode_number, dvd_season, dvd_episode, title) VALUES (1, 2, 1, 1, 1, 1, 2, 'One'), (2, 2, 1, 1, 2, 1, 1, 'Two'), (3, 2, 2, 0, 1, NULL, NULL, 'Special')`)
	return e
}

func (e *env) exec(q string, args ...any) {
	e.Helper()
	if _, err := e.db.ExecContext(e.ctx, q, args...); err != nil {
		e.Fatal(err)
	}
}

// expire puts ann's access token past its time.
func (e *env) expire() {
	e.Helper()
	l, err := e.svc.link(e.ctx, 1)
	if err != nil {
		e.Fatal(err)
	}
	l.tokens.ExpiresAt = 1
	enc, _ := e.svc.Box.EncryptJSON(l.tokens)
	e.exec(`UPDATE trakt_links SET tokens_enc = ?`, enc)
}

// ready lets a sign-in's next check go to Trakt at once.
func (e *env) ready(user int64) {
	e.svc.mu.Lock()
	defer e.svc.mu.Unlock()
	if a := e.svc.attempts[user]; a != nil {
		a.next = time.Time{}
	}
}

func (e *env) connect(user int64) {
	e.Helper()
	a, err := e.svc.Begin(e.ctx, user, "session")
	if err != nil {
		e.Fatal(err)
	}
	e.ready(user)
	if err := e.svc.Finish(e.ctx, user, "session", a.ID); err != nil {
		e.Fatal(err)
	}
	e.choose(user, BothWays)
}

func (e *env) choose(user int64, direction string) {
	e.Helper()
	if err := e.svc.Choose(e.ctx, user, direction); err != nil {
		e.Fatal(err)
	}
}

func (e *env) sync() {
	e.Helper()
	if err := e.svc.Sync(e.ctx, 1); err != nil {
		e.Fatal(err)
	}
}

// later makes everything that has happened so far n seconds older. The
// database keeps whole seconds, and a test has none to wait for.
func (e *env) later(n int64) {
	e.Helper()
	e.exec(`UPDATE watched SET watched_at = watched_at - ?1, updated_at = updated_at - ?1`, n)
	e.exec(`UPDATE trakt_links SET linked_at = linked_at - ?1, last_read_at = MAX(last_read_at - ?1, 0)`, n)
	e.exec(`UPDATE trakt_marks SET seen_at = seen_at - ?1, sent_watched_at = sent_watched_at - ?1, sent_updated_at = sent_updated_at - ?1, held_updated_at = held_updated_at - ?1`, n)
	e.trakt.mu.Lock()
	defer e.trakt.mu.Unlock()
	for _, p := range e.trakt.films {
		for i := range p {
			p[i] -= n
		}
	}
	for _, eps := range e.trakt.shows {
		for _, p := range eps {
			for i := range p {
				p[i] -= n
			}
		}
	}
}

func (e *env) mark(ref watched.Ref, at int64) {
	e.Helper()
	if _, err := e.svc.Watched.MarkWatched(e.ctx, 1, []watched.Ref{ref}, at, watched.SourceMarrow); err != nil {
		e.Fatal(err)
	}
}

// play has ann watch the film to its end.
func (e *env) play() {
	e.Helper()
	e.exec(`INSERT OR IGNORE INTO media_files (id, media_item_id, storage_key, created_at) VALUES (1, 1, 'film', 1)`)
	for _, at := range []float64{600, 1000} {
		if err := e.svc.Watched.SavePosition(e.ctx, 1, 1, at, 1000, false); err != nil {
			e.Fatal(err)
		}
	}
}

func (e *env) unmark(ref watched.Ref) {
	e.Helper()
	if _, err := e.svc.Watched.MarkUnwatched(e.ctx, 1, []watched.Ref{ref}, watched.SourceMarrow); err != nil {
		e.Fatal(err)
	}
}

func (e *env) here(user int64, ref watched.Ref) bool {
	e.Helper()
	list, err := e.svc.Watched.ListChangedSince(e.ctx, user, 0)
	if err != nil {
		e.Fatal(err)
	}
	for _, m := range list {
		if m.Ref == ref {
			return m.Watched
		}
	}
	return false
}

func (e *env) want(ref watched.Ref, here bool, plays int) {
	e.Helper()
	if got := e.here(1, ref); got != here {
		e.Errorf("%+v watched here: %v, want %v", ref, got, here)
	}
	e.trakt.mu.Lock()
	defer e.trakt.mu.Unlock()
	n := 0
	switch ref {
	case film:
		n = len(e.trakt.films[101])
	case film2:
		n = len(e.trakt.films[103])
	case ep1:
		n = len(e.trakt.shows[202][[2]int{1, 1}])
	case ep2:
		n = len(e.trakt.shows[202][[2]int{1, 2}])
	case extra:
		n = len(e.trakt.shows[202][[2]int{0, 1}])
	}
	if n != plays {
		e.Errorf("%+v has %d plays on Trakt, want %d", ref, n, plays)
	}
}

func (e *env) status(user int64) *Status {
	e.Helper()
	st, err := e.svc.Status(e.ctx, user)
	if err != nil {
		e.Fatal(err)
	}
	return st
}

func TestSigningIn(t *testing.T) {
	e := newEnv(t)
	a, err := e.svc.Begin(e.ctx, 1, "session")
	if err != nil || a.Code != "ABCD1234" || a.URL != "https://auth.trakt.tv/activate" {
		t.Fatal(a, err)
	}
	if b := e.trakt.bodies[0]; b != `{"client_id":"built-in-client-id"}` {
		t.Errorf("asked for a code with %s", b)
	}
	// Someone else, another session and a guess get nowhere.
	for _, try := range []struct {
		user        int64
		session, id string
	}{{2, "session", a.ID}, {1, "other", a.ID}, {1, "session", "guess"}} {
		if err := e.svc.Finish(e.ctx, try.user, try.session, try.id); !errors.Is(err, ErrNoAttempt) {
			t.Errorf("%+v: %v", try, err)
		}
	}
	// Asking early does not reach Trakt.
	if err := e.svc.Finish(e.ctx, 1, "session", a.ID); !errors.Is(err, ErrPending) || e.trakt.count("POST /oauth/device/token") != 0 {
		t.Errorf("early: %v", err)
	}
	e.trakt.approved = 400
	e.ready(1)
	if err := e.svc.Finish(e.ctx, 1, "session", a.ID); !errors.Is(err, ErrPending) {
		t.Errorf("not approved yet: %v", err)
	}
	e.trakt.approved = 429
	e.ready(1)
	if err := e.svc.Finish(e.ctx, 1, "session", a.ID); !errors.Is(err, ErrPending) || e.svc.attempts[1].every != 10*time.Second {
		t.Errorf("slow down: %v", err)
	}
	e.trakt.approved = 200
	e.ready(1)
	if err := e.svc.Finish(e.ctx, 1, "session", a.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Finish(e.ctx, 1, "session", a.ID); !errors.Is(err, ErrNoAttempt) {
		t.Errorf("used twice: %v", err)
	}
	if st := e.status(1); st == nil || st.Name != "ann_on_trakt" || st.NeedsReconnect {
		t.Errorf("status: %+v", st)
	}
	if e.status(2) != nil {
		t.Error("bob sees ann's link")
	}
	for _, b := range e.trakt.bodies {
		if strings.Contains(b, "client_secret") || strings.Contains(b, "code_challenge") {
			t.Errorf("sent %s", b)
		}
	}
	var enc string
	if err := e.db.QueryRow(`SELECT tokens_enc FROM trakt_links`).Scan(&enc); err != nil || strings.Contains(enc, "access-token") {
		t.Errorf("tokens at rest: %q %v", enc, err)
	}
}

func TestSigningInRefused(t *testing.T) {
	for status, want := range map[int]error{404: ErrExpired, 409: ErrExpired, 410: ErrExpired, 418: ErrDenied} {
		e := newEnv(t)
		a, _ := e.svc.Begin(e.ctx, 1, "")
		e.trakt.approved = status
		e.ready(1)
		if err := e.svc.Finish(e.ctx, 1, "", a.ID); !errors.Is(err, want) {
			t.Errorf("%d: %v", status, err)
		}
		if err := e.svc.Finish(e.ctx, 1, "", a.ID); !errors.Is(err, ErrNoAttempt) {
			t.Errorf("%d again: %v", status, err)
		}
	}
	e := newEnv(t)
	a, _ := e.svc.Begin(e.ctx, 1, "")
	e.svc.attempts[1].expires = time.Now().Add(-time.Second)
	if err := e.svc.Finish(e.ctx, 1, "", a.ID); !errors.Is(err, ErrExpired) || e.trakt.count("POST /oauth/device/token") != 0 {
		t.Errorf("expired: %v", err)
	}
	e.svc.BuiltIn = ""
	if _, err := e.svc.Begin(e.ctx, 1, ""); !errors.Is(err, ErrNotOffered) {
		t.Errorf("no app: %v", err)
	}
}

func TestTraktPagesAreTraktsOwn(t *testing.T) {
	for raw, ok := range map[string]bool{"https://trakt.tv/activate": true, "https://auth.trakt.tv/activate": true, "http://trakt.tv/activate": false, "https://eviltrakt.tv/": false, "https://trakt.tv@evil.example/": false, "javascript:alert(1)": false, "": false} {
		if got := safePage(raw); (got == raw) != ok {
			t.Errorf("%q became %q", raw, got)
		}
	}
}

// What 0.1.7 let an admin set is gone after a start, and never used before it.
func TestAnAppOfOnesOwnIsCleared(t *testing.T) {
	e := newEnv(t)
	enc, _ := e.svc.Box.Encrypt("their-secret")
	e.connect(1)
	e.exec(`INSERT INTO trakt_links (user_id, account_id, username, client_id, tokens_enc, linked_at, started, direction, pulled) SELECT 2, 'u-2', 'bob_on_trakt', 'their-app', tokens_enc, 5, 1, 'from', 7 FROM trakt_links WHERE user_id = 1`)
	for _, off := range []bool{true, false} {
		if err := e.svc.Settings.Set(e.ctx, SettingsKey, map[string]any{"off": off, "client_id": "their-app", "client_secret_enc": enc, "redirect_uri": "https://example.org/cb"}); err != nil {
			t.Fatal(err)
		}
		if app, ok := e.svc.App(e.ctx); app.ClientID != "built-in-client-id" || ok == off {
			t.Errorf("off %v: %+v %v", off, app, ok)
		}
		if err := e.svc.Tidy(e.ctx); err != nil {
			t.Fatal(err)
		}
		var stored string
		if err := e.db.QueryRow(`SELECT value FROM settings WHERE key = 'trakt'`).Scan(&stored); err != nil || stored != fmt.Sprintf(`{"off":%v}`, off) {
			t.Errorf("stored %s, %v", stored, err)
		}
	}

	// A connection made with the built-in app carries on, with no secret sent.
	if st := e.status(1); st.NeedsReconnect || st.Error != "" {
		t.Errorf("the built-in app's link: %+v", st)
	}
	e.trakt.films[101] = []int64{1000}
	l, _ := e.svc.link(e.ctx, 1)
	l.tokens.ExpiresAt = 1
	old, _ := e.svc.Box.EncryptJSON(l.tokens)
	e.exec(`UPDATE trakt_links SET tokens_enc = ? WHERE user_id = 1`, old)
	e.sync()
	e.want(film, true, 1)
	if sent := strings.Join(e.trakt.bodies, "\n"); strings.Contains(sent, "client_secret") || strings.Contains(sent, "their-") || !strings.Contains(sent, `"redirect_uri":"`+redirect+`"`) {
		t.Errorf("sent:\n%s", sent)
	}

	// One made with another app is kept, and says what to do.
	st := e.status(2)
	if !st.NeedsReconnect || !strings.Contains(st.Error, "different Trakt app") || !strings.Contains(st.Error, "Connect again") || st.Name != "bob_on_trakt" || st.Pulled != 7 || st.Direction != FromTrakt || !st.Started {
		t.Errorf("the other app's link: %+v", st)
	}
	n := len(e.trakt.calls)
	if err := e.svc.Sync(e.ctx, 2); err != nil || len(e.trakt.calls) != n {
		t.Errorf("Trakt was asked with another app's tokens: %v", err)
	}
	e.connect(2)
	if st := e.status(2); st.NeedsReconnect || st.Error != "" {
		t.Errorf("connected again: %+v", st)
	}
}

// Without waiting for a start, too, and never with a build that has no app.
func TestALinkToAnotherAppNeedsReconnecting(t *testing.T) {
	e := newEnv(t)
	e.connect(1)
	e.exec(`UPDATE trakt_links SET client_id = 'their-app'`)
	e.svc.BuiltIn = ""
	if err := e.svc.Tidy(e.ctx); err != nil || e.status(1).NeedsReconnect {
		t.Errorf("no app: %v %+v", err, e.status(1))
	}
	e.svc.BuiltIn = "built-in-client-id"
	n := len(e.trakt.calls)
	if err := e.svc.Sync(e.ctx, 1); !errors.Is(err, ErrOtherApp) || !e.status(1).NeedsReconnect || !strings.Contains(e.status(1).Error, "different Trakt app") || len(e.trakt.calls) != n {
		t.Errorf("%v %+v", err, e.status(1))
	}
}

func TestRenewing(t *testing.T) {
	e := newEnv(t)
	e.connect(1)
	e.expire()
	e.sync()
	e.sync()
	if n := e.trakt.count("POST /oauth/token"); n != 1 {
		t.Errorf("renewed %d times", n)
	}
	// Trakt goes off the token early: renewed once, and the work goes on.
	e.trakt.with(func() { e.trakt.access = "something else"; e.trakt.films[101] = []int64{1000} })
	e.sync()
	if n := e.trakt.count("POST /oauth/token"); n != 2 || !e.here(1, film) {
		t.Errorf("renewed %d times", n)
	}
	// Trakt being down while renewing is no reason to give up the link.
	e.expire()
	e.trakt.instead["/oauth/token"] = func(w http.ResponseWriter, _ *http.Request) bool { w.WriteHeader(503); return true }
	if err := e.svc.Sync(e.ctx, 1); !errors.Is(err, ErrUnavailable) || e.status(1).NeedsReconnect || e.status(1).Error == "" {
		t.Errorf("down: %v %+v", err, e.status(1))
	}
	delete(e.trakt.instead, "/oauth/token")
	e.sync()
	if st := e.status(1); st.Error != "" {
		t.Errorf("the error stayed: %+v", st)
	}
}

// A renewal refused over the redirect address is not tried over and over.
func TestRenewalRefusedForItsRedirect(t *testing.T) {
	for _, code := range []string{"invalid_grant", "invalid_request", "redirect_uri_mismatch"} {
		e := newEnv(t)
		e.connect(1)
		e.expire()
		e.trakt.instead["/oauth/token"] = func(w http.ResponseWriter, _ *http.Request) bool {
			w.WriteHeader(400)
			_, _ = fmt.Fprintf(w, `{"error":%q,"error_description":"The redirect uri does not match"}`, code)
			return true
		}
		if err := e.svc.Sync(e.ctx, 1); !errors.Is(err, ErrSignedOut) {
			t.Errorf("%s: %v", code, err)
		}
		if st := e.status(1); !st.NeedsReconnect || st.Error != "Trakt no longer accepts this connection. Connect again to carry on" {
			t.Errorf("%s: %+v", code, st)
		}
		_ = e.svc.Task(e.ctx)
		_ = e.svc.Sync(e.ctx, 1)
		if n := e.trakt.count("POST /oauth/token"); n != 1 {
			t.Errorf("%s: asked %d times", code, n)
		}
	}
}

func TestRevokedAsksOnceThenStops(t *testing.T) {
	e := newEnv(t)
	e.connect(1)
	e.sync()
	e.trakt.with(func() { e.trakt.access, e.trakt.refresh = "gone", "gone" })
	if err := e.svc.Sync(e.ctx, 1); !errors.Is(err, ErrSignedOut) || !e.status(1).NeedsReconnect {
		t.Fatalf("%v %+v", err, e.status(1))
	}
	n := len(e.trakt.calls)
	e.mark(film, 0)
	_ = e.svc.Task(e.ctx)
	_ = e.svc.Push(e.ctx, 1)
	_ = e.svc.Sync(e.ctx, 1)
	if len(e.trakt.calls) != n {
		t.Errorf("kept asking: %v", e.trakt.calls[n:])
	}
	// Connecting again carries on, with what happened in between.
	e.connect(1)
	e.sync()
	e.want(film, true, 1)
	if e.status(1).NeedsReconnect || e.status(1).Error != "" {
		t.Errorf("%+v", e.status(1))
	}
}

func TestToldToWait(t *testing.T) {
	e := newEnv(t)
	e.connect(1)
	busy := func(after string) func(http.ResponseWriter, *http.Request) bool {
		n := 0
		return func(w http.ResponseWriter, _ *http.Request) bool {
			if n++; n > 1 {
				return false
			}
			w.Header().Set("Retry-After", after)
			w.WriteHeader(429)
			return true
		}
	}
	e.trakt.instead["/sync/last_activities"] = busy("1")
	e.sync() // a short wait is sat out
	if n := e.trakt.count("GET /sync/last_activities"); n != 2 {
		t.Errorf("asked %d times", n)
	}
	e.trakt.instead["/sync/last_activities"] = busy("120")
	var w *WaitError
	if err := e.svc.Sync(e.ctx, 1); !errors.As(err, &w) || w.Wait != 2*time.Minute {
		t.Fatalf("%v", err)
	}
	n := len(e.trakt.calls)
	_ = e.svc.Sync(e.ctx, 1)
	_ = e.svc.Task(e.ctx)
	if len(e.trakt.calls) != n || e.status(1).RetryAt == 0 {
		t.Error("did not wait")
	}
	e.exec(`UPDATE trakt_links SET retry_at = 1`)
	e.sync()
	if d := retryAfter(http.Header{}); d != 5*time.Minute {
		t.Errorf("no Retry-After: %v", d)
	}
}

func TestFirstSyncIsAUnion(t *testing.T) {
	e := newEnv(t)
	now := db.Now()
	e.mark(film, now-5000) // here only
	e.mark(ep1, now-4000)  // both, earlier there
	e.mark(film2, now-9000)
	e.unmark(film2) // unmarked here before connecting, watched there long ago
	e.trakt.films[103] = []int64{now - 8000}
	e.trakt.films[999] = []int64{now - 8000} // not in the library
	e.trakt.shows[202] = map[[2]int][]int64{{1, 1}: {now - 6000}, {1, 2}: {now - 3000}, {0, 1}: {now - 2000}, {7, 7}: {now}}
	e.trakt.shows[888] = map[[2]int][]int64{{1, 1}: {now}}
	e.later(100)
	e.connect(1)
	e.sync()
	e.want(film, true, 1)
	e.want(film2, true, 1)
	e.want(ep1, true, 1) // not sent as a second viewing
	e.want(ep2, true, 1)
	e.want(extra, true, 1)
	if p := e.trakt.films[101]; p[0] != now-5100 {
		t.Errorf("sent as watched at %d, want %d", p[0], now-5100)
	}
	if n := e.trakt.count("POST /sync/history/remove"); n != 0 {
		t.Error("the first sync took something off Trakt")
	}
	if st := e.status(1); st.Pulled != 3 || st.Pushed != 1 || st.LastSyncAt == 0 {
		t.Errorf("counts: %+v", st)
	}
	if e.here(2, film2) {
		t.Error("bob got ann's marks")
	}
	// Nothing changed: nothing more is sent, and the lists are not read again.
	reads := e.trakt.count("GET /sync/watched")
	e.sync()
	e.sync()
	if n := e.trakt.count("POST /sync/history"); n != 1 {
		t.Errorf("sent %d times", n)
	}
	if n := e.trakt.count("GET /sync/watched"); n > reads+4 { // once more after our own change
		t.Errorf("read the lists %d times more", n-reads)
	}
}

func TestLaterChangesGoBothWays(t *testing.T) {
	e := newEnv(t)
	now := db.Now()
	e.trakt.films[101] = []int64{now - 9000}
	e.connect(1)
	e.sync()
	e.want(film, true, 1)

	e.later(1000)
	e.unmark(film) // unmarked here, still there: taken off
	e.mark(ep2, 0) // shown first on the DVD, sent by its aired number
	e.sync()
	e.want(film, false, 0)
	e.want(ep2, true, 1)
	e.sync()

	e.later(1000)
	e.trakt.with(func() { e.trakt.films[101] = []int64{db.Now()}; delete(e.trakt.shows, 202) })
	e.sync() // watched again there, and an episode taken off there
	e.want(film, true, 1)
	e.want(ep2, false, 0)
	e.sync()
	e.want(film, true, 1)
	e.want(ep2, false, 0)
}

func TestTakenOffThereButWatchedAgainHere(t *testing.T) {
	e := newEnv(t)
	e.trakt.films[101] = []int64{db.Now() - 9000}
	e.connect(1)
	e.sync()
	e.later(1000)
	e.play()
	e.trakt.with(func() { delete(e.trakt.films, 101) })
	e.sync()
	e.want(film, true, 1)
}

func TestWatchedAgainThereAfterUnmarkingHere(t *testing.T) {
	e := newEnv(t)
	e.trakt.films[101] = []int64{db.Now() - 9000}
	e.connect(1)
	e.sync()
	e.later(1000)
	e.unmark(film)
	e.later(500)
	e.trakt.with(func() { e.trakt.films[101] = append(e.trakt.films[101], db.Now()) })
	e.sync()
	e.want(film, true, 2)
	if e.trakt.count("POST /sync/history/remove") != 0 {
		t.Error("taken off all the same")
	}
}

func TestWatchedAgainHereIsAnotherViewing(t *testing.T) {
	e := newEnv(t)
	e.trakt.films[101] = []int64{db.Now() - 9000}
	e.connect(1)
	e.sync()
	e.later(1000)
	e.play()
	e.sync()
	e.sync()
	e.want(film, true, 2)
}

func TestTitleTraktNeverTookStaysMarked(t *testing.T) {
	e := newEnv(t)
	e.connect(1)
	e.sync()
	e.trakt.instead["/sync/history"] = func(w http.ResponseWriter, _ *http.Request) bool {
		_, _ = w.Write([]byte(`{"added":{"movies":0},"not_found":{"movies":[{"ids":{"tmdb":101}}]}}`))
		return true
	}
	e.mark(film, 0)
	e.sync()
	for range 3 {
		e.later(1000)
		e.trakt.with(func() {})
		e.sync()
	}
	if !e.here(1, film) || e.trakt.count("POST /sync/history") != 1 {
		t.Errorf("watched %v, sent %d times", e.here(1, film), e.trakt.count("POST /sync/history"))
	}
}

func TestLostReplyIsNotASecondViewing(t *testing.T) {
	e := newEnv(t)
	e.connect(1)
	e.sync()
	e.mark(film, 0)
	first := true
	e.trakt.instead["/sync/history"] = func(w http.ResponseWriter, r *http.Request) bool {
		if first {
			first = false
			e.trakt.change([]byte(e.trakt.bodies[len(e.trakt.bodies)-1]), false)
			w.WriteHeader(502)
			return true
		}
		return false
	}
	if err := e.svc.Push(e.ctx, 1); err == nil {
		t.Fatal("no error")
	}
	if err := e.svc.Push(e.ctx, 1); err != nil {
		t.Fatal(err)
	}
	e.want(film, true, 1)
}

func TestOutageLosesNothing(t *testing.T) {
	e := newEnv(t)
	e.connect(1)
	e.sync()
	down := true
	for _, p := range []string{"/sync/history", "/sync/history/remove", "/sync/last_activities"} {
		e.trakt.instead[p] = func(w http.ResponseWriter, _ *http.Request) bool {
			if down {
				w.WriteHeader(503)
			}
			return down
		}
	}
	e.mark(film, 0)
	_ = e.svc.Push(e.ctx, 1)
	e.later(5000)
	e.mark(ep1, 0)
	_ = e.svc.Task(e.ctx)
	if st := e.status(1); st.Error == "" || st.Pushed != 0 {
		t.Errorf("%+v", st)
	}
	down = false
	if err := e.svc.Task(e.ctx); err != nil {
		t.Fatal(err)
	}
	e.want(film, true, 1)
	e.want(ep1, true, 1)
}

func TestDoubtfulAnswersUnmarkNothing(t *testing.T) {
	e := newEnv(t)
	now := db.Now()
	e.trakt.films[101], e.trakt.films[103], e.trakt.films[999] = []int64{now - 100}, []int64{now - 100}, []int64{now - 100}
	e.trakt.shows[202] = map[[2]int][]int64{{1, 1}: {now - 100}, {0, 1}: {now - 100}}
	e.connect(1)
	e.sync()
	e.later(1000)

	// A page short of what it said there was.
	short := func(w http.ResponseWriter, _ *http.Request) bool {
		w.Header().Set("X-Pagination-Page-Count", "1")
		w.Header().Set("X-Pagination-Item-Count", "3")
		_, _ = w.Write([]byte(`[]`))
		return true
	}
	e.trakt.instead["/sync/watched/movies"] = short
	e.trakt.with(func() {})
	e.sync()
	e.want(film, true, 1)
	// A failure half-way applies nothing.
	e.trakt.instead["/sync/watched/movies"] = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Query().Get("page") == "2" {
			w.WriteHeader(500)
			return true
		}
		return false
	}
	e.trakt.with(func() { delete(e.trakt.shows, 202) })
	if err := e.svc.Sync(e.ctx, 1); err == nil {
		t.Error("no error")
	}
	e.want(ep1, true, 0)
	delete(e.trakt.instead, "/sync/watched/movies")
	// Specials left out of the list, but in the history of the series.
	e.trakt.with(func() {
		e.trakt.shows[202] = map[[2]int][]int64{{1, 2}: {now - 1100}, {0, 1}: {now - 1100}}
		e.trakt.hidden[[2]int64{202, 0}] = true
	})
	e.sync()
	e.want(ep1, false, 0)
	e.want(extra, true, 1)
	// A series without its episodes says nothing about them.
	e.later(1000)
	e.trakt.instead["/sync/watched/shows"] = func(w http.ResponseWriter, _ *http.Request) bool {
		w.Header().Set("X-Pagination-Page-Count", "1")
		w.Header().Set("X-Pagination-Item-Count", "1")
		_, _ = w.Write([]byte(`[{"show":{"ids":{"trakt":202,"tvdb":202}}}]`))
		return true
	}
	e.trakt.with(func() {})
	e.sync()
	e.want(ep2, true, 1)
	// Nor does a list with no page count, until it ends in an empty page.
	delete(e.trakt.instead, "/sync/watched/shows")
	e.trakt.with(func() { e.trakt.noCount = true; delete(e.trakt.films, 101) })
	e.sync()
	e.want(film, false, 0)
	e.want(film2, true, 1)
}

func TestAddedLaterPicksUpItsHistory(t *testing.T) {
	e := newEnv(t)
	e.trakt.films[555] = []int64{db.Now() - 500}
	e.connect(1)
	e.sync()
	e.exec(`INSERT INTO media_items (id, media_type, title, tmdb_id, added_at, updated_at) VALUES (9, 'movie', 'New', 555, 1, 1)`)
	e.sync() // Trakt says that nothing has changed
	if !e.here(1, watched.Ref{ItemID: 9}) {
		t.Error("not picked up")
	}
}

func TestDisconnecting(t *testing.T) {
	e := newEnv(t)
	e.trakt.films[101] = []int64{db.Now() - 500}
	e.connect(1)
	e.sync()
	if err := e.svc.Unlink(e.ctx, 2); !errors.Is(err, ErrNotLinked) {
		t.Errorf("bob: %v", err)
	}
	if err := e.svc.Unlink(e.ctx, 1); err != nil {
		t.Fatal(err)
	}
	if e.status(1) != nil || !e.here(1, film) || e.trakt.count("POST /oauth/revoke") != 1 {
		t.Error("not disconnected, or marks lost, or Trakt not told")
	}
	n := len(e.trakt.calls)
	e.unmark(film)
	_ = e.svc.Push(e.ctx, 1)
	_ = e.svc.Sync(e.ctx, 1)
	if len(e.trakt.calls) != n {
		t.Error("still talking to Trakt")
	}
	// A deleted account takes its link with it.
	e.connect(1)
	e.sync()
	e.exec(`DELETE FROM users WHERE id = 1`)
	var left int
	if err := e.db.QueryRow(`SELECT (SELECT COUNT(*) FROM trakt_links) + (SELECT COUNT(*) FROM trakt_marks)`).Scan(&left); err != nil || left != 0 {
		t.Errorf("%d rows left, %v", left, err)
	}
}

func TestSwitchedOff(t *testing.T) {
	e := newEnv(t)
	e.connect(1)
	if err := e.svc.Settings.Set(e.ctx, SettingsKey, Settings{Off: true}); err != nil {
		t.Fatal(err)
	}
	n := len(e.trakt.calls)
	e.mark(film, 0)
	e.sync()
	_ = e.svc.Task(e.ctx)
	if len(e.trakt.calls) != n {
		t.Error("still talking to Trakt")
	}
}

func TestSendingWithNothingToSendIsSilent(t *testing.T) {
	e := newEnv(t)
	e.trakt.films[101] = []int64{db.Now() - 500}
	e.connect(1)
	e.sync()
	n := len(e.trakt.calls)
	if err := e.svc.Push(e.ctx, 1); err != nil || len(e.trakt.calls) != n {
		t.Errorf("%v, asked %v", err, e.trakt.calls[n:])
	}
}

func TestNoTokensInErrors(t *testing.T) {
	e := newEnv(t)
	e.connect(1)
	e.svc.Client.API = "http://127.0.0.1:1"
	err := e.svc.Sync(e.ctx, 1)
	if !errors.Is(err, ErrUnavailable) || strings.Contains(err.Error(), "token") || strings.Contains(err.Error(), "127.0.0.1") {
		t.Errorf("%v", err)
	}
}

func TestAChangeHereIsSentSoonAfter(t *testing.T) {
	e := newEnv(t)
	e.connect(1)
	e.sync()
	ctx, stop := context.WithCancel(e.ctx)
	defer stop()
	go e.svc.Run(ctx)
	time.Sleep(100 * time.Millisecond) // for it to be listening
	e.mark(film, 0)
	for end := time.Now().Add(settle + 5*time.Second); time.Now().Before(end) && e.trakt.count("POST /sync/history") == 0; {
		time.Sleep(50 * time.Millisecond)
	}
	e.want(film, true, 1)
}
