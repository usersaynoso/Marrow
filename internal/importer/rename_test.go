package importer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func (e *env) scheme(preset, custom string) {
	e.exec(`DELETE FROM root_folders`)
	e.exec(`INSERT INTO root_folders (storage_backend_id, path, media_type, naming_preset, naming_template) VALUES (?, ?, 'movie', ?, ?)`, e.local, filepath.ToSlash(e.root), preset, custom)
}

// Files already in the library can be brought into line with the naming
// scheme chosen for their folder, and their subtitles go with them.
func TestRenamingTheLibraryToMatchTheScheme(t *testing.T) {
	e := newEnv(t)
	e.scheme("plex_clean", "")
	heat := e.movie("Heat", 1995, 0)
	_ = e.svc.Import(e.ctx, e.enqueue(heat, "Heat.1995.1080p.BluRay.x264-GRP", e.download("h", map[string]int{
		"Heat.1995.1080p.BluRay.x264-GRP.mkv":    1000,
		"Heat.1995.1080p.BluRay.x264-GRP.en.srt": 0,
	}), "usenet", ""), false)
	show, eps := e.series("Fargo", 2014, map[int][]string{1: {"The Crocodile's Dilemma", "The Rooster Prince"}})
	_ = e.svc.Import(e.ctx, e.enqueue(show, "Fargo.S01E01.1080p.BluRay.x265-GRP", e.download("f", map[string]int{"Fargo.S01E01.1080p.BluRay.x265-GRP.mkv": 1000}), "usenet", "["+itoa(eps[[2]int{1, 1}])+"]"), false)
	before := append(e.keys(heat), e.keys(show)...)
	if len(before) != 2 {
		t.Fatalf("imports: %v", before)
	}

	// Named by the scheme they were imported under: nothing to do.
	if plan, err := e.files.RenamePlan(e.ctx, 0); err != nil || len(plan) != 0 {
		t.Fatalf("freshly imported files should need no renaming: %+v %v", plan, err)
	}

	// The scheme changes. Both files are now out of line, and say so.
	e.scheme("minimal", "")
	plan, err := e.files.RenamePlan(e.ctx, 0)
	if err != nil || len(plan) != 2 {
		t.Fatalf("plan: %+v %v", plan, err)
	}
	if len(e.keys(heat)) != 1 || e.keys(heat)[0] != before[0] {
		t.Fatal("looking at the plan changed something")
	}
	res, err := e.files.RenameAll(e.ctx, 0)
	if err != nil || res.Renamed != 2 || len(res.Failed) != 0 {
		t.Fatalf("rename: %+v %v", res, err)
	}
	if got := e.keys(heat); len(got) != 1 || got[0] != "Heat (1995)/Heat (1995).mkv" {
		t.Fatalf("film: %v", got)
	}
	if got := e.keys(show); len(got) != 1 || got[0] != "Fargo/Season 01/Fargo - S01E01.mkv" {
		t.Fatalf("episode: %v", got)
	}
	for _, p := range []string{"Heat (1995)/Heat (1995).mkv", "Heat (1995)/Heat (1995).en.srt", "Fargo/Season 01/Fargo - S01E01.mkv"} {
		if !exists(filepath.Join(e.root, filepath.FromSlash(p))) {
			t.Errorf("%s is not on disk", p)
		}
	}
	for _, old := range before {
		if exists(filepath.Join(e.root, filepath.FromSlash(old))) {
			t.Errorf("%s was left behind", old)
		}
	}
	// The series folder changed its name; the empty old one is tidied away.
	if exists(filepath.Join(e.root, "Fargo (2014)")) {
		t.Error("the old, empty series folder was left behind")
	}
	var sub string
	_ = e.db.QueryRowContext(e.ctx, `SELECT storage_key FROM subtitle_tracks WHERE storage_key != ''`).Scan(&sub)
	if !strings.HasSuffix(sub, "/Heat (1995)/Heat (1995).en.srt") {
		t.Errorf("subtitle recorded at %q", sub)
	}
	var folder string
	_ = e.db.QueryRowContext(e.ctx, `SELECT folder FROM media_items WHERE id = ?`, show).Scan(&folder)
	if folder != "Fargo" {
		t.Errorf("series folder recorded as %q", folder)
	}
	// Done once, there is nothing left to do.
	if plan, _ := e.files.RenamePlan(e.ctx, 0); len(plan) != 0 {
		t.Fatalf("renaming twice should change nothing more: %+v", plan)
	}

	// "Keep release names" keeps whatever name a file has now.
	e.scheme("original", "")
	if plan, _ := e.files.RenamePlan(e.ctx, 0); len(plan) != 0 {
		for _, p := range plan {
			if filepath.Base(p.From) != filepath.Base(p.To) {
				t.Fatalf("a scheme that keeps names renamed %s to %s", p.From, p.To)
			}
		}
	}
}

func TestRenamingNeverWritesOverAnotherFile(t *testing.T) {
	e := newEnv(t)
	e.scheme("plex_clean", "")
	heat := e.movie("Heat", 1995, 0)
	_ = e.svc.Import(e.ctx, e.enqueue(heat, "Heat.1995.1080p.BluRay.x264-GRP", e.download("h", map[string]int{"Heat.1995.1080p.BluRay.x264-GRP.mkv": 1000}), "usenet", ""), false)
	alien := e.movie("Alien", 1979, 0)
	_ = e.svc.Import(e.ctx, e.enqueue(alien, "Alien.1979.1080p.WEB-DL-A", e.download("a", map[string]int{"Alien.1979.1080p.WEB-DL-A.mkv": 1000}), "usenet", ""), false)
	old := e.keys(heat)[0]
	// Something of the owner's already sits where Heat would go.
	theirs := filepath.Join(e.root, "Heat (1995)", "Heat (1995).mkv")
	if err := os.WriteFile(theirs, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	// And a file kept outside its library folder is not Marrow's to rename.
	e.exec(`UPDATE media_files SET storage_key = '/somewhere/else/Alien.mkv' WHERE media_item_id = ?`, alien)
	e.scheme("minimal", "")
	res, err := e.files.RenameAll(e.ctx, 0)
	if err != nil || res.Renamed != 0 || len(res.Failed) != 1 || !strings.Contains(res.Failed[0].Error, "already has the name") {
		t.Fatalf("rename: %+v %v", res, err)
	}
	if got, _ := os.ReadFile(theirs); string(got) != "mine" {
		t.Fatal("the file that was already there was overwritten")
	}
	if e.keys(heat)[0] != old || !exists(filepath.Join(e.root, filepath.FromSlash(old))) {
		t.Fatal("the file that could not be renamed was not left as it was")
	}
	if !strings.HasSuffix(e.keys(alien)[0], "somewhere/else/Alien.mkv") {
		t.Fatal("a file outside its library folder was renamed")
	}
}
