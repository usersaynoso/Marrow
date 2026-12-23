package importer

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/usersaynoso/marrow/internal/mediafiles"
)

func (e *env) monitored(itemID int64) bool {
	var on bool
	_ = e.db.QueryRowContext(e.ctx, `SELECT monitored FROM media_items WHERE id = ?`, itemID).Scan(&on)
	return on
}

// A file deleted outside Marrow (in Finder, on the server) is noticed by the
// check, and the title stops counting as available.
func TestFilesDeletedOutsideMarrowAreNoticed(t *testing.T) {
	e := newEnv(t)
	var changed []int64
	e.files.OnChanged = func(_ context.Context, itemID int64) { changed = append(changed, itemID) }
	alien := e.movie("Alien", 1979, 0)
	heat := e.movie("Heat", 1995, 0)
	_ = e.svc.Import(e.ctx, e.enqueue(alien, "Alien.1979.1080p.WEB-DL-A", e.download("a", map[string]int{"Alien.1979.1080p.WEB-DL-A.mkv": 1000}), "torrent", ""), false)
	_ = e.svc.Import(e.ctx, e.enqueue(heat, "Heat.1995.1080p.WEB-DL-A", e.download("h", map[string]int{"Heat.1995.1080p.WEB-DL-A.mkv": 1000}), "torrent", ""), false)
	if len(e.keys(alien)) != 1 || len(e.keys(heat)) != 1 {
		t.Fatalf("imports: %v %v", e.keys(alien), e.keys(heat))
	}

	// Nothing has gone: nothing changes.
	if n, err := e.files.Verify(e.ctx); err != nil || n != 0 {
		t.Fatalf("a clean check dropped %d files: %v", n, err)
	}

	// Alien's folder is deleted by hand.
	if err := os.RemoveAll(filepath.Join(e.root, "Alien (1979)")); err != nil {
		t.Fatal(err)
	}
	changed = nil
	n, err := e.files.Verify(e.ctx)
	if err != nil || n != 1 {
		t.Fatalf("the check dropped %d files, want 1: %v", n, err)
	}
	if len(e.keys(alien)) != 0 {
		t.Fatalf("the deleted file is still in the library: %v", e.keys(alien))
	}
	if len(e.keys(heat)) != 1 {
		t.Fatal("a file that is still there was dropped")
	}
	if len(changed) != 1 || changed[0] != alien {
		t.Errorf("titles told to refresh: %v", changed)
	}
	// Nothing is put in the trash: there is no file to keep.
	if trash, _ := e.files.TrashList(e.ctx); len(trash) != 0 {
		t.Errorf("trash: %+v", trash)
	}
	// By default the title stays monitored, so it is fetched again.
	if !e.monitored(alien) {
		t.Error("the title stopped being monitored without the setting")
	}
}

// With the setting on, a title whose file was deleted is no longer monitored.
func TestDeletedFilesCanStopMonitoring(t *testing.T) {
	e := newEnv(t)
	if err := e.files.SaveConfig(e.ctx, mediafiles.Config{TrashDays: 7, UnmonitorDeleted: true}); err != nil {
		t.Fatal(err)
	}
	alien := e.movie("Alien", 1979, 0)
	heat := e.movie("Heat", 1995, 0)
	_ = e.svc.Import(e.ctx, e.enqueue(alien, "Alien.1979.1080p.WEB-DL-A", e.download("a", map[string]int{"Alien.1979.1080p.WEB-DL-A.mkv": 1000}), "torrent", ""), false)
	_ = e.svc.Import(e.ctx, e.enqueue(heat, "Heat.1995.1080p.WEB-DL-A", e.download("h", map[string]int{"Heat.1995.1080p.WEB-DL-A.mkv": 1000}), "torrent", ""), false)
	_ = os.RemoveAll(filepath.Join(e.root, "Alien (1979)"))
	if n, _ := e.files.Verify(e.ctx); n != 1 {
		t.Fatalf("dropped %d, want 1", n)
	}
	if e.monitored(alien) {
		t.Error("the title is still monitored")
	}
	if !e.monitored(heat) {
		t.Error("a title that kept its file stopped being monitored")
	}

	// An episode: only that episode stops, not the series.
	show, eps := e.series("Severance", 2022, map[int][]string{1: {"Good News About Hell", "Half Loop"}})
	_ = e.svc.Import(e.ctx, e.enqueue(show, "Severance.S01E01.1080p.WEB-DL-A", e.download("s", map[string]int{"Severance.S01E01.1080p.WEB-DL-A.mkv": 1000}), "torrent", itoa(eps[[2]int{1, 1}])), false)
	keys := e.keys(show)
	if len(keys) != 1 {
		t.Fatalf("episode import: %v", keys)
	}
	if err := os.Remove(filepath.Join(e.root, filepath.FromSlash(keys[0]))); err != nil {
		t.Fatal(err)
	}
	if n, _ := e.files.Verify(e.ctx); n != 1 {
		t.Fatalf("dropped %d episode files, want 1", n)
	}
	var one, two bool
	_ = e.db.QueryRowContext(e.ctx, `SELECT monitored FROM episodes WHERE id = ?`, eps[[2]int{1, 1}]).Scan(&one)
	_ = e.db.QueryRowContext(e.ctx, `SELECT monitored FROM episodes WHERE id = ?`, eps[[2]int{1, 2}]).Scan(&two)
	if one || !two || !e.monitored(show) {
		t.Errorf("episode 1 monitored %v, episode 2 %v, series %v", one, two, e.monitored(show))
	}
}

// An unplugged or unmounted disk looks like an empty folder. That must never
// be read as "every file was deleted".
func TestAMissingDiskIsNotAMassDeletion(t *testing.T) {
	e := newEnv(t)
	alien := e.movie("Alien", 1979, 0)
	_ = e.svc.Import(e.ctx, e.enqueue(alien, "Alien.1979.1080p.WEB-DL-A", e.download("a", map[string]int{"Alien.1979.1080p.WEB-DL-A.mkv": 1000}), "torrent", ""), false)

	// The library folder is there but empty.
	away := e.root + ".away"
	if err := os.Rename(e.root, away); err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(e.root, 0o755)
	if n, err := e.files.Verify(e.ctx); err != nil || n != 0 || len(e.keys(alien)) != 1 {
		t.Fatalf("an empty library folder dropped %d files: %v", n, err)
	}
	// The library folder is not there at all.
	_ = os.Remove(e.root)
	if n, err := e.files.Verify(e.ctx); err != nil || n != 0 || len(e.keys(alien)) != 1 {
		t.Fatalf("a missing library folder dropped %d files: %v", n, err)
	}
	// Back again: still nothing to do.
	_ = os.Rename(away, e.root)
	if n, _ := e.files.Verify(e.ctx); n != 0 {
		t.Fatalf("dropped %d files once the disk was back", n)
	}
}
