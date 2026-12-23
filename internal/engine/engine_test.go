package engine

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/download"
	"github.com/usersaynoso/marrow/internal/events"
	"github.com/usersaynoso/marrow/internal/indexer"
	"github.com/usersaynoso/marrow/internal/library"
	"github.com/usersaynoso/marrow/internal/scoring"
	"github.com/usersaynoso/marrow/internal/secrets"
	"github.com/usersaynoso/marrow/internal/settings"
)

type fakeIndexer struct {
	mu      sync.Mutex
	results []indexer.Result
	err     error
	queries []indexer.Query
}

func (f *fakeIndexer) Protocol() string           { return indexer.Torrent }
func (f *fakeIndexer) Test(context.Context) error { return f.err }
func (f *fakeIndexer) Search(_ context.Context, q indexer.Query) ([]indexer.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queries = append(f.queries, q)
	return append([]indexer.Result(nil), f.results...), f.err
}
func (f *fakeIndexer) Download(_ context.Context, link string) ([]byte, string, error) {
	return nil, "magnet:?xt=urn:btih:" + strings.Repeat("a", 40) + "&dn=" + link, nil
}

type fakeClient struct {
	mu      sync.Mutex
	added   []download.AddRequest
	items   map[string]*download.Item
	removed []string
}

func (f *fakeClient) Protocol() string           { return "torrent" }
func (f *fakeClient) Test(context.Context) error { return nil }
func (f *fakeClient) Add(_ context.Context, r download.AddRequest) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.added = append(f.added, r)
	id := "id-" + r.Title
	f.items[id] = &download.Item{ID: id, Name: r.Title, State: download.StateDownloading}
	return id, nil
}
func (f *fakeClient) Items(context.Context) ([]download.Item, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []download.Item
	for _, it := range f.items {
		out = append(out, *it)
	}
	return out, nil
}
func (f *fakeClient) Remove(_ context.Context, id string, _ bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removed = append(f.removed, id)
	delete(f.items, id)
	return nil
}
func (f *fakeClient) set(id string, fn func(*download.Item)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f.items[id])
}

type rig struct {
	t   *testing.T
	e   *Engine
	ix  *fakeIndexer
	cl  *fakeClient
	now time.Time
	mu  sync.Mutex
}

func (r *rig) clock() time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.now
}

func (r *rig) advance(d time.Duration) {
	r.mu.Lock()
	r.now = r.now.Add(d)
	r.mu.Unlock()
}

func newRig(t *testing.T) *rig {
	t.Helper()
	d, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	hub := events.NewHub()
	presets := &scoring.Store{DB: d}
	if err := presets.EnsureBuiltins(ctx); err != nil {
		t.Fatal(err)
	}
	lib := &library.Service{DB: d, Hub: hub, Log: log}
	e := New(d, secrets.NewWithKey(make([]byte, 32)), settings.New(d), hub, log, presets, lib)
	r := &rig{t: t, e: e, ix: &fakeIndexer{}, cl: &fakeClient{items: map[string]*download.Item{}}, now: time.Now()}
	e.Now = r.clock
	e.NewIndexer = func(indexer.Config) (indexer.Indexer, error) { return r.ix, nil }
	e.NewClient = func(download.Config) (download.Client, error) { return r.cl, nil }
	r.exec(`INSERT INTO indexers (name, protocol, url, rate_limit_rpm) VALUES ('Fake', 'torznab', 'http://x', 0)`)
	r.exec(`INSERT INTO download_clients (name, kind) VALUES ('FakeClient', 'qbittorrent')`)
	r.exec(`INSERT INTO remote_path_mappings (download_client_id, client_path, local_path) VALUES (1, '/downloads', '/mnt/dl')`)
	return r
}

func (r *rig) exec(q string, args ...any) int64 {
	r.t.Helper()
	res, err := r.e.DB.ExecContext(context.Background(), q, args...)
	if err != nil {
		r.t.Fatalf("%s: %v", q, err)
	}
	id, _ := res.LastInsertId()
	return id
}

func (r *rig) one(q string, args ...any) string {
	r.t.Helper()
	var v any
	if err := r.e.DB.QueryRowContext(context.Background(), q, args...).Scan(&v); err != nil {
		r.t.Fatalf("%s: %v", q, err)
	}
	switch t := v.(type) {
	case []byte:
		return string(t)
	case nil:
		return ""
	}
	return strings.TrimSpace(strings.Trim(strings.ReplaceAll(strings.ReplaceAll(sprint(v), "\n", " "), "\t", " "), " "))
}

func sprint(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case int64:
		return itoa(t)
	case float64:
		return itoa(int64(t))
	}
	return ""
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	if neg {
		b = append([]byte{'-'}, b...)
	}
	return string(b)
}

func (r *rig) presetID(name string) int64 {
	var id int64
	if err := r.e.DB.QueryRowContext(context.Background(), `SELECT id FROM presets WHERE name = ?`, name).Scan(&id); err != nil {
		r.t.Fatal(err)
	}
	return id
}

func (r *rig) movie() int64 {
	now := db.Now()
	return r.exec(`INSERT INTO media_items (media_type, tmdb_id, imdb_id, title, year, runtime_seconds, release_date, original_language, preset_id, status, added_at, updated_at, aliases_json) VALUES ('movie', 603, 'tt0133093', 'The Matrix', 1999, 7200, '1999-03-31', 'en', ?, 'wanted', ?, ?, '[]')`,
		r.presetID("1080p - Smallest File"), now, now)
}

func res(title string, gb float64, seeders int) indexer.Result {
	s := seeders
	return indexer.Result{Title: title, GUID: "guid-" + title, DownloadURL: "http://x/" + title, Protocol: indexer.Torrent, SizeBytes: int64(gb * (1 << 30)), Seeders: &s, Published: time.Now().Add(-48 * time.Hour)}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestMovieGrabRespectsRateCapAndRecovers(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	id := r.movie()
	// 2 hours at 3 GB/hour caps the file at 6 GiB.
	r.ix.results = []indexer.Result{
		res("The.Matrix.1999.1080p.BluRay.x264-BIG", 9.5, 80),
		res("The.Matrix.1999.1080p.WEB-DL.x264-MID", 5.5, 60),
		res("The.Matrix.1999.1080p.WEBRip.x265-SMALL", 2.2, 40),
		res("The.Matrix.Reloaded.2003.1080p.WEB-DL.x264-GRP", 3, 50),
		res("The.Matrix.1999.CAM.x264-BAD", 1.2, 500),
		res("The.Matrix.S01E01.1080p.WEB-DL.x264-TV", 1.5, 50),
	}
	completed := make(chan int64, 4)
	r.e.OnCompleted = func(_ context.Context, q int64) { completed <- q }

	cands, _, err := r.e.Candidates(ctx, Target{ItemID: id})
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 4 {
		t.Fatalf("want 4 matching candidates (sequel and TV dropped), got %d", len(cands))
	}
	for _, c := range cands {
		big := strings.Contains(c.Title, "BIG")
		cam := strings.Contains(c.Title, "CAM")
		if (big || cam) == c.Decision.Accepted {
			t.Errorf("%s: accepted=%v rejections=%v", c.Title, c.Decision.Accepted, c.Decision.Rejections)
		}
		if big && c.Decision.MaxBytes != 6<<30 {
			t.Errorf("rate cap: got %d, want %d", c.Decision.MaxBytes, int64(6<<30))
		}
	}

	out, err := r.e.SearchItem(ctx, id, false)
	if err != nil || len(out.Grabbed) != 1 {
		t.Fatalf("search: %v %+v", err, out)
	}
	first := out.Grabbed[0]
	if strings.Contains(first, "BIG") || strings.Contains(first, "CAM") {
		t.Fatalf("grabbed a rejected release: %s", first)
	}
	if got := r.one(`SELECT status FROM media_items WHERE id = ?`, id); got != "downloading" {
		t.Errorf("item status %q", got)
	}
	if r.cl.added[0].Category != "marrow" || !strings.HasPrefix(r.cl.added[0].Magnet, "magnet:") {
		t.Errorf("add request wrong: %+v", r.cl.added[0])
	}
	// A second trigger must not grab again.
	if out, _ := r.e.SearchItem(ctx, id, false); len(out.Grabbed) != 0 || out.Note != "already downloading" {
		t.Errorf("double grab: %+v", out)
	}

	// The client reports a failure: blocklist it and grab the other one.
	r.cl.set("id-"+first, func(it *download.Item) { it.State, it.Error = download.StateFailed, "bad data" })
	if err := r.e.PollQueue(ctx); err != nil {
		t.Fatal(err)
	}
	// The grab is recorded after the client has the release, on another
	// goroutine: wait for the record, not just for the client.
	waitFor(t, "the replacement grab", func() bool {
		return r.one(`SELECT COUNT(*) FROM grab_history WHERE event = 'grabbed'`) == "2"
	})
	second := r.cl.added[1].Title
	if second == first || strings.Contains(second, "BIG") {
		t.Fatalf("replacement was %s", second)
	}
	if got := r.one(`SELECT COUNT(*) FROM blocklist WHERE release_title = ?`, first); got != "1" {
		t.Errorf("blocklist rows: %s", got)
	}
	if len(r.cl.removed) != 1 {
		t.Errorf("failed download was not removed from the client")
	}

	// Progress, then completion with a mapped path.
	r.cl.set("id-"+second, func(it *download.Item) { it.Progress = 0.5 })
	_ = r.e.PollQueue(ctx)
	if got := r.one(`SELECT CAST(progress * 100 AS INTEGER) FROM queue_items WHERE release_title = ?`, second); got != "50" {
		t.Errorf("progress %s", got)
	}
	r.cl.set("id-"+second, func(it *download.Item) { it.State, it.OutputPath = download.StateCompleted, "/downloads/film" })
	_ = r.e.PollQueue(ctx)
	select {
	case <-completed:
	case <-time.After(time.Second):
		t.Fatal("OnCompleted not called")
	}
	if got := r.one(`SELECT status || '|' || output_path FROM queue_items WHERE release_title = ?`, second); got != "completed|/mnt/dl/film" {
		t.Errorf("completed row: %s", got)
	}
	if got := r.one(`SELECT GROUP_CONCAT(event) FROM (SELECT event FROM grab_history ORDER BY id)`); got != "grabbed,failed,grabbed" {
		t.Errorf("history: %s", got)
	}
}

func TestStallRecovery(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	id := r.movie()
	r.ix.results = []indexer.Result{res("The.Matrix.1999.1080p.WEB-DL.x264-ONE", 4, 30)}
	if out, err := r.e.SearchItem(ctx, id, false); err != nil || len(out.Grabbed) != 1 {
		t.Fatalf("%v %+v", err, out)
	}
	key := "id-The.Matrix.1999.1080p.WEB-DL.x264-ONE"
	r.cl.set(key, func(it *download.Item) { it.Stalled = true })
	_ = r.e.PollQueue(ctx)
	if got := r.one(`SELECT status FROM queue_items`); got != "stalled" {
		t.Fatalf("status %q", got)
	}
	// Data arriving clears the stall.
	r.cl.set(key, func(it *download.Item) { it.Progress = 0.2 })
	_ = r.e.PollQueue(ctx)
	if got := r.one(`SELECT status || '|' || COALESCE(stalled_since, 0) FROM queue_items`); got != "downloading|0" {
		t.Fatalf("after progress: %q", got)
	}
	_ = r.e.PollQueue(ctx) // stalls again at the same progress
	r.advance(5 * time.Hour)
	_ = r.e.PollQueue(ctx)
	if got := r.one(`SELECT status FROM queue_items`); got != "stalled" {
		t.Fatalf("should still be waiting at 5 hours: %q", got)
	}
	r.advance(2 * time.Hour)
	_ = r.e.PollQueue(ctx)
	if got := r.one(`SELECT status FROM queue_items`); got != "failed" {
		t.Fatalf("should have given up after 6 hours: %q", got)
	}
	if got := r.one(`SELECT COUNT(*) FROM blocklist`); got != "1" {
		t.Errorf("stalled release not blocklisted")
	}
	// The only release is now blocked: the replacement search finds nothing.
	time.Sleep(50 * time.Millisecond)
	cands, _, _ := r.e.Candidates(ctx, Target{ItemID: id})
	if len(cands) != 1 || cands[0].Decision.Accepted || !cands[0].Blocked {
		t.Errorf("blocklisted release should be shown but refused: %+v", cands)
	}
}

func (r *rig) series(packsFirst bool) (int64, []int64) {
	now := db.Now()
	id := r.exec(`INSERT INTO media_items (media_type, tmdb_id, tvdb_id, title, year, runtime_seconds, original_language, preset_id, status, season_packs_first, added_at, updated_at, aliases_json) VALUES ('tv', 1396, 81189, 'Breaking Bad', 2008, 2700, 'en', ?, 'wanted', ?, ?, ?, '["BrBa"]')`,
		r.presetID("1080p - Smallest File"), packsFirst, now, now)
	sid := r.exec(`INSERT INTO seasons (media_item_id, season_number) VALUES (?, 1)`, id)
	var eps []int64
	for n := 1; n <= 3; n++ {
		eps = append(eps, r.exec(`INSERT INTO episodes (media_item_id, season_id, season_number, episode_number, air_date, runtime_seconds, status) VALUES (?, ?, 1, ?, '2008-01-20', 2700, 'wanted')`, id, sid, n))
	}
	return id, eps
}

func TestSeasonPackThenEpisodes(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	id, eps := r.series(false)
	// Three 45 minute episodes at 3 GB/hour: 6.75 GiB for the pack.
	r.ix.results = []indexer.Result{
		res("Breaking.Bad.S01.1080p.BluRay.x264-HUGE", 20, 90),
		res("Breaking.Bad.S01.1080p.WEB-DL.x264-PACK", 6, 70),
		res("Breaking.Bad.S01E01.1080p.WEB-DL.x264-EP", 2, 70),
		res("Breaking.Bad.S02.1080p.WEB-DL.x264-OTHER", 6, 70),
	}
	out, err := r.e.SearchItem(ctx, id, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Grabbed) != 1 || !strings.Contains(out.Grabbed[0], "PACK") {
		t.Fatalf("want the pack, got %+v", out)
	}
	if q := r.ix.queries[0]; q.Season == nil || *q.Season != 1 || q.Episode != nil || q.TVDBID != 81189 {
		t.Errorf("pack query wrong: %+v", q)
	}
	if got := r.one(`SELECT episode_ids FROM queue_items`); got != jsonIDs(eps) {
		t.Errorf("queue covers %s, want %s", got, jsonIDs(eps))
	}
	// Everything is in the queue: nothing more to do.
	if out, _ := r.e.SearchItem(ctx, id, false); len(out.Grabbed) != 0 {
		t.Errorf("grabbed again: %+v", out)
	}
}

func TestEpisodeSearchAndFeed(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	id, eps := r.series(false)
	// Only episode 2 is wanted, so no pack search.
	r.exec(`UPDATE episodes SET monitored = 0 WHERE id IN (?, ?)`, eps[0], eps[2])
	r.ix.results = []indexer.Result{
		res("Breaking.Bad.S01E02.1080p.WEB-DL.x264-EP", 1.5, 70),
		res("Breaking.Bad.S01E03.1080p.WEB-DL.x264-EP", 1.5, 70),
		res("Breaking.Bad.S01E02.720p.HDTV.x264-LOW", 0.5, 70),
	}
	out, err := r.e.SearchItem(ctx, id, false)
	if err != nil || len(out.Grabbed) != 1 || !strings.Contains(out.Grabbed[0], "S01E02.1080p") {
		t.Fatalf("%v %+v", err, out)
	}
	if q := r.ix.queries[0]; q.Episode == nil || *q.Episode != 2 {
		t.Errorf("episode query wrong: %+v", q)
	}

	// The feed: episode 3 becomes monitored and turns up in RSS under an alias.
	r.exec(`UPDATE episodes SET monitored = 1 WHERE id = ?`, eps[2])
	r.ix.results = []indexer.Result{
		res("BrBa.S01E03.1080p.WEB-DL.x264-RSS", 1.4, 70),
		res("BrBa.S01E02.1080p.WEB-DL.x264-RSS", 1.4, 70), // already downloading
		res("Some.Other.Show.S01E03.1080p.WEB-DL.x264-RSS", 1.4, 70),
	}
	if err := r.e.RSSSync(ctx); err != nil {
		t.Fatal(err)
	}
	if got := r.one(`SELECT COUNT(*) FROM queue_items`); got != "2" {
		t.Fatalf("queue rows: %s", got)
	}
	if got := r.one(`SELECT release_title FROM queue_items ORDER BY id DESC LIMIT 1`); got != "BrBa.S01E03.1080p.WEB-DL.x264-RSS" {
		t.Errorf("feed grabbed %s", got)
	}
	if got := r.one(`SELECT last_rss_guid FROM indexers`); got != "guid-BrBa.S01E03.1080p.WEB-DL.x264-RSS" {
		t.Errorf("rss cursor: %s", got)
	}
	// Not due again straight away.
	before := len(r.ix.queries)
	_ = r.e.RSSSync(ctx)
	if len(r.ix.queries) != before {
		t.Error("feed read again before its interval")
	}
}

func TestIndexerBackoffAndNoIndexers(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	id := r.movie()
	r.ix.err = &indexer.RateLimited{RetryAfter: 30 * time.Minute}
	out, err := r.e.SearchItem(ctx, id, false)
	if err != nil || len(out.Warnings) != 1 {
		t.Fatalf("%v %+v", err, out)
	}
	if got := r.one(`SELECT failure_count FROM indexers`); got != "1" {
		t.Errorf("failure count %s", got)
	}
	r.ix.err = nil
	r.ix.results = []indexer.Result{res("The.Matrix.1999.1080p.WEB-DL.x264-OK", 4, 30)}
	if out, _ := r.e.SearchItem(ctx, id, true); len(out.Grabbed) != 0 {
		t.Error("the indexer should be backing off")
	}
	r.advance(31 * time.Minute)
	if out, _ := r.e.SearchItem(ctx, id, false); len(out.Grabbed) != 1 {
		t.Errorf("after the backoff: %+v", out)
	}
	if got := r.one(`SELECT failure_count || '|' || COALESCE(backoff_until, 0) FROM indexers`); got != "0|0" {
		t.Errorf("backoff not cleared: %s", got)
	}
	r.exec(`UPDATE indexers SET enabled = 0`)
	if _, _, err := r.e.Candidates(ctx, Target{ItemID: id}); !errors.Is(err, ErrNoIndexers) {
		t.Errorf("want ErrNoIndexers, got %v", err)
	}
}

func TestRSSDue(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) int64 { return now.Add(-d).Unix() }
	cases := []struct {
		ir   IndexerRow
		want bool
	}{
		{IndexerRow{}, true},
		{IndexerRow{LastRSSAt: ago(10 * time.Minute), RSSMinutes: 20}, false},
		{IndexerRow{LastRSSAt: ago(21 * time.Minute), RSSMinutes: 20}, true},
		{IndexerRow{LastRSSAt: ago(3 * time.Minute), RSSMinutes: 1}, false}, // floor of 5 minutes
		{IndexerRow{LastRSSAt: ago(30 * time.Minute), RSSMinutes: 5, Cron: "0 * * * *"}, true},
		{IndexerRow{LastRSSAt: ago(30 * time.Minute), RSSMinutes: 5, Cron: "0 3 * * *"}, false},
	}
	for i, c := range cases {
		if got := rssDue(c.ir, now); got != c.want {
			t.Errorf("case %d: got %v", i, got)
		}
	}
}

func TestBucket(t *testing.T) {
	b := &bucket{}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	// 4 a minute: a burst of one, then a 15 second wait the context cuts short.
	if err := b.wait(ctx, 4); err != nil {
		t.Fatal(err)
	}
	if err := b.wait(ctx, 4); err == nil {
		t.Error("second request should have had to wait")
	}
	if err := (&bucket{}).wait(context.Background(), 0); err != nil {
		t.Error("0 means unlimited")
	}
}
