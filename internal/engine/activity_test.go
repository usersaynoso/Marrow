package engine

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/download"
	"github.com/usersaynoso/marrow/internal/events"
	"github.com/usersaynoso/marrow/internal/indexer"
)

func (r *rig) queued(item any, clientItem, status string) int64 {
	now := r.clock().Unix()
	return r.exec(`INSERT INTO queue_items (media_item_id, download_client_id, indexer_id, client_item_id, release_title, guid, status, added_at, updated_at) VALUES (?, 1, 1, ?, ?, ?, ?, ?, ?)`, item, clientItem, "Rel."+clientItem, "guid-"+clientItem, status, now, now)
}

func TestControlSeveralDownloads(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	cl := &ctlClient{fakeClient: r.cl}
	r.e.NewClient = func(download.Config) (download.Client, error) { return cl, nil }
	item := r.movie()
	a, b, done := r.queued(item, "a", "downloading"), r.queued(item, "b", "queued"), r.queued(item, "c", "imported")
	res, err := r.e.ControlQueueItems(ctx, []int64{a, b, done, 999}, ActionPause)
	if err != nil || res != (BulkResult{Done: 2, Skipped: 2}) {
		t.Fatalf("pause: %+v %v", res, err)
	}
	// Already paused: the client is not asked again.
	if res, _ = r.e.ControlQueueItems(ctx, []int64{a, b}, ActionPause); res.Done != 0 || len(cl.did) != 2 {
		t.Errorf("pausing twice: %+v, asked %v", res, cl.did)
	}
	if res, _ = r.e.ControlQueueItems(ctx, []int64{a, b}, ActionResume); res.Done != 2 {
		t.Errorf("resume: %+v", res)
	}
	if _, err := r.e.ControlQueueItems(ctx, []int64{a}, ActionTop); !errors.Is(err, ErrNoControl) {
		t.Errorf("moving in bulk: %v", err)
	}
}

// refuser counts how often it is asked, and always refuses.
type refuser struct {
	*fakeClient
	asked int
}

func (c *refuser) Pause(context.Context, string) error      { c.asked++; return errors.New("down") }
func (c *refuser) Resume(context.Context, string) error     { return nil }
func (c *refuser) Move(context.Context, string, bool) error { return nil }

func TestBulkControlGivesUpOnADeadClient(t *testing.T) {
	r := newRig(t)
	cl := &refuser{fakeClient: r.cl}
	r.e.NewClient = func(download.Config) (download.Client, error) { return cl, nil }
	item := r.movie()
	var ids []int64
	for _, n := range []string{"a", "b", "c", "d", "e", "f"} {
		ids = append(ids, r.queued(item, n, "downloading"))
	}
	res, err := r.e.ControlQueueItems(context.Background(), ids, ActionPause)
	if err != nil || res.Failed != 6 || res.Error != "FakeClient: down" || cl.asked != clientGivesUp {
		t.Fatalf("%+v %v, asked %d times", res, err, cl.asked)
	}
}

// Removing several downloads of one title with "look for another" searches
// it once, and does so even when its retry budget is spent.
func TestRemoveSeveralAndLookForAnother(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	item := r.movie()
	var ids []int64
	for _, n := range []string{"a", "b", "c", "d", "e"} {
		ids = append(ids, r.queued(item, n, "downloading"))
	}
	imported := r.queued(item, "z", "imported")
	r.ix.results = []indexer.Result{res("The.Matrix.1999.1080p.WEB-DL.x264-GOOD", 4, 30)}
	got, err := r.e.RemoveQueueItems(ctx, append(ids, imported), true)
	if err != nil || got != (BulkResult{Done: 6}) {
		t.Fatalf("%+v %v", got, err)
	}
	if n := r.one(`SELECT COUNT(*) FROM blocklist`); n != "5" {
		t.Errorf("%s releases blocked, want 5: the imported one is not", n)
	}
	if len(r.cl.removed) != 5 {
		t.Errorf("removed from the client: %v", r.cl.removed)
	}
	waitFor(t, "another release", func() bool {
		return r.one(`SELECT COUNT(*) FROM queue_items WHERE release_title LIKE '%GOOD'`) == "1"
	})
	time.Sleep(50 * time.Millisecond)
	if len(r.ix.queries) != 1 {
		t.Errorf("searched %d times", len(r.ix.queries))
	}
	// Without it they simply go.
	x := r.queued(item, "x", "downloading")
	if got, _ := r.e.RemoveQueueItems(ctx, []int64{x}, false); got.Done != 1 || r.one(`SELECT COUNT(*) FROM queue_items WHERE id = ?`, x) != "0" {
		t.Errorf("plain removal: %+v", got)
	}
}

func TestRetryFailed(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	item := r.movie()
	bad, busy, orphan := r.queued(item, "bad", "failed"), r.queued(item, "busy", "quarantined"), r.queued(nil, "orphan", "failed")
	r.exec(`UPDATE queue_items SET error = 'no seeds' WHERE id = ?`, bad)
	good := res("The.Matrix.1999.1080p.WEB-DL.x264-GOOD", 4, 30)
	again := res("Rel.bad", 4, 90)
	r.ix.results = []indexer.Result{good, again}
	got, err := r.e.RetryFailed(ctx, []int64{bad, busy, orphan})
	if err != nil || got != (BulkResult{Done: 1, Skipped: 2}) {
		t.Fatalf("%+v %v", got, err)
	}
	if r.one(`SELECT COUNT(*) FROM queue_items WHERE id = ?`, bad) != "0" || r.one(`SELECT release_title || '|' || guid || '|' || reason FROM blocklist`) != "Rel.bad|guid-bad|no seeds" {
		t.Error("the failed download should be off the list and its release blocked")
	}
	waitFor(t, "another release", func() bool {
		return r.one(`SELECT COUNT(*) FROM queue_items WHERE release_title = ?`, good.Title) == "1"
	})

	// When nothing comes of it, that is said.
	r.exec(`UPDATE queue_items SET status = 'failed' WHERE release_title = ?`, good.Title)
	r.ix.results = nil
	ch, stop := r.e.Hub.Subscribe(50)
	defer stop()
	id := r.one(`SELECT id FROM queue_items WHERE release_title = ?`, good.Title)
	var n int64
	for _, c := range id {
		n = n*10 + int64(c-'0')
	}
	if got, _ := r.e.RetryFailed(ctx, []int64{n}); got.Done != 1 {
		t.Fatalf("second retry: %+v", got)
	}
	deadline := time.After(3 * time.Second)
	for {
		select {
		case ev := <-ch:
			if note, ok := ev.Data.(events.Notification); ok && note.Title == "Nothing new was grabbed" {
				return
			}
		case <-deadline:
			t.Fatal("nobody was told that nothing was found")
		}
	}
}

func TestQueueSpeedIsRemembered(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	id := r.queued(r.movie(), "h1", "downloading")
	r.cl.items["h1"] = &download.Item{ID: "h1", State: download.StateDownloading, Progress: 0.1, SpeedBps: 500, ETASeconds: 60}
	_ = r.e.PollQueue(ctx)
	if s, ok := r.e.QueueSpeed(id); !ok || s != (Speed{500, 60}) {
		t.Errorf("speed: %+v %v", s, ok)
	}
	r.cl.set("h1", func(it *download.Item) { it.State = download.StatePaused })
	_ = r.e.PollQueue(ctx)
	if _, ok := r.e.QueueSpeed(id); ok {
		t.Error("a paused download still has a speed")
	}
}

func TestBlockFromHistory(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	item := r.movie()
	add := func(event, title, guid string, item any) int64 {
		return r.exec(`INSERT INTO grab_history (media_item_id, indexer_id, event, release_title, guid, created_at) VALUES (?, 1, ?, ?, ?, ?)`, item, event, title, guid, db.Now())
	}
	add("grabbed", "A.Release", "guid-a", item)
	imported := add("imported", "A.Release", "", item)
	adopted := add("imported", "Existing files in Films", "", item)
	gone := add("grabbed", "B.Release", "guid-b", nil)
	if title, err := r.e.BlockFromHistory(ctx, imported); err != nil || title != "A.Release" {
		t.Fatalf("%q %v", title, err)
	}
	if got := r.one(`SELECT media_item_id || '|' || release_title || '|' || guid || '|' || indexer_id FROM blocklist`); got != itoa(item)+"|A.Release|guid-a|1" {
		t.Errorf("blocked: %s", got)
	}
	for _, id := range []int64{adopted, gone, 9999} {
		if _, err := r.e.BlockFromHistory(ctx, id); !errors.Is(err, ErrNotBlockable) {
			t.Errorf("entry %d: %v", id, err)
		}
	}
}

// The side menu's counter lives off the queue events: every way a download
// joins, leaves or changes state has to send one.
func TestQueueEventsCoverEveryChange(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	item := r.movie()
	ch, stop := r.e.Hub.Subscribe(200)
	defer stop()
	expect := func(what, op string, act func()) {
		t.Helper()
		for len(ch) > 0 {
			<-ch
		}
		act()
		for len(ch) > 0 {
			ev := <-ch
			if d, ok := ev.Data.(map[string]any); ok && ev.Topic == events.TopicQueue && d["op"] == op {
				return
			}
		}
		t.Errorf("%s sent no %q event", what, op)
	}
	poll := func() { _ = r.e.PollQueue(ctx) }
	const title = "The.Matrix.1999.1080p.WEB-DL.x264-ONE"
	r.ix.results = []indexer.Result{res(title, 4, 30)}
	expect("a grab", "added", func() { _, _ = r.e.SearchItem(ctx, item, false) })
	state := func(fn func(*download.Item)) func() {
		return func() { r.cl.set("id-"+title, fn); poll() }
	}
	expect("starting", "progress", poll) // queued becomes downloading at the same progress
	expect("stalling", "progress", state(func(it *download.Item) { it.Stalled = true }))
	expect("pausing in the client", "progress", state(func(it *download.Item) { it.State = download.StatePaused }))
	expect("finishing", "completed", state(func(it *download.Item) { it.State = download.StateCompleted }))
	id := int64(1)
	expect("importing", "imported", func() { r.e.Imported(ctx, id) })
	expect("removing", "removed", func() { _ = r.e.RemoveQueueItem(ctx, id, true, false) })
	other := r.queued(item, "x", "downloading")
	expect("failing", "failed", func() { r.e.FailImport(ctx, other, "bad", true) })
}
