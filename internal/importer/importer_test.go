package importer

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/events"
	"github.com/usersaynoso/marrow/internal/mediafiles"
	"github.com/usersaynoso/marrow/internal/mediainfo"
	"github.com/usersaynoso/marrow/internal/secrets"
	"github.com/usersaynoso/marrow/internal/settings"
	"github.com/usersaynoso/marrow/internal/storage"
	"github.com/usersaynoso/marrow/internal/subtitles"
)

// These tests are CI gate 5: import, recovery and trash.

type fakeQueue struct {
	imported []int64
	failed   map[int64]string
	history  []string
}

func (f *fakeQueue) Imported(_ context.Context, id int64) { f.imported = append(f.imported, id) }
func (f *fakeQueue) FailImport(_ context.Context, id int64, reason string, deleteData bool) {
	if !deleteData {
		panic("a rejected download should be deleted")
	}
	f.failed[id] = reason
}
func (f *fakeQueue) History(_ context.Context, event string, _ int64, _ []int64, _ string, _ int64, _ map[string]any) {
	f.history = append(f.history, event)
}

type env struct {
	t     *testing.T
	ctx   context.Context
	db    *db.DB
	svc   *Service
	files *mediafiles.Service
	store *storage.Manager
	queue *fakeQueue
	root  string // library root on local disk
	dl    string // download folder
	local int64  // local backend id
	probe map[string]*mediainfo.Info
	bad   map[string]bool
}

func newEnv(t *testing.T) *env {
	t.Helper()
	d, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	box := secrets.NewWithKey([]byte(strings.Repeat("k", 32)))
	store := storage.NewManager(d, box)
	if err := store.EnsureLocal(ctx); err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, ctx: ctx, db: d, store: store, queue: &fakeQueue{failed: map[int64]string{}}, probe: map[string]*mediainfo.Info{}, bad: map[string]bool{}}
	_ = d.QueryRowContext(ctx, `SELECT id FROM storage_backends WHERE kind = 'local'`).Scan(&e.local)
	dir := t.TempDir()
	e.root, e.dl = filepath.Join(dir, "library", "Films"), filepath.Join(dir, "downloads")
	_ = os.MkdirAll(e.root, 0o755)
	_ = os.MkdirAll(e.dl, 0o755)
	hub := events.NewHub()
	sets := settings.New(d)
	e.files = &mediafiles.Service{DB: d, Store: store, Settings: sets, Log: log, Hub: hub}
	subs := &subtitles.Service{DB: d, Box: box, Settings: sets, Log: log, Files: e.files}
	e.svc = &Service{DB: d, Log: log, Hub: hub, Store: store, Files: e.files, Queue: e.queue, Subs: subs,
		Tier: func(_ context.Context, _ int64, resolution int, _ string) int { return resolution },
		Probe: func(_ context.Context, src string) (*mediainfo.Info, error) {
			name := filepath.Base(src)
			if e.bad[name] {
				return nil, mediainfo.ErrNotMedia
			}
			if info, ok := e.probe[name]; ok {
				return info, nil
			}
			return nil, mediainfo.ErrNoFFprobe
		}}
	return e
}

func (e *env) exec(q string, args ...any) int64 {
	e.t.Helper()
	res, err := e.db.ExecContext(e.ctx, q, args...)
	if err != nil {
		e.t.Fatalf("%s: %v", q, err)
	}
	id, _ := res.LastInsertId()
	return id
}

func (e *env) movie(title string, year int, runtime int) int64 {
	return e.exec(`INSERT INTO media_items (media_type, tmdb_id, title, year, runtime_seconds, storage_backend_id, root_path, added_at, updated_at) VALUES ('movie', ?, ?, ?, ?, ?, ?, 1, 1)`,
		year*1000+len(title), title, year, runtime, e.local, filepath.ToSlash(e.root))
}

func (e *env) series(title string, year int, episodes map[int][]string) (int64, map[[2]int]int64) {
	id := e.exec(`INSERT INTO media_items (media_type, tmdb_id, tvdb_id, title, year, storage_backend_id, root_path, added_at, updated_at) VALUES ('tv', 77, 88, ?, ?, ?, ?, 1, 1)`, title, year, e.local, filepath.ToSlash(e.root))
	ids := map[[2]int]int64{}
	for season, titles := range episodes {
		sid := e.exec(`INSERT INTO seasons (media_item_id, season_number) VALUES (?, ?)`, id, season)
		for i, t := range titles {
			ids[[2]int{season, i + 1}] = e.exec(`INSERT INTO episodes (media_item_id, season_id, season_number, episode_number, title) VALUES (?, ?, ?, ?, ?)`, id, sid, season, i+1, t)
		}
	}
	return id, ids
}

func (e *env) download(name string, files map[string]int) string {
	dir := filepath.Join(e.dl, name)
	for rel, size := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		data := []byte(strings.Repeat("x", size))
		if strings.HasSuffix(rel, ".srt") {
			data = []byte("1\n00:00:01,000 --> 00:00:02,000\nHello\n")
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			e.t.Fatal(err)
		}
	}
	return dir
}

func (e *env) enqueue(itemID int64, title, path, protocol string, episodeIDs string) int64 {
	if episodeIDs == "" {
		episodeIDs = "[]"
	}
	return e.exec(`INSERT INTO queue_items (media_item_id, episode_ids, release_title, output_path, protocol, status, added_at, updated_at) VALUES (?, ?, ?, ?, ?, 'completed', 1, 1)`, itemID, episodeIDs, title, path, protocol)
}

func (e *env) status(queueID int64) (status, reason string) {
	_ = e.db.QueryRowContext(e.ctx, `SELECT status, quarantine_reason FROM queue_items WHERE id = ?`, queueID).Scan(&status, &reason)
	return
}

func (e *env) keys(itemID int64) []string {
	rows, _ := e.db.Rows(e.ctx, `SELECT storage_key FROM media_files WHERE media_item_id = ? ORDER BY storage_key`, itemID)
	var out []string
	for _, r := range rows {
		out = append(out, strings.TrimPrefix(r["storage_key"].(string), filepath.ToSlash(e.root)+"/"))
	}
	return out
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func TestMovieImportHardlinksAndIgnoresJunk(t *testing.T) {
	e := newEnv(t)
	id := e.movie("Heat", 1995, 10200)
	dl := e.download("Heat.1995.1080p.BluRay.x264-GRP", map[string]int{
		"Heat.1995.1080p.BluRay.x264-GRP.mkv":    5000,
		"Sample/heat-sample.mkv":                 300,
		"Heat.1995.1080p.BluRay.x264-GRP.en.srt": 0,
		"Subs/French.forced.srt":                 0,
		"Heat.nfo":                               10,
		"RARBG.exe":                              10,
	})
	q := e.enqueue(id, "Heat.1995.1080p.BluRay.x264-GRP", dl, "torrent", "")
	if err := e.svc.Import(e.ctx, q, false); err != nil {
		t.Fatal(err)
	}
	if len(e.queue.imported) != 1 || len(e.queue.failed) != 0 {
		t.Fatalf("queue: %+v, status %v", e.queue, func() string { s, r := e.status(q); return s + " " + r }())
	}
	want := "Heat (1995)/Heat (1995) [Bluray-1080p].mkv"
	if got := e.keys(id); len(got) != 1 || got[0] != want {
		t.Fatalf("library files: %v", got)
	}
	lib := filepath.Join(e.root, filepath.FromSlash(want))
	src := filepath.Join(dl, "Heat.1995.1080p.BluRay.x264-GRP.mkv")
	if !storage.SameFile(lib, src) {
		t.Error("the library file is not a hardlink of the download, so the torrent would stop seeding or the data would be doubled")
	}
	if exists(filepath.Join(e.root, "Heat (1995)", "heat-sample.mkv")) || exists(filepath.Join(e.root, "Heat (1995)", "RARBG.exe")) {
		t.Error("junk was imported")
	}
	// Both subtitle files came across, tagged from their names.
	rows, _ := e.db.Rows(e.ctx, `SELECT language, forced, origin, storage_key FROM subtitle_tracks ORDER BY language`)
	if len(rows) != 2 || rows[0]["language"] != "en" || rows[1]["language"] != "fr" || rows[1]["forced"] != int64(1) || rows[0]["origin"] != "sidecar" {
		t.Errorf("subtitles: %+v", rows)
	}
	if !exists(filepath.Join(e.root, "Heat (1995)", "Heat (1995) [Bluray-1080p].en.srt")) {
		t.Error("the subtitle was not stored beside the film")
	}
	var folder string
	var tier, res int
	_ = e.db.QueryRowContext(e.ctx, `SELECT m.folder, f.quality_tier, f.resolution FROM media_items m JOIN media_files f ON f.media_item_id = m.id WHERE m.id = ?`, id).Scan(&folder, &tier, &res)
	if folder != "Heat (1995)" || tier != 1080 || res != 1080 {
		t.Errorf("folder %q tier %d resolution %d", folder, tier, res)
	}
	if len(e.queue.history) != 1 || e.queue.history[0] != "imported" {
		t.Errorf("history: %v", e.queue.history)
	}

	// Importing the same download again changes nothing.
	q2 := e.enqueue(id, "Heat.1995.1080p.BluRay.x264-GRP", dl, "torrent", "")
	if err := e.svc.Import(e.ctx, q2, false); err != nil {
		t.Fatal(err)
	}
	if got := e.keys(id); len(got) != 1 {
		t.Errorf("a repeat import duplicated the file: %v", got)
	}
	if e.queue.history[len(e.queue.history)-1] != "skipped" {
		t.Errorf("history: %v", e.queue.history)
	}
}

func TestFakesSamplesAndArchives(t *testing.T) {
	e := newEnv(t)
	id := e.movie("Dune", 2021, 9300)

	exe := e.enqueue(id, "Dune.2021.1080p.WEB-DL", e.download("fake", map[string]int{"Dune.2021.1080p.exe": 100, "readme.txt": 5}), "torrent", "")
	_ = e.svc.Import(e.ctx, exe, false)
	if r := e.queue.failed[exe]; !strings.Contains(r, "fake release") {
		t.Errorf("an executable-only download: %q", r)
	}

	// A program with a short clip beside it, to pass for a real download.
	e.probe["readme.mkv"] = &mediainfo.Info{Container: "matroska", Duration: 1440, Video: &mediainfo.Video{Codec: "h264", Width: 1920, Height: 1080}}
	decoy := e.enqueue(id, "Dune.2021.1080p.WEB-DL", e.download("decoy", map[string]int{"Dune.2021.1080p.exe": 3000, "readme/readme.mkv": 4000}), "torrent", "")
	_ = e.svc.Import(e.ctx, decoy, false)
	if r := e.queue.failed[decoy]; !strings.Contains(r, "fake release") || !strings.Contains(r, "24 minutes") {
		t.Errorf("an executable with a decoy clip: %q", r)
	}

	e.bad["Dune.2021.1080p.WEB-DL.mkv"] = true
	notVideo := e.enqueue(id, "Dune.2021.1080p.WEB-DL", e.download("notvideo", map[string]int{"Dune.2021.1080p.WEB-DL.mkv": 4000}), "torrent", "")
	_ = e.svc.Import(e.ctx, notVideo, false)
	if r := e.queue.failed[notVideo]; !strings.Contains(r, "not a playable video") {
		t.Errorf("a file ffprobe cannot read: %q", r)
	}

	sample := e.enqueue(id, "Dune.2021.1080p.WEB-DL", e.download("sampleonly", map[string]int{"sample/dune-sample.mkv": 100}), "torrent", "")
	_ = e.svc.Import(e.ctx, sample, false)
	if r := e.queue.failed[sample]; !strings.Contains(r, "only a sample") {
		t.Errorf("a sample-only download: %q", r)
	}

	rar := e.enqueue(id, "Dune.2021.1080p.BluRay", e.download("packed", map[string]int{"dune.rar": 100, "dune.r00": 100}), "torrent", "")
	_ = e.svc.Import(e.ctx, rar, false)
	if s, r := e.status(rar); s != "quarantined" || !strings.Contains(r, "archives") {
		t.Errorf("a packed download: %s %q", s, r)
	}

	gone := e.enqueue(id, "Dune.2021.1080p.BluRay", "/downloads/in/the/container", "torrent", "")
	_ = e.svc.Import(e.ctx, gone, false)
	if s, r := e.status(gone); s != "quarantined" || !strings.Contains(r, "remote path mapping") {
		t.Errorf("a download Marrow cannot see: %s %q", s, r)
	}
	if len(e.keys(id)) != 0 {
		t.Errorf("something was imported: %v", e.keys(id))
	}

	// A file much shorter than the film is held for a person, who can
	// overrule it.
	e.probe["Dune.2021.720p.WEB-DL.mkv"] = &mediainfo.Info{Container: "matroska", Duration: 600, Video: &mediainfo.Video{Codec: "h264", Width: 1280, Height: 536}, Audio: []mediainfo.Audio{{Codec: "eac3", Language: "eng"}}}
	short := e.enqueue(id, "Dune.2021.720p.WEB-DL", e.download("short", map[string]int{"Dune.2021.720p.WEB-DL.mkv": 4000}), "usenet", "")
	_ = e.svc.Import(e.ctx, short, false)
	if s, r := e.status(short); s != "quarantined" || !strings.Contains(r, "10 minutes long") {
		t.Fatalf("a short file: %s %q", s, r)
	}
	if err := e.svc.Import(e.ctx, short, true); err != nil {
		t.Fatal(err)
	}
	if got := e.keys(id); len(got) != 1 || got[0] != "Dune (2021)/Dune (2021) [WEBDL-720p].mkv" {
		t.Fatalf("forced import: %v", got)
	}
	// Usenet downloads are moved, not linked.
	if exists(filepath.Join(e.dl, "short", "Dune.2021.720p.WEB-DL.mkv")) {
		t.Error("a Usenet download was left behind after import")
	}
	var codec, audio, langs string
	var dur int
	_ = e.db.QueryRowContext(e.ctx, `SELECT codec, audio_codec, audio_languages, duration_seconds FROM media_files WHERE media_item_id = ?`, id).Scan(&codec, &audio, &langs, &dur)
	if codec != "h264" || audio != "eac3" || langs != "eng" || dur != 600 {
		t.Errorf("probe details not recorded: %s %s %s %d", codec, audio, langs, dur)
	}
}

func TestUpgradeTrashAndRestore(t *testing.T) {
	e := newEnv(t)
	id := e.movie("Alien", 1979, 0)
	first := e.enqueue(id, "Alien.1979.720p.WEB-DL-A", e.download("a", map[string]int{"Alien.1979.720p.WEB-DL-A.mkv": 1000}), "torrent", "")
	_ = e.svc.Import(e.ctx, first, false)
	old := filepath.Join(e.root, "Alien (1979)", "Alien (1979) [WEBDL-720p].mkv")
	if !exists(old) {
		t.Fatalf("first import: %v", e.keys(id))
	}

	// A worse copy is refused and the library is untouched.
	worse := e.enqueue(id, "Alien.1979.480p.DVDRip-B", e.download("b", map[string]int{"Alien.1979.480p.DVDRip-B.mkv": 500}), "torrent", "")
	_ = e.svc.Import(e.ctx, worse, false)
	if got := e.keys(id); len(got) != 1 || !exists(old) {
		t.Fatalf("a worse copy replaced a better one: %v", got)
	}

	// A better copy replaces it, and the old one waits in the trash.
	better := e.enqueue(id, "Alien.1979.1080p.BluRay-C", e.download("c", map[string]int{"Alien.1979.1080p.BluRay-C.mkv": 3000}), "torrent", "")
	_ = e.svc.Import(e.ctx, better, false)
	if got := e.keys(id); len(got) != 1 || got[0] != "Alien (1979)/Alien (1979) [Bluray-1080p].mkv" {
		t.Fatalf("after the upgrade: %v", got)
	}
	if exists(old) {
		t.Error("the old copy is still in the library folder")
	}
	trash, _ := e.files.TrashList(e.ctx)
	if len(trash) != 1 || trash[0].Reason != "upgraded" || trash[0].Size != 1000 || !trash[0].ItemExists {
		t.Fatalf("trash: %+v", trash)
	}
	entries, _ := os.ReadDir(filepath.Join(e.root, storage.TrashDir))
	if len(entries) != 1 {
		t.Fatalf("trash folder holds %d files", len(entries))
	}
	if e.queue.history[len(e.queue.history)-1] != "upgraded" {
		t.Errorf("history: %v", e.queue.history)
	}
	// The first download is untouched: its torrent can keep seeding.
	if !exists(filepath.Join(e.dl, "a", "Alien.1979.720p.WEB-DL-A.mkv")) {
		t.Error("trashing the library copy removed the download")
	}

	// It cannot come back while the newer copy is there.
	if _, err := e.files.Restore(e.ctx, trash[0].ID); err == nil || !strings.Contains(err.Error(), "newer copy") {
		t.Errorf("restore beside a newer copy: %v", err)
	}
	var newID int64
	_ = e.db.QueryRowContext(e.ctx, `SELECT id FROM media_files WHERE media_item_id = ?`, id).Scan(&newID)
	if err := e.files.Trash(e.ctx, newID, "deleted"); err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(e.root, "Alien (1979)")) {
		t.Error("the empty film folder was left behind")
	}
	restored, err := e.files.Restore(e.ctx, trash[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if !exists(old) {
		t.Error("restore did not put the file back")
	}
	var tier int
	var title string
	_ = e.db.QueryRowContext(e.ctx, `SELECT quality_tier, release_title FROM media_files WHERE id = ?`, restored).Scan(&tier, &title)
	if tier != 720 || title != "Alien.1979.720p.WEB-DL-A" {
		t.Errorf("restored row lost its details: %d %q", tier, title)
	}

	// Expired files are purged; fresh ones are not.
	trash, _ = e.files.TrashList(e.ctx)
	if len(trash) != 1 {
		t.Fatalf("trash after restore: %+v", trash)
	}
	if err := e.files.PurgeExpired(e.ctx); err != nil {
		t.Fatal(err)
	}
	if left, _ := e.files.TrashList(e.ctx); len(left) != 1 {
		t.Error("a fresh file was purged early")
	}
	e.exec(`UPDATE trash SET expires_at = 1`)
	if err := e.files.PurgeExpired(e.ctx); err != nil {
		t.Fatal(err)
	}
	if left, _ := e.files.TrashList(e.ctx); len(left) != 0 {
		t.Error("an expired file was not purged")
	}
	if exists(filepath.Join(e.root, storage.TrashDir)) {
		t.Error("the empty trash folder was left behind")
	}
}

func TestDeletingATitleKeepsItsFilesRecoverable(t *testing.T) {
	e := newEnv(t)
	id := e.movie("Brazil", 1985, 0)
	q := e.enqueue(id, "Brazil.1985.1080p.BluRay-X", e.download("x", map[string]int{"Brazil.1985.1080p.BluRay-X.mkv": 1000}), "torrent", "")
	_ = e.svc.Import(e.ctx, q, false)
	if err := e.files.DeleteItemFiles(e.ctx, id); err != nil {
		t.Fatal(err)
	}
	e.exec(`DELETE FROM media_items WHERE id = ?`, id)
	trash, _ := e.files.TrashList(e.ctx)
	if len(trash) != 1 || trash[0].ItemExists || trash[0].Title != "Brazil" {
		t.Fatalf("the trash entry did not survive the title: %+v", trash)
	}
	if _, err := e.files.Restore(e.ctx, trash[0].ID); err == nil || !strings.Contains(err.Error(), "add it again") {
		t.Errorf("restore without the title: %v", err)
	}
	if n, err := e.files.EmptyTrash(e.ctx); err != nil || n != 1 {
		t.Errorf("empty trash: %d %v", n, err)
	}

	// With the trash switched off, files are deleted at once.
	if err := e.files.SaveConfig(e.ctx, mediafiles.Config{TrashDays: 0}); err != nil {
		t.Fatal(err)
	}
	id2 := e.movie("Ran", 1985, 0)
	q2 := e.enqueue(id2, "Ran.1985.1080p.BluRay-X", e.download("y", map[string]int{"Ran.1985.1080p.BluRay-X.mkv": 1000}), "usenet", "")
	_ = e.svc.Import(e.ctx, q2, false)
	if err := e.files.DeleteItemFiles(e.ctx, id2); err != nil {
		t.Fatal(err)
	}
	if left, _ := e.files.TrashList(e.ctx); len(left) != 0 || exists(filepath.Join(e.root, "Ran (1985)")) {
		t.Errorf("with no trash the file should be gone: %+v", left)
	}
	if err := e.files.SaveConfig(e.ctx, mediafiles.Config{TrashDays: 9999}); err == nil {
		t.Error("an absurd trash period was accepted")
	}
}

func TestSeasonPack(t *testing.T) {
	e := newEnv(t)
	id, eps := e.series("Fargo", 2014, map[int][]string{1: {"The Crocodile's Dilemma", "The Rooster Prince", "A Muddy Road", "Eating the Blame"}})
	dl := e.download("Fargo.S01.1080p.BluRay.x265-GRP", map[string]int{
		"Fargo.S01E01.1080p.BluRay.x265-GRP.mkv":    1000,
		"Fargo.S01E02E03.1080p.BluRay.x265-GRP.mkv": 2000,
		"Fargo.S01E09.1080p.BluRay.x265-GRP.mkv":    1000, // not an episode Marrow knows
		"Extras/Making.Of.mkv":                      900,
		"Fargo.S01E01.1080p.BluRay.x265-GRP.en.srt": 0,
	})
	q := e.enqueue(id, "Fargo.S01.1080p.BluRay.x265-GRP", dl, "torrent", "")
	if err := e.svc.Import(e.ctx, q, false); err != nil {
		t.Fatal(err)
	}
	rows, _ := e.db.Rows(e.ctx, `SELECT episode_id, storage_key FROM media_files WHERE media_item_id = ? ORDER BY episode_id`, id)
	if len(rows) != 3 {
		t.Fatalf("expected three episode files, got %+v (status %v)", rows, func() string { s, r := e.status(q); return s + " " + r }())
	}
	base := filepath.ToSlash(e.root) + "/Fargo (2014)/Season 01/"
	want := map[int64]string{
		eps[[2]int{1, 1}]: base + "Fargo (2014) - S01E01 - The Crocodile's Dilemma [Bluray-1080p].mkv",
		eps[[2]int{1, 2}]: base + "Fargo (2014) - S01E02-E03 - The Rooster Prince + A Muddy Road [Bluray-1080p].mkv",
		eps[[2]int{1, 3}]: base + "Fargo (2014) - S01E02-E03 - The Rooster Prince + A Muddy Road [Bluray-1080p].mkv",
	}
	for _, r := range rows {
		if got := r["storage_key"].(string); got != want[r["episode_id"].(int64)] {
			t.Errorf("episode %v:\n got %s\nwant %s", r["episode_id"], got, want[r["episode_id"].(int64)])
		}
	}
	var folder string
	_ = e.db.QueryRowContext(e.ctx, `SELECT folder FROM media_items WHERE id = ?`, id).Scan(&folder)
	if folder != "Fargo (2014)" {
		t.Errorf("series folder %q", folder)
	}
	var subs int
	_ = e.db.QueryRowContext(e.ctx, `SELECT COUNT(*) FROM subtitle_tracks t JOIN media_files f ON f.id = t.media_file_id WHERE f.episode_id = ?`, eps[[2]int{1, 1}]).Scan(&subs)
	if subs != 1 {
		t.Errorf("episode 1 has %d subtitle tracks", subs)
	}

	// A single file whose name says nothing is taken as the episode asked for.
	one := e.download("anon", map[string]int{"video.mkv": 800})
	q2 := e.enqueue(id, "Fargo.S01E04.720p.HDTV-GRP", one, "usenet", "["+itoa(eps[[2]int{1, 4}])+"]")
	if err := e.svc.Import(e.ctx, q2, false); err != nil {
		t.Fatal(err)
	}
	var key string
	_ = e.db.QueryRowContext(e.ctx, `SELECT storage_key FROM media_files WHERE episode_id = ?`, eps[[2]int{1, 4}]).Scan(&key)
	if !strings.HasSuffix(key, "Fargo (2014) - S01E04 - Eating the Blame [HDTV-720p].mkv") {
		t.Errorf("anonymous file imported as %q", key)
	}

	// Files that match nothing are held, not guessed at.
	q3 := e.enqueue(id, "Fargo.Bonus.Disc", e.download("bonus", map[string]int{"a.mkv": 500, "b.mkv": 600}), "torrent", "")
	_ = e.svc.Import(e.ctx, q3, false)
	if s, r := e.status(q3); s != "quarantined" || !strings.Contains(r, "which episodes") {
		t.Errorf("unmatched files: %s %q", s, r)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func TestRemoteStorageUploadAndFailure(t *testing.T) {
	e := newEnv(t)
	mem := storage.NewMemory()
	remote := e.exec(`INSERT INTO storage_backends (name, kind, enabled, created_at) VALUES ('Bucket', 's3', 1, 1)`)
	e.store.Override(remote, mem)
	id := e.exec(`INSERT INTO media_items (media_type, tmdb_id, title, year, storage_backend_id, root_path, added_at, updated_at) VALUES ('movie', 5, 'Stalker', 1979, ?, 'Films', 1, 1)`, remote)
	e.exec(`INSERT INTO root_folders (storage_backend_id, path, media_type, naming_preset, naming_template) VALUES (?, 'Films', 'movie', 'minimal', '')`, remote)
	dl := e.download("s", map[string]int{"Stalker.1979.1080p.BluRay-Z.mkv": 2000})

	// The upload fails: the download is held and nothing is recorded.
	mem.FailPut = errors.New("connection reset")
	q := e.enqueue(id, "Stalker.1979.1080p.BluRay-Z", dl, "torrent", "")
	_ = e.svc.Import(e.ctx, q, false)
	if s, r := e.status(q); s != "quarantined" || !strings.Contains(r, "could not upload") || !strings.Contains(r, "Bucket") {
		t.Fatalf("failed upload: %s %q", s, r)
	}
	if len(e.keys(id)) != 0 || len(mem.Keys()) != 0 {
		t.Fatalf("a failed upload left something behind: %v %v", e.keys(id), mem.Keys())
	}

	// Retrying once the storage is back succeeds, using the folder's preset.
	mem.FailPut = nil
	if err := e.svc.Import(e.ctx, q, false); err != nil {
		t.Fatal(err)
	}
	if got := mem.Keys(); len(got) != 1 || got[0] != "Films/Stalker (1979)/Stalker (1979).mkv" {
		t.Fatalf("remote keys: %v", got)
	}
	if !exists(filepath.Join(dl, "Stalker.1979.1080p.BluRay-Z.mkv")) {
		t.Error("the torrent's file was removed after upload")
	}
	// Trash and restore work on remote storage too.
	var fid int64
	_ = e.db.QueryRowContext(e.ctx, `SELECT id FROM media_files WHERE media_item_id = ?`, id).Scan(&fid)
	if err := e.files.Trash(e.ctx, fid, "deleted"); err != nil {
		t.Fatal(err)
	}
	if got := mem.Keys(); len(got) != 1 || !strings.HasPrefix(got[0], "Films/.marrow-trash/") {
		t.Fatalf("remote trash: %v", got)
	}
	trash, _ := e.files.TrashList(e.ctx)
	if _, err := e.files.Restore(e.ctx, trash[0].ID); err != nil {
		t.Fatal(err)
	}
	if got := mem.Keys(); len(got) != 1 || got[0] != "Films/Stalker (1979)/Stalker (1979).mkv" {
		t.Fatalf("after restore: %v", got)
	}
}

func TestPendingImportsAreRecovered(t *testing.T) {
	e := newEnv(t)
	id := e.movie("Ikiru", 1952, 0)
	// Finished while Marrow was down, and one interrupted mid-import.
	q1 := e.enqueue(id, "Ikiru.1952.1080p.BluRay-A", e.download("i", map[string]int{"Ikiru.1952.1080p.BluRay-A.mkv": 1000}), "torrent", "")
	id2 := e.movie("Rashomon", 1950, 0)
	q2 := e.enqueue(id2, "Rashomon.1950.1080p.BluRay-A", e.download("r", map[string]int{"Rashomon.1950.1080p.BluRay-A.mkv": 1000}), "torrent", "")
	e.exec(`UPDATE queue_items SET status = 'importing', updated_at = 1 WHERE id = ?`, q2)
	// Still downloading: not touched.
	q3 := e.enqueue(id, "Ikiru.1952.2160p.BluRay-B", "", "torrent", "")
	e.exec(`UPDATE queue_items SET status = 'downloading' WHERE id = ?`, q3)

	if err := e.svc.ImportPending(e.ctx); err != nil {
		t.Fatal(err)
	}
	if len(e.queue.imported) != 2 || len(e.keys(id)) != 1 || len(e.keys(id2)) != 1 {
		t.Errorf("recovered %v; files %v %v", e.queue.imported, e.keys(id), e.keys(id2))
	}
	if err := e.svc.Import(e.ctx, q3, false); err == nil {
		t.Error("a download still in progress was imported")
	}
	_ = q1
}

func TestClassify(t *testing.T) {
	s := classify([]found{
		{Rel: "Sample.Size.2020.1080p.mkv", Path: "Sample.Size.2020.1080p.mkv", Size: 4 << 30, Ext: ".mkv"}, // a real film with "sample" in its title
		{Rel: "trailer.mkv", Path: "trailer.mkv", Size: 50 << 20, Ext: ".mkv"},
		{Rel: "Featurettes/x.mkv", Path: "x.mkv", Size: 3 << 30, Ext: ".mkv"},
		{Rel: "a.srt", Path: "a.srt", Size: 10, Ext: ".srt"},
		{Rel: "a.rar", Path: "a.rar", Size: 10, Ext: ".rar"},
		{Rel: "run.bat", Path: "run.bat", Size: 10, Ext: ".bat"},
	})
	if len(s.videos) != 1 || s.videos[0].Rel != "Sample.Size.2020.1080p.mkv" || len(s.samples) != 2 || len(s.subs) != 1 || s.archives != 1 || len(s.danger) != 1 {
		t.Errorf("classify: %+v", s)
	}
}
