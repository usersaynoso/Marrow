package engine

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/usersaynoso/marrow/internal/download"
)

// ctlClient is a fake client that can also pause, resume and reorder.
type ctlClient struct {
	*fakeClient
	did  []string
	fail error
}

func (c *ctlClient) set(id, state, did string) error {
	if c.fail != nil {
		return c.fail
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.did = append(c.did, did+" "+id)
	if it := c.items[id]; it != nil && state != "" {
		it.State = state
	}
	return nil
}

func (c *ctlClient) Pause(_ context.Context, id string) error {
	return c.set(id, download.StatePaused, "pause")
}
func (c *ctlClient) Resume(_ context.Context, id string) error {
	return c.set(id, download.StateDownloading, "resume")
}
func (c *ctlClient) Move(_ context.Context, id string, top bool) error {
	if top {
		return c.set(id, "", "top")
	}
	return c.set(id, "", "bottom")
}

func TestControlQueueItem(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	cl := &ctlClient{fakeClient: r.cl}
	r.e.NewClient = func(download.Config) (download.Client, error) { return cl, nil }
	item := r.movie()
	now := r.clock().Unix()
	r.cl.items["h1"] = &download.Item{ID: "h1", Name: "The.Matrix", State: download.StateDownloading, Progress: 0.2}
	id := r.exec(`INSERT INTO queue_items (media_item_id, download_client_id, client_item_id, release_title, status, progress, added_at, updated_at) VALUES (?, 1, 'h1', 'The.Matrix', 'downloading', 0.2, ?, ?)`, item, now, now)
	state := func() string { return r.one(`SELECT status || ' ' || paused FROM queue_items WHERE id = ?`, id) }

	// Pause shows at once, and the next poll agrees with it.
	if err := r.e.ControlQueueItem(ctx, id, ActionPause); err != nil {
		t.Fatal(err)
	}
	if state() != "queued 1" {
		t.Fatalf("after pause: %s", state())
	}
	_ = r.e.PollQueue(ctx)
	if state() != "queued 1" {
		t.Fatalf("after pause and a poll: %s", state())
	}
	if err := r.e.ControlQueueItem(ctx, id, ActionResume); err != nil {
		t.Fatal(err)
	}
	if got := r.one(`SELECT paused FROM queue_items WHERE id = ?`, id); got != "0" {
		t.Fatalf("after resume: paused = %s", got)
	}
	_ = r.e.PollQueue(ctx)
	if state() != "downloading 0" {
		t.Fatalf("after resume and a poll: %s", state())
	}
	for _, a := range []string{ActionTop, ActionBottom} {
		if err := r.e.ControlQueueItem(ctx, id, a); err != nil {
			t.Fatal(err)
		}
	}
	if want := []string{"pause h1", "resume h1", "top h1", "bottom h1"}; !reflect.DeepEqual(cl.did, want) {
		t.Errorf("the client was asked %v", cl.did)
	}

	// A download paused in the client itself is noticed too.
	r.cl.items["h1"].State = download.StatePaused
	_ = r.e.PollQueue(ctx)
	if state() != "queued 1" {
		t.Fatalf("paused in the client: %s", state())
	}

	// What the client refuses is reported, with its name, and nothing changes.
	cl.fail = errors.New("no")
	err := r.e.ControlQueueItem(ctx, id, ActionResume)
	if err == nil || !strings.Contains(err.Error(), "FakeClient") || state() != "queued 1" {
		t.Errorf("a refusal: %v, %s", err, state())
	}
	cl.fail = nil

	if err := r.e.ControlQueueItem(ctx, id, "explode"); !errors.Is(err, ErrNoControl) {
		t.Errorf("an unknown action: %v", err)
	}
	if err := r.e.ControlQueueItem(ctx, 9999, ActionPause); !errors.Is(err, ErrNoControl) {
		t.Errorf("a download that is not there: %v", err)
	}
	// Once it has finished there is nothing to pause.
	r.exec(`UPDATE queue_items SET status = 'completed' WHERE id = ?`, id)
	if err := r.e.ControlQueueItem(ctx, id, ActionPause); !errors.Is(err, ErrNoControl) {
		t.Errorf("a finished download: %v", err)
	}
}

// A watch folder cannot pause anything: say so instead of pretending.
func TestControlNeedsACapableClient(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	item := r.movie()
	now := r.clock().Unix()
	id := r.exec(`INSERT INTO queue_items (media_item_id, download_client_id, client_item_id, release_title, status, added_at, updated_at) VALUES (?, 1, 'h1', 'The.Matrix', 'queued', ?, ?)`, item, now, now)
	err := r.e.ControlQueueItem(ctx, id, ActionPause)
	if !errors.Is(err, ErrNoControl) || !strings.Contains(err.Error(), "watch folder") {
		t.Errorf("a client with no controls: %v", err)
	}
}
