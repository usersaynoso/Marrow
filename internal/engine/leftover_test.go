package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/usersaynoso/marrow/internal/download"
	"github.com/usersaynoso/marrow/internal/indexer"
)

// leavingClient stands for a client that keeps a finished job's folder when
// the job is removed (NZBGet, rTorrent).
type leavingClient struct{ *fakeClient }

func (leavingClient) LeavesData() bool { return true }

// After an import, with "remove completed downloads" on, nothing of the job
// is left in the download folder.
func TestImportedJobFolderIsCleared(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	r.e.NewClient = func(download.Config) (download.Client, error) { return leavingClient{r.cl}, nil }
	local := filepath.Join(t.TempDir(), "dl")
	job := filepath.Join(local, "The.Matrix.1999.1080p.WEB-DL.x264-ONE")
	if err := os.MkdirAll(job, 0o755); err != nil {
		t.Fatal(err)
	}
	r.exec(`UPDATE remote_path_mappings SET local_path = ?`, local)
	cfg := r.e.Config(ctx)
	cfg.RemoveCompleted = true
	if err := r.e.Settings.Set(ctx, SettingsKey, cfg); err != nil {
		t.Fatal(err)
	}
	id := r.movie()
	r.ix.results = []indexer.Result{res("The.Matrix.1999.1080p.WEB-DL.x264-ONE", 4, 30)}
	if out, err := r.e.SearchItem(ctx, id, false); err != nil || len(out.Grabbed) != 1 {
		t.Fatalf("%v %+v", err, out)
	}
	key := "id-The.Matrix.1999.1080p.WEB-DL.x264-ONE"
	r.cl.set(key, func(it *download.Item) {
		it.State, it.OutputPath = download.StateCompleted, "/downloads/The.Matrix.1999.1080p.WEB-DL.x264-ONE"
	})
	if err := r.e.PollQueue(ctx); err != nil {
		t.Fatal(err)
	}
	var q int64
	if err := r.e.DB.QueryRowContext(ctx, `SELECT id FROM queue_items`).Scan(&q); err != nil {
		t.Fatal(err)
	}
	r.e.Imported(ctx, q)
	if len(r.cl.removed) != 1 {
		t.Errorf("the job was not removed from the client")
	}
	if _, err := os.Stat(job); !os.IsNotExist(err) {
		t.Errorf("the job's folder is still in the download folder: %v", err)
	}
	if _, err := os.Stat(local); err != nil {
		t.Errorf("the download folder itself was removed: %v", err)
	}
}
