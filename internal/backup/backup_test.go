package backup

import (
	"archive/zip"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/events"
	"github.com/usersaynoso/marrow/internal/settings"
)

func newService(t *testing.T) (*Service, string) {
	t.Helper()
	dir := t.TempDir()
	d, err := db.Open(filepath.Join(dir, "marrow.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if _, err := d.Migrate(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "master.key"), []byte("a2V5LW9uZQ==\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return &Service{DB: d, Settings: settings.New(d), Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Hub: events.NewHub(),
		Dir: filepath.Join(dir, "backups"), DataDir: dir, Version: "test", KeySource: "generated"}, dir
}

func TestCreateRestoreRoundTrip(t *testing.T) {
	s, dir := newService(t)
	ctx := context.Background()
	if err := s.Settings.Set(ctx, "marker", "before"); err != nil {
		t.Fatal(err)
	}
	// Without the key by default.
	plain, err := s.Create(ctx, "manual")
	if err != nil {
		t.Fatal(err)
	}
	man, ok, err := Inspect(plain.Path)
	if err != nil || !ok || man.IncludesKey || man.SchemaVersion == 0 || man.Kind != "manual" {
		t.Fatalf("manifest: %+v %v %v", man, ok, err)
	}
	if fi, _ := os.Stat(plain.Path); fi.Mode().Perm() != 0o600 {
		t.Errorf("archive mode %v", fi.Mode().Perm())
	}
	if err := s.SaveConfig(ctx, Config{Enabled: true, IntervalHours: 24, Keep: 2, IncludeKey: true}); err != nil {
		t.Fatal(err)
	}
	withKey, err := s.Create(ctx, "manual")
	if err != nil {
		t.Fatal(err)
	}
	// Change the live data after the backup.
	_ = s.Settings.Set(ctx, "marker", "after")

	// Restore onto a fresh installation.
	fresh := t.TempDir()
	res, err := Restore(ctx, withKey.Path, filepath.Join(fresh, "marrow.db"), fresh)
	if err != nil {
		t.Fatal(err)
	}
	if !res.KeyRestored || res.PreviousDB != "" || res.KeyNeeded {
		t.Errorf("result: %+v", res)
	}
	if b, _ := os.ReadFile(filepath.Join(fresh, "master.key")); strings.TrimSpace(string(b)) != "a2V5LW9uZQ==" {
		t.Errorf("key: %q", b)
	}
	d2, err := db.Open(filepath.Join(fresh, "marrow.db"))
	if err != nil {
		t.Fatal(err)
	}
	var marker string
	_, _ = settings.New(d2).Get(ctx, "marker", &marker)
	d2.Close()
	if marker != "before" {
		t.Errorf("restored marker %q", marker)
	}

	// Restore over an existing installation keeps the old database, and a
	// keyless archive onto a keyless machine says a key is needed.
	keyless := t.TempDir()
	_ = os.WriteFile(filepath.Join(keyless, "marrow.db"), []byte("old"), 0o600)
	res, err = Restore(ctx, plain.Path, filepath.Join(keyless, "marrow.db"), keyless)
	if err != nil {
		t.Fatal(err)
	}
	if res.PreviousDB == "" || !res.KeyNeeded || res.KeyRestored {
		t.Errorf("result: %+v", res)
	}
	if b, _ := os.ReadFile(res.PreviousDB); string(b) != "old" {
		t.Error("the previous database was not kept")
	}

	// A pre-migration snapshot is a bare database and restores too.
	snap := filepath.Join(dir, "backups", "pre-migration-v1.db")
	if err := s.DB.SnapshotTo(ctx, snap); err != nil {
		t.Fatal(err)
	}
	bare := t.TempDir()
	if _, err := Restore(ctx, snap, filepath.Join(bare, "marrow.db"), bare); err != nil {
		t.Errorf("bare snapshot: %v", err)
	}
}

func TestRestoreRefusesBadArchives(t *testing.T) {
	s, dir := newService(t)
	ctx := context.Background()
	good, err := s.Create(ctx, "manual")
	if err != nil {
		t.Fatal(err)
	}
	target := t.TempDir()
	live := filepath.Join(target, "marrow.db")
	_ = os.WriteFile(live, []byte("live"), 0o600)
	untouched := func(name string) {
		t.Helper()
		if b, _ := os.ReadFile(live); string(b) != "live" {
			t.Fatalf("%s: the live database was replaced", name)
		}
	}

	notZip := filepath.Join(dir, "x.zip")
	_ = os.WriteFile(notZip, []byte("hello"), 0o600)
	if _, err := Restore(ctx, notZip, live, target); err == nil {
		t.Error("a text file was accepted")
	}
	untouched("text file")

	// Rewrite the good archive with a different manifest or database.
	remake := func(name string, edit func(m *Manifest), dbBytes []byte) string {
		zr, _ := zip.OpenReader(good.Path)
		defer zr.Close()
		out := filepath.Join(dir, name)
		f, _ := os.Create(out)
		zw := zip.NewWriter(f)
		for _, zf := range zr.File {
			rc, _ := zf.Open()
			b, _ := io.ReadAll(rc)
			rc.Close()
			switch {
			case zf.Name == "manifest.json" && edit != nil:
				var m Manifest
				_ = json.Unmarshal(b, &m)
				edit(&m)
				b, _ = json.Marshal(m)
			case zf.Name == "marrow.db" && dbBytes != nil:
				b = dbBytes
			}
			w, _ := zw.Create(zf.Name)
			_, _ = w.Write(b)
		}
		zw.Close()
		f.Close()
		return out
	}
	newer := remake("newer.zip", func(m *Manifest) { m.SchemaVersion = 9999 }, nil)
	if _, err := Restore(ctx, newer, live, target); err == nil || !strings.Contains(err.Error(), "newer Marrow") {
		t.Errorf("newer schema: %v", err)
	}
	untouched("newer schema")
	foreign := remake("foreign.zip", func(m *Manifest) { m.App = "sonarr" }, nil)
	if _, err := Restore(ctx, foreign, live, target); err == nil {
		t.Error("another app's archive was accepted")
	}
	damaged := remake("damaged.zip", nil, []byte("SQLite format 3\x00 and then rubbish"))
	if _, err := Restore(ctx, damaged, live, target); err == nil || !strings.Contains(err.Error(), "damaged") {
		t.Errorf("damaged database: %v", err)
	}
	untouched("damaged database")
	if _, err := os.Stat(live + ".restoring"); err == nil {
		t.Error("a staging file was left behind")
	}
}

func TestScheduleAndRetention(t *testing.T) {
	s, _ := newService(t)
	ctx := context.Background()
	if err := s.SaveConfig(ctx, Config{Enabled: true, IntervalHours: 24, Keep: 2}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveConfig(ctx, Config{IntervalHours: 0, Keep: 2}); err == nil {
		t.Error("a zero interval was accepted")
	}
	// Nothing yet: one is due. Straight after: none is.
	if err := s.RunScheduled(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.RunScheduled(ctx); err != nil {
		t.Fatal(err)
	}
	list, _ := s.List(ctx)
	if len(list) != 1 || list[0].Kind != "scheduled" {
		t.Fatalf("after two runs: %+v", list)
	}
	// Age them and make more: only the newest two scheduled ones survive,
	// and a manual one is never pruned.
	if _, err := s.Create(ctx, "manual"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		_, _ = s.DB.ExecContext(ctx, `UPDATE backups SET created_at = created_at - 200000`)
		if err := s.RunScheduled(ctx); err != nil {
			t.Fatal(err)
		}
	}
	list, _ = s.List(ctx)
	kinds := map[string]int{}
	for _, e := range list {
		kinds[e.Kind]++
	}
	if kinds["scheduled"] != 2 || kinds["manual"] != 1 {
		t.Errorf("retention: %v", kinds)
	}
	files, _ := filepath.Glob(filepath.Join(s.Dir, "*.zip"))
	if len(files) != 3 {
		t.Errorf("%d archives on disk", len(files))
	}
	// A file deleted by hand drops out of the list.
	_ = os.Remove(list[0].Path)
	after, _ := s.List(ctx)
	if len(after) != len(list)-1 {
		t.Errorf("missing file still listed")
	}
	// Disabled: nothing more is written.
	_ = s.SaveConfig(ctx, Config{Enabled: false, IntervalHours: 1, Keep: 2})
	_, _ = s.DB.ExecContext(ctx, `UPDATE backups SET created_at = created_at - 200000`)
	_ = s.RunScheduled(ctx)
	if now, _ := s.List(ctx); len(now) != len(after) {
		t.Error("a backup was made while backups are off")
	}
}

// After a crash the newest changes are still in the write-ahead log. Restoring
// over that database must keep them with the copy it moves aside.
func TestRestoreKeepsTheLogOfTheOldDatabase(t *testing.T) {
	s, dir := newService(t)
	ctx := context.Background()
	snap := filepath.Join(dir, "snap.db")
	if err := s.DB.SnapshotTo(ctx, snap); err != nil {
		t.Fatal(err)
	}
	if err := s.Settings.Set(ctx, "marker", "newest"); err != nil {
		t.Fatal(err)
	}
	// The files as a crash leaves them: copied while the database is open.
	crashed := t.TempDir()
	live := filepath.Join(crashed, "marrow.db")
	for _, ext := range []string{"", "-wal"} {
		if err := copyFile(filepath.Join(dir, "marrow.db"+ext), live+ext); err != nil {
			t.Fatal(err)
		}
	}
	res, err := Restore(ctx, snap, live, crashed)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(live + "-wal"); err == nil {
		t.Error("the old log is beside the restored database")
	}
	old, err := db.Open(res.PreviousDB)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	if v := settings.New(old).String(ctx, "marker", ""); v != "newest" {
		t.Errorf("the database moved aside lost its newest change: %q", v)
	}
}
