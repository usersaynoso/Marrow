package api

import (
	"context"
	"net/http"
	"testing"

	"github.com/usersaynoso/marrow/internal/auth"
	"github.com/usersaynoso/marrow/internal/download"
)

func TestClearingTheQueue(t *testing.T) {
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
	add := func(status string) {
		for range 2 {
			if _, err := e.app.DB.ExecContext(ctx, `INSERT INTO queue_items (download_client_id, client_item_id, release_title, protocol, status, added_at, updated_at) VALUES (?, '1', 'A.Release', 'usenet', ?, 1, 1)`, client, status); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, s := range []string{"imported", "failed", "downloading", "queued", "completed", "quarantined"} {
		add(s)
	}
	left := func() map[string]int {
		out := map[string]int{}
		rows, _ := e.app.DB.Rows(ctx, `SELECT status, COUNT(*) AS n FROM queue_items GROUP BY status`)
		for _, r := range rows {
			out[r["status"].(string)] = int(r["n"].(int64))
		}
		return out
	}
	if r := e.as(auth.RoleRequester).do("POST", "/api/v1/queue/clear", map[string]any{"failed": true}, nil); r.code != http.StatusForbidden {
		t.Fatalf("a requester cleared the queue: %d", r.code)
	}
	ed := e.as(auth.RoleEditor)
	var out struct{ Removed int }
	// Without the tick, only imported downloads go.
	ed.do("POST", "/api/v1/queue/clear", map[string]any{"failed": false}, nil).json(t, &out)
	if got := left(); out.Removed != 2 || got["imported"] != 0 || got["failed"] != 2 || got["downloading"] != 2 || len(got) != 5 {
		t.Fatalf("removed %d, left %v", out.Removed, got)
	}
	// With it, the failed ones go too. Anything still under way stays.
	add("imported")
	ed.do("POST", "/api/v1/queue/clear", map[string]any{"failed": true}, nil).json(t, &out)
	got := left()
	if out.Removed != 4 || got["imported"] != 0 || got["failed"] != 0 || got["downloading"] != 2 || got["queued"] != 2 || got["completed"] != 2 || got["quarantined"] != 2 {
		t.Fatalf("removed %d, left %v", out.Removed, got)
	}
}

func TestRenameRoutesAreForAdmins(t *testing.T) {
	e := newEnv(t)
	e.setup()
	ed := e.as(auth.RoleEditor)
	if r := ed.do("GET", "/api/v1/library/rename", nil, nil); r.code != http.StatusForbidden {
		t.Fatalf("an editor saw the rename plan: %d", r.code)
	}
	if r := ed.do("POST", "/api/v1/library/rename", map[string]any{}, nil); r.code != http.StatusForbidden {
		t.Fatalf("an editor renamed the library: %d", r.code)
	}
	var plan struct {
		Count  int   `json:"count"`
		Sample []any `json:"sample"`
	}
	r := e.do("GET", "/api/v1/library/rename", nil, nil)
	if r.code != 200 {
		t.Fatalf("plan: %d %s", r.code, r.body)
	}
	r.json(t, &plan)
	if plan.Count != 0 || plan.Sample == nil {
		t.Fatalf("an empty library: %s", r.body)
	}
	var res struct {
		Renamed int   `json:"renamed"`
		Failed  []any `json:"failed"`
	}
	r = e.do("POST", "/api/v1/library/rename", map[string]any{"root": 0}, nil)
	if r.code != 200 {
		t.Fatalf("rename: %d %s", r.code, r.body)
	}
	r.json(t, &res)
	if res.Renamed != 0 || res.Failed == nil {
		t.Fatalf("rename of an empty library: %s", r.body)
	}
}
