package api

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/usersaynoso/marrow/internal/auth"
	"github.com/usersaynoso/marrow/internal/mediafiles"
)

// Every way a file leaves the library, or comes back, shows in its title's
// history, once, saying why and by whom.
func TestFilesLeavingTheLibraryShowInHistory(t *testing.T) {
	e := newEnv(t)
	e.setup()
	ctx := context.Background()
	dir := filepath.ToSlash(t.TempDir())
	var local int64
	_ = e.app.DB.QueryRowContext(ctx, `SELECT id FROM storage_backends WHERE kind = 'local'`).Scan(&local)
	film := func(title string) int64 {
		return e.insert(`INSERT INTO media_items (media_type, title, monitored, storage_backend_id, root_path, added_at, updated_at) VALUES ('movie', ?, 0, ?, ?, 1, 1)`, title, local, dir)
	}
	item := film("One")
	path := func(release string) string { return dir + "/One/" + release + ".mkv" }
	file := func(item int64, release string) int64 {
		_ = os.MkdirAll(filepath.Dir(path(release)), 0o755)
		if err := os.WriteFile(path(release), []byte("film"), 0o644); err != nil {
			t.Fatal(err)
		}
		e.insert(`INSERT INTO grab_history (media_item_id, event, release_title, guid, created_at) VALUES (?, 'grabbed', ?, 'g', 1)`, item, release)
		e.insert(`INSERT INTO grab_history (media_item_id, event, release_title, created_at) VALUES (?, 'imported', ?, 1)`, item, release)
		return e.insert(`INSERT INTO media_files (media_item_id, storage_backend_id, storage_key, size_bytes, release_title, created_at) VALUES (?, ?, ?, 4, ?, 1)`, item, local, path(release), release)
	}
	type row struct {
		Event    string         `json:"event"`
		Title    string         `json:"release_title"`
		Size     int64          `json:"size_bytes"`
		Details  map[string]any `json:"details"`
		CanBlock bool           `json:"can_block"`
		Gone     bool           `json:"gone"`
		InTrash  bool           `json:"in_trash"`
	}
	history := func(item int64) (rows []row) {
		t.Helper()
		r := e.do("GET", fmt.Sprintf("/api/v1/history?item=%d", item), nil, nil)
		if r.code != 200 {
			t.Fatalf("history: %d %s", r.code, r.body)
		}
		r.json(t, &rows)
		return
	}
	seen := len(history(item))
	// expect checks that one entry was added, and which.
	expect := func(event, title, reason, by string) row {
		t.Helper()
		rows := history(item)
		if len(rows) != seen+1 {
			t.Fatalf("%s: %d new entries, want 1: %+v", event, len(rows)-seen, rows)
		}
		seen++
		h := rows[0]
		got, _ := h.Details["by"].(string)
		if h.Event != event || h.Title != title || h.Size != 4 || h.Details["reason"] != reason || got != by {
			t.Errorf("entry: %+v, want %s of %s: %s by %q", h, event, title, reason, by)
		}
		return h
	}
	call := func(c *testEnv, method, p string, code int) {
		t.Helper()
		if r := c.do(method, "/api/v1/"+p, nil, nil); r.code != code {
			t.Fatalf("%s %s: %d %s", method, p, r.code, r.body)
		}
	}
	gone := func(release string) bool {
		for _, h := range history(item) {
			if h.Event == "imported" && h.Title == release {
				return h.Gone
			}
		}
		t.Fatalf("no import of %s", release)
		return false
	}
	inTrash := func() string {
		var id int64
		_ = e.app.DB.QueryRowContext(ctx, `SELECT MAX(id) FROM trash`).Scan(&id)
		return fmt.Sprintf("trash/%d", id)
	}
	ed := e.as(auth.RoleEditor)

	a, b := file(item, "Copy.A"), file(item, "Copy.B")
	seen = len(history(item))
	if gone("Copy.A") {
		t.Error("a file that is there is called gone")
	}
	// The editor deletes one, and the admin the other with its release blocked.
	call(ed, "DELETE", fmt.Sprintf("files/%d", a), 204)
	h := expect("deleted", "Copy.A", "deleted", "user-editor")
	if !h.InTrash || h.Details["trash_until"] == nil || h.Details["blocked"] != nil || !h.CanBlock || !gone("Copy.A") || gone("Copy.B") {
		t.Errorf("plain delete: %+v", h)
	}
	first := inTrash()
	call(e, "DELETE", fmt.Sprintf("files/%d?blocklist=true", b), 204)
	if h := expect("deleted", "Copy.B", "deleted", "admin"); h.Details["blocked"] != true {
		t.Errorf("delete and block: %+v", h)
	}
	call(e, "DELETE", inTrash(), 204)
	expect("purged", "Copy.B", "deleted from the trash", "admin")
	// Its deletion no longer says the file can be put back; Copy A's does.
	if rows := history(item); rows[1].Title != "Copy.B" || rows[1].InTrash || rows[2].Title != "Copy.A" || !rows[2].InTrash {
		t.Errorf("after the purge: %+v", rows[:3])
	}
	call(ed, "POST", first+"/restore", 200)
	expect("restored", "Copy.A", "put back from the trash", "user-editor")
	if rows := history(item); rows[3].Title != "Copy.A" || rows[3].Event != "deleted" || rows[3].InTrash {
		t.Errorf("after the restore: %+v", rows[3])
	}
	if gone("Copy.A") {
		t.Error("a restored file is still called gone")
	}

	// Emptying the trash, and its time running out.
	drop := func(release string) {
		t.Helper()
		call(e, "DELETE", fmt.Sprintf("files/%d", file(item, release)), 204)
		seen = len(history(item))
	}
	drop("Copy.C")
	call(e, "DELETE", "trash", 200)
	expect("purged", "Copy.C", "the trash was emptied", "admin")
	drop("Copy.D")
	e.insert(`UPDATE trash SET expires_at = 1`)
	if err := e.app.Files.PurgeExpired(ctx); err != nil {
		t.Fatal(err)
	}
	expect("purged", "Copy.D", "its time in the trash was up", "")

	// Deleted in a file manager, and noticed by the check.
	file(item, "Copy.E")
	seen = len(history(item))
	if err := os.Remove(path("Copy.E")); err != nil {
		t.Fatal(err)
	}
	if n, err := e.app.Files.Verify(ctx); n != 1 || err != nil {
		t.Fatalf("check: %d %v", n, err)
	}
	expect("deleted", "Copy.E", "gone from disk, but not deleted in Marrow", "")

	// With the trash switched off there is no date to give.
	if err := e.app.Files.SaveConfig(ctx, mediafiles.Config{TrashDays: 0}); err != nil {
		t.Fatal(err)
	}
	f := file(item, "Copy.F")
	seen = len(history(item))
	call(e, "DELETE", fmt.Sprintf("files/%d", f), 204)
	if h := expect("deleted", "Copy.F", "deleted", "admin"); h.Details["trash_until"] != nil {
		t.Errorf("no trash: %+v", h)
	}

	// Files removed with their title are recorded, and as ever the title's
	// history goes when the title does. The trash can still be emptied.
	if err := e.app.Files.SaveConfig(ctx, mediafiles.DefaultConfig()); err != nil {
		t.Fatal(err)
	}
	two := film("Two")
	file(two, "Two.A")
	if err := e.srv.deleteItemFiles(ctx, two); err != nil {
		t.Fatal(err)
	}
	if h := history(two)[0]; h.Event != "deleted" || h.Details["reason"] != "removed with its title" {
		t.Errorf("removed with its title: %+v", h)
	}
	call(e, "DELETE", fmt.Sprintf("library/%d?delete_files=1", two), 204)
	if left := history(two); len(left) != 0 {
		t.Errorf("history of a removed title: %+v", left)
	}
	call(e, "DELETE", "trash", 200)
	if r := e.do("GET", "/api/v1/history?event=purged&q=Two", nil, nil); strings.TrimSpace(string(r.body)) != "[]" {
		t.Errorf("an entry for a title that is gone: %s", r.body)
	}
}
