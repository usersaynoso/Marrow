package api

import (
	"context"
	"net/http"
	"testing"

	"github.com/usersaynoso/marrow/internal/auth"
)

// A queue row outlives its download client: the queue still answers, the job's
// name stays text even when it is all digits (an NZBGet id), and the kind is null.
func TestQueueRowWithoutItsClient(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	res, err := e.app.DB.ExecContext(ctx, `INSERT INTO download_clients (name, kind) VALUES ('Old NZBGet', 'nzbget')`)
	if err != nil {
		t.Fatal(err)
	}
	client, _ := res.LastInsertId()
	if _, err := e.app.DB.ExecContext(ctx, `INSERT INTO queue_items (download_client_id, client_item_id, release_title, protocol, added_at, updated_at) VALUES (?, '4711', 'Some.Release', 'usenet', 1, 1)`, client); err != nil {
		t.Fatal(err)
	}
	type row struct {
		ClientItem any     `json:"client_item_id"`
		ClientKind *string `json:"client_kind"`
	}
	var queue []row
	ed := e.as(auth.RoleEditor)
	ed.do("GET", "/api/v1/queue", nil, nil).json(t, &queue)
	if len(queue) != 1 || queue[0].ClientItem != "4711" || queue[0].ClientKind == nil || *queue[0].ClientKind != "nzbget" {
		t.Fatalf("queue with its client: %+v", queue)
	}

	if _, err := e.app.DB.ExecContext(ctx, `DELETE FROM download_clients WHERE id = ?`, client); err != nil {
		t.Fatal(err)
	}
	queue = nil
	r := ed.do("GET", "/api/v1/queue", nil, nil)
	if r.code != http.StatusOK {
		t.Fatalf("queue after its client was deleted: %d %s", r.code, r.body)
	}
	r.json(t, &queue)
	if len(queue) != 1 || queue[0].ClientItem != "4711" || queue[0].ClientKind != nil {
		t.Fatalf("queue without its client: %+v", queue)
	}
}
