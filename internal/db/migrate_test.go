package db_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/testutil"
)

var ctx = context.Background()

func open(t testing.TB, path string) *db.DB {
	t.Helper()
	d, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func migrations(t testing.TB) []db.Migration {
	t.Helper()
	migs, err := db.Migrations()
	if err != nil {
		t.Fatal(err)
	}
	return migs
}

// A migration that people have already run must stay exactly as it was: they
// will never run it again, so an edit reaches new installations only and the
// two drift apart. Changes go in a new migration.
func TestReleasedMigrationsAreNeverChanged(t *testing.T) {
	b, err := os.ReadFile("migrations.lock")
	if err != nil {
		t.Fatal(err)
	}
	migs := migrations(t)
	byNumber := map[int]db.Migration{}
	for i, m := range migs {
		if m.Version != i+1 {
			t.Errorf("migration %s: expected number %d next. Numbers have no gaps and are used once", m.Name, i+1)
		}
		byNumber[m.Version] = m
	}
	locked := 0
	for _, line := range strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n") {
		if line == "" || line[0] == '#' {
			continue
		}
		var n int
		var name, sum, release string
		if _, err := fmt.Sscanf(line, "%d %s %s %s", &n, &name, &sum, &release); err != nil {
			t.Fatalf("migrations.lock: %q: %v", line, err)
		}
		locked++
		if n != locked {
			t.Errorf("migrations.lock: line %d is for migration %d", locked, n)
		}
		m, ok := byNumber[n]
		switch {
		case !ok || m.Name != name:
			t.Errorf("migration %s was released in %s and has been removed or renamed. Put it back", name, release)
		case fmt.Sprintf("%x", sha256.Sum256([]byte(strings.ReplaceAll(m.SQL, "\r\n", "\n")))) != sum:
			t.Errorf("migration %s was released in %s and has been edited. Undo that and make the change in a new migration", name, release)
		}
		if _, err := os.Stat(filepath.Join("testdata", "released", release+".sql")); err != nil {
			t.Errorf("%s has no layout in testdata/released: run internal/db/release-schema.sh %s", release, release)
		}
	}
	if locked < 7 {
		t.Errorf("migrations.lock lists only %d migrations: lines have been removed", locked)
	}
}

// Everything runs in one transaction, which a migration must not end, and
// some statements do nothing or fail inside one.
func TestMigrationsStayInsideTheTransaction(t *testing.T) {
	comment := regexp.MustCompile(`--[^\n]*`)
	bad := regexp.MustCompile(`(?i)(^|;)\s*(BEGIN|COMMIT|ROLLBACK|VACUUM|ATTACH|DETACH|PRAGMA)\b`)
	for _, m := range migrations(t) {
		if s := bad.FindString(comment.ReplaceAllString(m.SQL, "")); s != "" {
			t.Errorf("migration %s uses %q", m.Name, strings.Trim(s, "; \n"))
		}
	}
}

func layout(t testing.TB, d *db.DB) string {
	t.Helper()
	rows, err := d.Rows(ctx, `SELECT type, name, COALESCE(sql, '') AS sql FROM sqlite_master ORDER BY type, name`)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, r := range rows {
		fmt.Fprintf(&b, "%v %v %v\n", r["type"], r["name"], r["sql"])
	}
	return b.String()
}

func sound(t testing.TB, d *db.DB) {
	t.Helper()
	if broken, err := d.Rows(ctx, `PRAGMA foreign_key_check`); err != nil || len(broken) > 0 {
		t.Errorf("foreign keys: %v %v", broken, err)
	}
	var res string
	if err := d.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&res); err != nil || res != "ok" {
		t.Errorf("integrity: %s %v", res, err)
	}
	var on int
	if err := d.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&on); err != nil || on != 1 {
		t.Errorf("foreign keys are not enforced after updating: %d %v", on, err)
	}
}

func TestUpdateFromEveryRelease(t *testing.T) {
	fresh := open(t, filepath.Join(t.TempDir(), "marrow.db"))
	if _, err := fresh.Migrate(ctx, nil); err != nil {
		t.Fatal(err)
	}
	want := layout(t, fresh)
	for _, r := range testutil.Releases(t) {
		t.Run(r.Version, func(t *testing.T) {
			d := open(t, filepath.Join(r.Build(t), "marrow.db"))
			before := testutil.Contents(t, d.DB)
			asked := 0
			if _, err := d.Migrate(ctx, func(from, to int) error {
				if asked++; from != r.Schema || to != db.Known(migrations(t)) {
					t.Errorf("from %d to %d", from, to)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if r.Schema < db.Known(migrations(t)) && asked != 1 {
				t.Errorf("the snapshot was asked for %d times", asked)
			}
			testutil.Kept(t, before, testutil.Contents(t, d.DB))
			sound(t, d)
			if got := layout(t, d); got != want {
				t.Errorf("the updated layout is not the one a new installation has:\n%s\nwant\n%s", got, want)
			}
			if n, err := d.Migrate(ctx, nil); n != 0 || err != nil {
				t.Errorf("updating again: %d %v", n, err)
			}
		})
	}
}

// Someone who takes every release in turn, each with its own migrations.
func TestUpdateReleaseByRelease(t *testing.T) {
	all := testutil.Releases(t)
	for start, first := range all {
		t.Run("from "+first.Version, func(t *testing.T) {
			d := open(t, filepath.Join(first.Build(t), "marrow.db"))
			before := testutil.Contents(t, d.DB)
			for _, r := range all[start+1:] {
				if _, err := d.Update(ctx, db.Update{Migrations: r.Migrations, AppVersion: r.Version}); err != nil {
					t.Fatalf("to %s: %v", r.Version, err)
				}
				if v, err := d.SchemaVersion(ctx); err != nil || v != r.Schema {
					t.Fatalf("%s left schema %d: %v", r.Version, v, err)
				}
			}
			if _, err := d.Migrate(ctx, nil); err != nil {
				t.Fatal(err)
			}
			testutil.Kept(t, before, testutil.Contents(t, d.DB))
			sound(t, d)
		})
	}
}

func oldest(t testing.TB) (*db.DB, string, map[string][]map[string]string) {
	t.Helper()
	path := filepath.Join(testutil.Releases(t)[0].Build(t), "marrow.db")
	d := open(t, path)
	return d, path, testutil.Contents(t, d.DB)
}

func with(t testing.TB, sql ...string) db.Update {
	t.Helper()
	migs := migrations(t)
	for _, s := range sql {
		n := len(migs) + 1
		migs = append(migs, db.Migration{Version: n, Name: fmt.Sprintf("%04d_test", n), SQL: s})
	}
	return db.Update{Migrations: migs, AppVersion: "v9"}
}

func TestFailedUpdateLeavesNothingBehind(t *testing.T) {
	for name, bad := range map[string]string{
		"broken SQL":        `CREATE TABLE extra (id INTEGER); DELETE FROM media_items; INSERT INTO nowhere VALUES (1);`,
		"broken links":      `DELETE FROM users WHERE id = 1;`,
		"a failed check":    `INSERT INTO users (id, username, role, created_at, updated_at) VALUES (9, 'x', 'nobody', 0, 0);`,
		"a unique conflict": `CREATE UNIQUE INDEX one_role ON media_files (container);`,
	} {
		t.Run(name, func(t *testing.T) {
			d, _, before := oldest(t)
			was := layout(t, d)
			// The migrations before the bad one must not be kept either.
			if n, err := d.Update(ctx, with(t, bad)); err == nil || n != 0 {
				t.Fatalf("applied %d, %v", n, err)
			}
			after := testutil.Contents(t, d.DB)
			testutil.Kept(t, before, after)
			testutil.Kept(t, after, before)
			if layout(t, d) != was {
				t.Error("the layout changed")
			}
			sound(t, d)
			// The next version, without the mistake, goes through.
			if _, err := d.Migrate(ctx, nil); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestSnapshotFailureStopsTheUpdate(t *testing.T) {
	d, _, _ := oldest(t)
	u := with(t)
	u.Before = func(int, int) error { return errors.New("no room") }
	if _, err := d.Update(ctx, u); err == nil || !strings.Contains(err.Error(), "no room") {
		t.Fatal(err)
	}
	if v, _ := d.SchemaVersion(ctx); v != 3 {
		t.Errorf("schema %d", v)
	}
}

func TestAMigrationMayNotEndTheTransaction(t *testing.T) {
	d, path, _ := oldest(t)
	if _, err := d.Update(ctx, with(t, `COMMIT;`)); err == nil || !strings.Contains(err.Error(), "ends the transaction") {
		t.Fatal(err)
	}
	// Part of it was kept, and that can be seen, so the snapshot is put back.
	if st, err := db.Peek(ctx, path, 100); err != nil || !st.Updating {
		t.Errorf("%+v %v", st, err)
	}
}

// SQLite cannot change most things about a column, so a table is rebuilt. With
// foreign keys on, dropping the old table would empty everything under it.
func TestRebuildingATableKeepsItsChildren(t *testing.T) {
	d, _, before := oldest(t)
	if _, err := d.Update(ctx, with(t, `
		CREATE TABLE seasons_new (id INTEGER PRIMARY KEY AUTOINCREMENT, media_item_id INTEGER NOT NULL REFERENCES media_items(id) ON DELETE CASCADE, season_number INTEGER NOT NULL, title TEXT NOT NULL DEFAULT '', monitored INTEGER NOT NULL DEFAULT 1, note TEXT NOT NULL DEFAULT '', UNIQUE (media_item_id, season_number));
		INSERT INTO seasons_new (id, media_item_id, season_number, title, monitored) SELECT id, media_item_id, season_number, title, monitored FROM seasons;
		DROP TABLE seasons;
		ALTER TABLE seasons_new RENAME TO seasons;`)); err != nil {
		t.Fatal(err)
	}
	testutil.Kept(t, before, testutil.Contents(t, d.DB))
	sound(t, d)
}

// A row that was already broken is no reason to keep someone from updating.
func TestLinksBrokenBeforehandDoNotStopAnUpdate(t *testing.T) {
	d, _, _ := oldest(t)
	conn, err := d.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys = OFF; DELETE FROM media_items WHERE id = 1; PRAGMA foreign_keys = ON`); err != nil {
		t.Fatal(err)
	}
	conn.Close()
	if _, err := d.Migrate(ctx, nil); err != nil {
		t.Error(err)
	}
}

func TestNewerDatabaseIsRefusedAndUntouched(t *testing.T) {
	path := filepath.Join(t.TempDir(), "marrow.db")
	d := open(t, path)
	if _, err := d.Update(ctx, with(t, `CREATE TABLE later (id INTEGER);`)); err != nil {
		t.Fatal(err)
	}
	_, _ = d.Exec(`INSERT INTO settings (key, value) VALUES (?, '"v10"')`, db.LastVersionKey)
	known := db.Known(migrations(t))
	var newer *db.NewerError
	if _, err := d.Migrate(ctx, nil); !errors.As(err, &newer) || newer.Have != known+1 || newer.Known != known || newer.NeedVersion != "v9" || newer.LastVersion != "v10" {
		t.Errorf("%+v %v", newer, err)
	}
	d.Close()
	was, _ := os.ReadFile(path)
	st, err := db.Peek(ctx, path, known)
	if err != nil || st.Newer == nil || st.Newer.NeedVersion != "v9" {
		t.Errorf("%+v %v", st, err)
	}
	if now, _ := os.ReadFile(path); string(now) != string(was) {
		t.Error("looking at the database changed it")
	}
}

// Two at once: the server and a marrowctl command, say. One does the work.
func TestTwoUpdatesAtOnce(t *testing.T) {
	d, path, _ := oldest(t)
	other := open(t, path)
	done := make(chan error, 2)
	for _, x := range []*db.DB{d, other} {
		go func() { _, err := x.Migrate(ctx, nil); done <- err }()
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	sound(t, d)
}

// How long the checks take on a large library. Run with
// MARROW_MEASURE=1 go test ./internal/db -run Measure -v
func TestMeasureChecks(t *testing.T) {
	if os.Getenv("MARROW_MEASURE") == "" {
		t.Skip("set MARROW_MEASURE=1 to run it")
	}
	d, path, _ := oldest(t)
	if _, err := d.Exec(`
		WITH RECURSIVE n(i) AS (SELECT 100 UNION ALL SELECT i + 1 FROM n WHERE i < 599)
		INSERT INTO media_items (id, media_type, title, overview, added_at, updated_at) SELECT i, 'tv', 'Series ' || i, hex(randomblob(200)), 0, 0 FROM n;
		INSERT INTO seasons (id, media_item_id, season_number) SELECT id, id, 1 FROM media_items WHERE id >= 100;
		WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM n WHERE i < 49999)
		INSERT INTO episodes (id, media_item_id, season_id, season_number, episode_number, title, overview, air_date) SELECT 1000 + i, 100 + i / 100, 100 + i / 100, 1, i % 100, 'Episode ' || i, hex(randomblob(150)), '2020-01-01' FROM n;
		INSERT INTO media_files (media_item_id, episode_id, storage_key, release_title, created_at) SELECT media_item_id, id, '/media/tv/' || id || '/' || hex(randomblob(40)) || '.mkv', hex(randomblob(30)), 0 FROM episodes WHERE id >= 1000;
		INSERT INTO grab_history (media_item_id, event, release_title, created_at) SELECT media_item_id, 'imported', release_title, 0 FROM media_files;`); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`PRAGMA quick_check`, `PRAGMA integrity_check`, `PRAGMA foreign_key_check`} {
		at := time.Now()
		if _, err := d.Rows(ctx, q); err != nil {
			t.Fatal(err)
		}
		t.Logf("%s: %v", q, time.Since(at))
	}
	at := time.Now()
	if err := d.SnapshotTo(ctx, path+".copy"); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(path + ".copy")
	t.Logf("snapshot: %v, %d MB", time.Since(at), fi.Size()>>20)
	at = time.Now()
	if _, err := d.Migrate(ctx, nil); err != nil {
		t.Fatal(err)
	}
	t.Logf("update with its checks: %v", time.Since(at))
}
