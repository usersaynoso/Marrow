package importer

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/usersaynoso/marrow/internal/db"
)

// keepFileHistory writes the file service's history to the database, as the
// engine does in the real program.
func (e *env) keepFileHistory() {
	e.files.History = func(_ context.Context, event string, itemID int64, episodeIDs []int64, title string, size int64, details map[string]any) {
		ids, _ := json.Marshal(episodeIDs)
		d, _ := json.Marshal(details)
		e.exec(`INSERT INTO grab_history (media_item_id, episode_ids, event, release_title, size_bytes, details, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`, itemID, string(ids), event, title, size, string(d), db.Now())
	}
}

func (e *env) fileHistory(itemID int64) (out []string) {
	rows, _ := e.db.Rows(e.ctx, `SELECT event || '|' || release_title || '|' || json_array_length(episode_ids) || '|' || json_extract(details, '$.reason') AS s FROM grab_history WHERE media_item_id = ? ORDER BY id`, itemID)
	for _, r := range rows {
		out = append(out, fmt.Sprint(r["s"]))
	}
	return
}

// A copy that makes way for another leaves one entry saying which kind of
// replacement it was.
func TestReplacedFilesShowInHistory(t *testing.T) {
	e := newEnv(t)
	e.keepFileHistory()
	e.svc.Smaller = func(_ context.Context, _ int64, fresh, held int64) bool { return fresh*2 < held }
	id := e.movie("Alien", 1979, 0)
	bring := func(name string, size int, force bool) {
		t.Helper()
		q := e.enqueue(id, name, e.download(name, map[string]int{name + ".mkv": size}), "torrent", "")
		if err := e.svc.Import(e.ctx, q, force); err != nil {
			t.Fatal(err)
		}
	}
	bring("Alien.1979.720p.WEB-DL-A", 1000, false)
	bring("Alien.1979.1080p.WEB-DL-B", 3000, false)
	bring("Alien.1979.1080p.WEB-DL-C", 1000, false)
	bring("Alien.1979.720p.WEB-DL-D", 1000, true)
	want := []string{
		"trashed|Alien.1979.720p.WEB-DL-A|0|replaced by a better copy",
		"trashed|Alien.1979.1080p.WEB-DL-B|0|replaced by a smaller copy of the same quality",
		"trashed|Alien.1979.1080p.WEB-DL-C|0|replaced by a copy imported by hand",
	}
	if got := e.fileHistory(id); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("history:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// One file with two episodes has two rows in the library but is one file:
// however it goes, that is one entry naming both episodes.
func TestAFileWithTwoEpisodesIsOneHistoryEntry(t *testing.T) {
	for _, how := range []string{"title removed", "one row deleted, then the check", "gone from disk"} {
		e := newEnv(t)
		e.keepFileHistory()
		id, eps := e.series("Show", 2020, map[int][]string{1: {"One", "Two"}})
		const name = "Show.S01E01E02.1080p.WEB-DL-A"
		q := e.enqueue(id, name, e.download("s", map[string]int{name + ".mkv": 1000}), "torrent", fmt.Sprintf("[%d,%d]", eps[[2]int{1, 1}], eps[[2]int{1, 2}]))
		_ = e.svc.Import(e.ctx, q, false)
		var n, fid int64
		_ = e.db.QueryRowContext(e.ctx, `SELECT COUNT(*), MIN(id) FROM media_files WHERE media_item_id = ?`, id).Scan(&n, &fid)
		if n != 2 {
			t.Fatalf("%d library rows, want one for each episode", n)
		}
		// Something else in the folder shows the disk is there.
		if err := os.WriteFile(filepath.Join(e.root, "other.txt"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		reason := "deleted"
		switch how {
		case "title removed":
			reason = "removed with its title"
			if err := e.files.DeleteItemFiles(e.ctx, id); err != nil {
				t.Fatal(err)
			}
		case "gone from disk":
			reason = "gone from disk, but not deleted in Marrow"
			if err := os.RemoveAll(filepath.Join(e.root, "Show (2020)")); err != nil {
				t.Fatal(err)
			}
		default:
			if err := e.files.Trash(e.ctx, fid, "deleted"); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := e.files.Verify(e.ctx); err != nil {
			t.Fatal(err)
		}
		_ = e.db.QueryRowContext(e.ctx, `SELECT COUNT(*) FROM media_files WHERE media_item_id = ?`, id).Scan(&n)
		if got := e.fileHistory(id); n != 0 || len(got) != 1 || got[0] != "deleted|"+name+"|2|"+reason {
			t.Errorf("%s: %d rows left, history %v", how, n, got)
		}
	}
}

// The same file in the trash is still one file: put back, it belongs to both
// episodes again, and each step of its way is one entry naming both.
func TestAFileWithTwoEpisodesIsOneFileInTheTrash(t *testing.T) {
	for _, checked := range []bool{false, true} {
		e := newEnv(t)
		e.keepFileHistory()
		id, eps := e.series("Show", 2020, map[int][]string{1: {"One", "Two", "Three"}})
		one, two := eps[[2]int{1, 1}], eps[[2]int{1, 2}]
		const name = "Show.S01E01E02.1080p.WEB-DL-A"
		q := e.enqueue(id, name, e.download("s", map[string]int{name + ".mkv": 1000}), "torrent", fmt.Sprintf("[%d,%d]", one, two))
		_ = e.svc.Import(e.ctx, q, false)
		// Something else in the folder shows the disk is there.
		if err := os.WriteFile(filepath.Join(e.root, "other.txt"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		var want []string
		step := func(event, reason string) {
			t.Helper()
			want = append(want, event+"|"+name+"|2|"+reason)
			if got := e.fileHistory(id); strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Fatalf("checked %v, history:\n%s\nwant:\n%s", checked, strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
		}
		held := func() string {
			var s string
			_ = e.db.QueryRowContext(e.ctx, `SELECT COALESCE(group_concat(episode_id), '') FROM (SELECT episode_id FROM media_files WHERE media_item_id = ? ORDER BY episode_id)`, id).Scan(&s)
			return s
		}
		both := fmt.Sprintf("%d,%d", one, two)
		// remove deletes the file through its first row. The check, which runs
		// every 15 minutes, may or may not drop the second before what follows.
		remove := func() int64 {
			t.Helper()
			var fid int64
			_ = e.db.QueryRowContext(e.ctx, `SELECT MIN(id) FROM media_files WHERE media_item_id = ?`, id).Scan(&fid)
			if err := e.files.Trash(e.ctx, fid, "deleted"); err != nil {
				t.Fatal(err)
			}
			if checked {
				if _, err := e.files.Verify(e.ctx); err != nil {
					t.Fatal(err)
				}
			}
			trash, _ := e.files.TrashList(e.ctx)
			if len(trash) != 1 {
				t.Fatalf("one file is %d entries in the trash", len(trash))
			}
			step("deleted", "deleted")
			return trash[0].ID
		}
		restore := func(trashID int64) {
			t.Helper()
			if _, err := e.files.Restore(e.ctx, trashID); err != nil {
				t.Fatal(err)
			}
			step("restored", "put back from the trash")
			if held() != both {
				t.Fatalf("checked %v: after the restore the file is held by %s, want %s", checked, held(), both)
			}
		}

		restore(remove())
		if err := e.files.Purge(e.ctx, remove()); err != nil {
			t.Fatal(err)
		}
		step("purged", "deleted from the trash")

		// Again, with its time in the trash running out.
		if _, err := e.files.Verify(e.ctx); err != nil {
			t.Fatal(err)
		}
		q = e.enqueue(id, name, e.download("s2", map[string]int{name + ".mkv": 1000}), "torrent", fmt.Sprintf("[%d,%d]", one, two))
		_ = e.svc.Import(e.ctx, q, false)
		trashID := remove()
		e.exec(`UPDATE trash SET expires_at = 1 WHERE id = ?`, trashID)
		if err := e.files.PurgeExpired(e.ctx); err != nil {
			t.Fatal(err)
		}
		step("purged", "its time in the trash was up")
	}
}

// An episode that has another copy by now keeps it: the restored file goes
// back to the rest, and the history names only those.
func TestRestoringATwoEpisodeFileLeavesANewerCopyAlone(t *testing.T) {
	e := newEnv(t)
	e.keepFileHistory()
	id, eps := e.series("Show", 2020, map[int][]string{1: {"One", "Two"}})
	one, two := eps[[2]int{1, 1}], eps[[2]int{1, 2}]
	const name = "Show.S01E01E02.1080p.WEB-DL-A"
	_ = e.svc.Import(e.ctx, e.enqueue(id, name, e.download("s", map[string]int{name + ".mkv": 1000}), "torrent", fmt.Sprintf("[%d,%d]", one, two)), false)
	if err := e.files.DeleteItemFiles(e.ctx, id); err != nil {
		t.Fatal(err)
	}
	const newer = "Show.S01E02.1080p.WEB-DL-B"
	_ = e.svc.Import(e.ctx, e.enqueue(id, newer, e.download("n", map[string]int{newer + ".mkv": 1000}), "torrent", fmt.Sprintf("[%d]", two)), false)
	trash, _ := e.files.TrashList(e.ctx)
	if len(trash) != 1 {
		t.Fatalf("trash: %+v", trash)
	}
	if _, err := e.files.Restore(e.ctx, trash[0].ID); err != nil {
		t.Fatal(err)
	}
	rows, _ := e.db.Rows(e.ctx, `SELECT episode_id, release_title FROM media_files WHERE media_item_id = ? ORDER BY episode_id`, id)
	if len(rows) != 2 || rows[0]["release_title"] != name || rows[1]["release_title"] != newer {
		t.Errorf("files: %+v", rows)
	}
	if got := e.fileHistory(id); got[len(got)-1] != "restored|"+name+"|1|put back from the trash" {
		t.Errorf("history: %v", got)
	}
}
