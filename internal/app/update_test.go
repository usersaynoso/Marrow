package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/usersaynoso/marrow/internal/backup"
	"github.com/usersaynoso/marrow/internal/config"
	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/testutil"
)

var ctx = context.Background()

func cfgFor(dir string) config.Config {
	return config.Config{DataDir: dir, DBPath: filepath.Join(dir, "marrow.db"), LogLevel: "error", FFmpegPath: "ffmpeg", FFprobePath: "ffprobe"}
}

// release finds one released version's layout.
func release(t *testing.T, version string) testutil.Release {
	t.Helper()
	for _, r := range testutil.Releases(t) {
		if r.Version == version {
			return r
		}
	}
	t.Fatalf("no layout for %s", version)
	return testutil.Release{}
}

func contents(t *testing.T, dir string) map[string][]map[string]string {
	t.Helper()
	d, err := db.Open(filepath.Join(dir, "marrow.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	return testutil.Contents(t, d.DB)
}

// inject adds migrations to this build's own for one test, as a later version
// of Marrow would have.
func inject(t *testing.T, sql ...string) {
	t.Helper()
	migs, err := db.Migrations()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range sql {
		migs = append(migs, db.Migration{Version: len(migs) + 1, Name: "9999_test", SQL: s})
	}
	migrations = func() ([]db.Migration, error) { return migs, nil }
	t.Cleanup(func() { migrations = db.Migrations })
}

func files(t *testing.T, dir, pattern string) []string {
	t.Helper()
	f, err := filepath.Glob(filepath.Join(dir, "backups", pattern))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestUpdateTakesASnapshotThatCanBeRestored(t *testing.T) {
	dir := release(t, "v0.1.6").Build(t)
	before := contents(t, dir)
	a, err := New(cfgFor(dir))
	if err != nil {
		t.Fatal(err)
	}
	list, err := a.Backups.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var snap backup.Entry
	for _, e := range list {
		if e.Kind == backup.SnapshotKind {
			snap = e
		}
	}
	if snap.Path == "" || snap.SchemaVersion != 4 || snap.Size == 0 {
		t.Fatalf("the snapshot is not listed: %+v", list)
	}
	if v := a.Settings.String(ctx, db.LastVersionKey, ""); v != config.Version {
		t.Errorf("last version %q", v)
	}
	a.Close()
	after := contents(t, dir)
	// Settings and backups gain rows; nothing else may change.
	testutil.Kept(t, before, after, "settings", "storage_backends")

	// Starting again updates nothing and takes no second snapshot.
	if a, err = New(cfgFor(dir)); err != nil {
		t.Fatal(err)
	}
	a.Close()
	if n := files(t, dir, "*.db"); len(n) != 1 {
		t.Errorf("snapshots: %v", n)
	}

	// Going back.
	if _, err := backup.Restore(ctx, snap.Path, filepath.Join(dir, "marrow.db"), dir); err != nil {
		t.Fatal(err)
	}
	back := contents(t, dir)
	testutil.Kept(t, before, back)
	testutil.Kept(t, back, before)

	// And forward again: the first snapshot is still there, and listed.
	if a, err = New(cfgFor(dir)); err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	list, _ = a.Backups.List(ctx)
	n := 0
	for _, e := range list {
		if e.Kind == backup.SnapshotKind {
			n++
		}
	}
	if n != 2 {
		t.Errorf("%d snapshots listed, want 2: %+v", n, list)
	}
}

func TestFailedUpdatePutsEverythingBack(t *testing.T) {
	for name, sql := range map[string]string{
		"rolled back": `DROP TABLE media_files; INSERT INTO nowhere VALUES (1);`,
		// Worse: part of the update is kept, so the snapshot has to be put back.
		"put back": `DELETE FROM episodes; COMMIT; DROP TABLE trash;`,
	} {
		t.Run(name, func(t *testing.T) {
			dir := release(t, "v0.1.6").Build(t)
			before := contents(t, dir)
			inject(t, sql)
			// More than once, as a service that restarts would.
			for range 3 {
				_, err := New(cfgFor(dir))
				if err == nil {
					t.Fatal("it started")
				}
				for _, want := range []string{"Nothing was changed", "the version of Marrow you had before will still work", "Details are in", backup.FailedSnapshotName(4)} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("%q does not say %q", err, want)
					}
				}
			}
			after := contents(t, dir)
			testutil.Kept(t, before, after)
			testutil.Kept(t, after, before)
			if f := files(t, dir, "*.db*"); len(f) != 1 {
				t.Errorf("three attempts left %v", f)
			}
			if err := db.CheckFile(ctx, files(t, dir, "*.db")[0], 4); err != nil {
				t.Error(err)
			}
			if _, err := os.Stat(filepath.Join(dir, "marrow.db.restoring")); err == nil {
				t.Error("a part file was left")
			}

			// A version with the mistake put right updates as usual.
			migrations = db.Migrations
			a, err := New(cfgFor(dir))
			if err != nil {
				t.Fatal(err)
			}
			a.Close()
			if f := files(t, dir, "*failed*"); len(f) != 0 {
				t.Errorf("left over: %v", f)
			}
		})
	}
}

func TestNoRoomForTheSnapshot(t *testing.T) {
	dir := release(t, "v0.1.6").Build(t)
	before := contents(t, dir)
	defer func(f func(context.Context, string) (int64, int64, error)) { freeAt = f }(freeAt)
	freeAt = func(context.Context, string) (int64, int64, error) { return 1 << 20, 1 << 40, nil }
	if _, err := New(cfgFor(dir)); err == nil || !strings.Contains(err.Error(), "not enough free space") || !strings.Contains(err.Error(), "Nothing was changed") {
		t.Fatal(err)
	}
	testutil.Kept(t, before, contents(t, dir))
	if f := files(t, dir, "*.db*"); len(f) != 0 {
		t.Errorf("left behind: %v", f)
	}
	// A file system that reports nothing is not one that is full.
	freeAt = func(context.Context, string) (int64, int64, error) { return 0, 0, nil }
	a, err := New(cfgFor(dir))
	if err != nil {
		t.Fatal(err)
	}
	a.Close()
}

func TestOlderMarrowRefusesANewerDatabase(t *testing.T) {
	dir := release(t, "v0.1.6").Build(t)
	own := config.Version
	config.Version = "v0.1.99"
	defer func() { config.Version = own }()
	inject(t, `CREATE TABLE later (id INTEGER);`)
	a, err := New(cfgFor(dir))
	if err != nil {
		t.Fatal(err)
	}
	a.Close()
	config.Version, migrations = own, db.Migrations

	was, _ := os.ReadFile(filepath.Join(dir, "marrow.db"))
	_, err = New(cfgFor(dir))
	if err == nil {
		t.Fatal("it started")
	}
	snap := files(t, dir, "pre-migration-v4-*.db")
	if len(snap) != 1 {
		t.Fatal(snap)
	}
	for _, want := range []string{"last used by a newer version of Marrow (v0.1.99)", "Install Marrow v0.1.99 or newer", "changed nothing", snap[0]} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%q does not say %q", err, want)
		}
	}
	if now, _ := os.ReadFile(filepath.Join(dir, "marrow.db")); string(now) != string(was) {
		t.Error("the database was changed")
	}
	// A bare snapshot of a newer database is refused by restore as well.
	if _, err := backup.Restore(ctx, filepath.Join(dir, "marrow.db"), filepath.Join(t.TempDir(), "marrow.db"), dir); err == nil || !strings.Contains(err.Error(), "newer Marrow") {
		t.Errorf("restore: %v", err)
	}
	// What the message suggests works.
	if _, err := backup.Restore(ctx, snap[0], filepath.Join(dir, "marrow.db"), dir); err != nil {
		t.Fatal(err)
	}
	if a, err = New(cfgFor(dir)); err != nil {
		t.Fatal(err)
	}
	a.Close()
}

func TestOnlyTheNewestSnapshotsAreKept(t *testing.T) {
	dir := release(t, "v0.1.6").Build(t)
	for i := range 5 {
		p := filepath.Join(dir, "backups", backup.SnapshotName(3, time.Unix(1766000000+int64(i)*86400, 0)))
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	a, err := New(cfgFor(dir))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if f := files(t, dir, "pre-migration-*.db"); len(f) != 3 || !strings.Contains(strings.Join(f, " "), "pre-migration-v4-") {
		t.Errorf("kept %v", f)
	}
	if f := files(t, dir, "*manual.zip"); len(f) != 1 {
		t.Error("a backup made by hand was removed")
	}
}

// Whatever an older or newer version left in a setting, Marrow starts and
// uses its defaults for what it cannot read.
func TestUnreadableSettingsDoNotStopMarrow(t *testing.T) {
	keys := []string{"auth", "downloads", "files", "requests", "subtitles", "trakt", "updates", "backups", "calendar_feed", "metadata", "portal", LibraryDefaultsKey, "presets.seeded", db.LastVersionKey}
	for _, value := range []string{`{}`, `{"from_the_future":{"a":[1]}}`, `[]`, `"text"`, `null`, `not json`, ``} {
		dir := release(t, "v0.1.6").Build(t)
		d, err := db.Open(filepath.Join(dir, "marrow.db"))
		if err != nil {
			t.Fatal(err)
		}
		for _, k := range keys {
			if _, err := d.Exec(`INSERT INTO settings (key, value) VALUES (?1, ?2) ON CONFLICT(key) DO UPDATE SET value = ?2`, k, value); err != nil {
				t.Fatal(err)
			}
		}
		d.Close()
		a, err := New(cfgFor(dir))
		if err != nil {
			t.Fatalf("%q: %v", value, err)
		}
		if c := a.Backups.Config(ctx); c.Keep != 7 || !c.Enabled {
			t.Errorf("%q: backups %+v", value, c)
		}
		if c := a.Auth.Config(ctx); c.SessionDays < 1 {
			t.Errorf("%q: auth %+v", value, c)
		}
		a.Close()
	}
}

// 0.1.7 let an admin set a Trakt app of their own. Starting this version clears
// it, asks whoever connected with it to connect again, and leaves everyone else
// connected.
func TestAnOwnTraktAppIsClearedByUpdating(t *testing.T) {
	was := config.TraktClientID
	config.TraktClientID = "marrows-own-app"
	t.Cleanup(func() { config.TraktClientID = was })
	dir := release(t, "v0.1.7").Build(t)
	before := contents(t, dir)
	for range 2 { // starting again changes nothing more
		a, err := New(cfgFor(dir))
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := a.Trakt.App(ctx); !ok {
			t.Error("Trakt is not ready")
		}
		a.Close()
		after := contents(t, dir)
		for _, r := range after["settings"] {
			if r["key"] == "string trakt" && r["value"] != `string {"off":false}` {
				t.Errorf("left in the settings: %s", r["value"])
			}
		}
		other, own := after["trakt_links"][0], after["trakt_links"][1]
		if other["needs_reconnect"] != "int64 1" || !strings.Contains(other["last_error"], "different Trakt app") {
			t.Errorf("the link to another app: %v", other)
		}
		if own["client_id"] != "string marrows-own-app" {
			t.Fatalf("not the link meant: %v", own)
		}
		// Those two columns apart, both links are as they were.
		delete(before["trakt_links"][0], "needs_reconnect")
		delete(before["trakt_links"][0], "last_error")
		testutil.Kept(t, before, after, "settings", "storage_backends")
	}
}
