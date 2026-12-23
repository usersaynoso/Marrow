package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"testing"

	"github.com/usersaynoso/marrow/internal/auth"
	"github.com/usersaynoso/marrow/internal/download"
)

// remote is a download client that can be told to pause, resume and reorder.
type remote struct {
	did     []string
	removed []string
	fail    error
}

func (c *remote) Protocol() string                                         { return "usenet" }
func (c *remote) Test(context.Context) error                               { return nil }
func (c *remote) Add(context.Context, download.AddRequest) (string, error) { return "", nil }
func (c *remote) Items(context.Context) ([]download.Item, error)           { return nil, nil }
func (c *remote) Remove(_ context.Context, id string, _ bool) error {
	c.removed = append(c.removed, id)
	return nil
}
func (c *remote) Pause(_ context.Context, id string) error  { return c.note("pause " + id) }
func (c *remote) Resume(_ context.Context, id string) error { return c.note("resume " + id) }
func (c *remote) Move(_ context.Context, id string, top bool) error {
	if top {
		return c.note("top " + id)
	}
	return c.note("bottom " + id)
}
func (c *remote) note(s string) error {
	if c.fail != nil {
		return c.fail
	}
	c.did = append(c.did, s)
	return nil
}

func TestQueueControl(t *testing.T) {
	e := newEnv(t)
	e.setup()
	ctx := context.Background()
	cl := &remote{}
	e.app.Engine.NewClient = func(download.Config) (download.Client, error) { return cl, nil }
	res, err := e.app.DB.ExecContext(ctx, `INSERT INTO download_clients (name, kind) VALUES ('NZBGet', 'nzbget')`)
	if err != nil {
		t.Fatal(err)
	}
	client, _ := res.LastInsertId()
	res, err = e.app.DB.ExecContext(ctx, `INSERT INTO queue_items (download_client_id, client_item_id, release_title, protocol, status, added_at, updated_at) VALUES (?, '4711', 'Some.Release', 'usenet', 'downloading', 1, 1)`, client)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	path := "/api/v1/queue/" + strconv.FormatInt(id, 10) + "/control"

	// Someone who may only watch or request cannot touch a download.
	for _, role := range []auth.Role{auth.RoleViewer, auth.RoleRequester} {
		if r := e.as(role).do("POST", path, map[string]any{"action": "pause"}, nil); r.code != http.StatusForbidden {
			t.Errorf("%s paused a download: %d", role, r.code)
		}
	}
	ed := e.as(auth.RoleEditor)
	type row struct {
		Paused   bool   `json:"paused"`
		Status   string `json:"status"`
		ClientID *int64 `json:"client_id"`
	}
	queue := func() row {
		var rows []row
		ed.do("GET", "/api/v1/queue", nil, nil).json(t, &rows)
		if len(rows) != 1 {
			t.Fatalf("queue: %+v", rows)
		}
		return rows[0]
	}
	if q := queue(); q.Paused || q.ClientID == nil || *q.ClientID != client {
		t.Fatalf("before: %+v", q)
	}
	for _, a := range []string{"pause", "top", "bottom"} {
		if r := ed.do("POST", path, map[string]any{"action": a}, nil); r.code != http.StatusNoContent {
			t.Fatalf("%s: %d %s", a, r.code, r.body)
		}
	}
	if q := queue(); !q.Paused || q.Status != "queued" {
		t.Fatalf("after pause: %+v", q)
	}
	if r := ed.do("POST", path, map[string]any{"action": "resume"}, nil); r.code != http.StatusNoContent {
		t.Fatalf("resume: %d %s", r.code, r.body)
	}
	if q := queue(); q.Paused {
		t.Fatalf("after resume: %+v", q)
	}
	if len(cl.did) != 4 || cl.did[0] != "pause 4711" || cl.did[1] != "top 4711" || cl.did[2] != "bottom 4711" || cl.did[3] != "resume 4711" {
		t.Errorf("the client was asked %v", cl.did)
	}

	// Nonsense is refused, and so is a download that is not there.
	if r := ed.do("POST", path, map[string]any{"action": "explode"}, nil); r.code != http.StatusConflict {
		t.Errorf("an unknown action: %d", r.code)
	}
	if r := ed.do("POST", "/api/v1/queue/9999/control", map[string]any{"action": "pause"}, nil); r.code != http.StatusConflict {
		t.Errorf("a missing download: %d", r.code)
	}
	// The client saying no is the client's fault, not the request's.
	cl.fail = errors.New("connection refused")
	if r := ed.do("POST", path, map[string]any{"action": "pause"}, nil); r.code != http.StatusBadGateway {
		t.Errorf("a client that refuses: %d %s", r.code, r.body)
	}
}
