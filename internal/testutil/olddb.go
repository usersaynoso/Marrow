package testutil

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/usersaynoso/marrow/internal/db"
)

// Databases as released versions of Marrow left them, for tests of updating.
// The layouts are recorded by internal/db/release-schema.sh from each
// release's own migrations; the rows are in internal/db/testdata/rows.

// OldMasterKey is the master.key the sealed values in the test rows need.
const OldMasterKey = "bWFycm93LXVwZ3JhZGUtdGVzdC1rZXktMzItYnl0ZXM="

// Tests run in their package's folder, and every package that uses this is
// directly under internal/.
const oldData = "../db/testdata"

// Release is one released version's database layout.
type Release struct {
	Version    string
	Schema     int
	SQL        string         // builds the empty database
	Migrations []db.Migration // the same, as that release's own list of them
}

var fixtureMigration = regexp.MustCompile(`(?s)-- migration (\d+)(\w+)\n(.*?)-- end of migration\n`)

// Releases lists every recorded release, oldest first.
func Releases(t testing.TB) []Release {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(oldData, "released", "*.sql"))
	if len(files) == 0 {
		t.Fatal("no released layouts found: this helper only works from a package directly under internal/")
	}
	var out []Release
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		r := Release{Version: strings.TrimSuffix(filepath.Base(f), ".sql"), SQL: lf(b)}
		for _, m := range fixtureMigration.FindAllStringSubmatch(r.SQL, -1) {
			n, _ := strconv.Atoi(m[1])
			r.Migrations = append(r.Migrations, db.Migration{Version: n, Name: m[1] + m[2], SQL: m[3]})
		}
		if r.Schema = db.Known(r.Migrations); r.Schema == 0 {
			t.Fatalf("%s holds no migrations", f)
		}
		out = append(out, r)
	}
	patch := func(v string) int { n, _ := strconv.Atoi(v[strings.LastIndexByte(v, '.')+1:]); return n }
	sort.Slice(out, func(i, j int) bool { return patch(out[i].Version) < patch(out[j].Version) })
	return out
}

func lf(b []byte) string { return strings.ReplaceAll(string(b), "\r\n", "\n") }

// Build makes a data folder as that release would have left it, with rows in
// every table, and returns it. The database is in marrow.db.
func (r Release) Build(t testing.TB) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "master.key"), []byte(OldMasterKey+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The one backup the rows mention.
	if err := os.MkdirAll(filepath.Join(dir, "backups"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "backups", "marrow-20251217-193320-manual.zip"), []byte("zip"), 0o600); err != nil {
		t.Fatal(err)
	}
	d, err := db.Open(filepath.Join(dir, "marrow.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := d.Exec(r.SQL); err != nil {
		t.Fatalf("%s: %v", r.Version, err)
	}
	rows, _ := filepath.Glob(filepath.Join(oldData, "rows", "*.sql"))
	sort.Strings(rows)
	for _, f := range rows {
		if n, _ := strconv.Atoi(strings.TrimSuffix(filepath.Base(f), ".sql")); n > r.Schema {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := d.Exec(strings.ReplaceAll(lf(b), "@DATA@", filepath.ToSlash(dir))); err != nil {
			t.Fatalf("%s rows, %s: %v", r.Version, f, err)
		}
	}
	for table, n := range Contents(t, d.DB) {
		if len(n) == 0 {
			t.Fatalf("%s has no rows in %s: add some in internal/db/testdata/rows, so that updating them is tested", r.Version, table)
		}
	}
	return dir
}

// Contents reads every table: each row as a map from column to value, in the
// order they are stored.
func Contents(t testing.TB, d *sql.DB) map[string][]map[string]string {
	t.Helper()
	names, err := d.Query(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for names.Next() {
		var n string
		if err := names.Scan(&n); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, n)
	}
	names.Close()
	out := map[string][]map[string]string{}
	w := &db.DB{DB: d}
	for _, n := range tables {
		rows, err := w.Rows(context.Background(), `SELECT * FROM "`+n+`" ORDER BY rowid`)
		if err != nil {
			// A table without a rowid.
			if rows, err = w.Rows(context.Background(), `SELECT * FROM "`+n+`"`); err != nil {
				t.Fatal(err)
			}
		}
		out[n] = []map[string]string{}
		for _, r := range rows {
			m := map[string]string{}
			for k, v := range r {
				m[k] = fmt.Sprintf("%T %v", v, v)
			}
			out[n] = append(out[n], m)
		}
	}
	return out
}

// Kept reports every value in before that is not in after. Extra tables,
// columns and rows at the end are fine: updates add things. except names
// tables that are meant to differ.
func Kept(t testing.TB, before, after map[string][]map[string]string, except ...string) {
	t.Helper()
tables:
	for table, rows := range before {
		for _, x := range except {
			if x == table {
				continue tables
			}
		}
		now, ok := after[table]
		if !ok || len(now) < len(rows) {
			t.Errorf("%s: %d rows became %d", table, len(rows), len(now))
			continue
		}
		for i, r := range rows {
			for col, v := range r {
				if now[i][col] != v {
					t.Errorf("%s row %d, %s: %s became %s", table, i+1, col, v, now[i][col])
				}
			}
		}
	}
}
