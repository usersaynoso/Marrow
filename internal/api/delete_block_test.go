package api

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/usersaynoso/marrow/internal/auth"
)

// DELETE /files/{id} blocks the file's release only when asked to, and only
// when Marrow downloaded it.
func TestDeletingAFileCanBlockItsRelease(t *testing.T) {
	e := newEnv(t)
	e.setup()
	ctx := context.Background()
	dir := filepath.ToSlash(t.TempDir())
	exec := func(q string, args ...any) int64 {
		t.Helper()
		r, err := e.app.DB.ExecContext(ctx, q, args...)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := r.LastInsertId()
		return id
	}
	var local int64
	_ = e.app.DB.QueryRowContext(ctx, `SELECT id FROM storage_backends WHERE kind = 'local'`).Scan(&local)
	item := exec(`INSERT INTO media_items (media_type, tmdb_id, title, year, monitored, storage_backend_id, root_path, added_at, updated_at) VALUES ('movie', 1, 'One', 2020, 1, ?, ?, 1, 1)`, local, dir)
	file := func(release string, grabbed bool) int64 {
		key := dir + "/One/" + release + ".mkv"
		_ = os.MkdirAll(filepath.Dir(key), 0o755)
		if err := os.WriteFile(key, []byte("film"), 0o644); err != nil {
			t.Fatal(err)
		}
		if grabbed {
			exec(`INSERT INTO grab_history (media_item_id, event, release_title, guid, created_at) VALUES (?, 'grabbed', ?, ?, 1)`, item, release, "guid-"+release)
		}
		return exec(`INSERT INTO media_files (media_item_id, storage_backend_id, storage_key, size_bytes, release_title, created_at) VALUES (?, ?, ?, 4, ?, 1)`, item, local, key, release)
	}
	blocked, kept, own := file("Blocked", true), file("Kept", true), file("Own", false)

	var detail struct {
		Files []struct {
			ID      int64 `json:"id"`
			Grabbed bool  `json:"grabbed"`
		} `json:"files"`
	}
	e.do("GET", fmt.Sprintf("/api/v1/library/%d", item), nil, nil).json(t, &detail)
	if len(detail.Files) != 3 {
		t.Fatalf("files: %+v", detail.Files)
	}
	for _, f := range detail.Files {
		if f.Grabbed != (f.ID != own) {
			t.Errorf("file %d: grabbed = %v", f.ID, f.Grabbed)
		}
	}

	if r := e.as(auth.RoleViewer).do("DELETE", fmt.Sprintf("/api/v1/files/%d?blocklist=true", blocked), nil, nil); r.code != 403 {
		t.Errorf("viewer: %d", r.code)
	}
	for _, p := range []string{fmt.Sprintf("%d?blocklist=true", blocked), fmt.Sprintf("%d?blocklist=false", kept), fmt.Sprintf("%d?blocklist=true", own)} {
		if r := e.do("DELETE", "/api/v1/files/"+p, nil, nil); r.code != 204 {
			t.Fatalf("delete %s: %d %s", p, r.code, r.body)
		}
	}
	var n int
	var title, guid string
	_ = e.app.DB.QueryRowContext(ctx, `SELECT COUNT(*), MAX(release_title), MAX(guid) FROM blocklist WHERE media_item_id = ?`, item).Scan(&n, &title, &guid)
	if n != 1 || title != "Blocked" || guid != "guid-Blocked" {
		t.Errorf("blocklist: %d rows, %q %q", n, title, guid)
	}
}
