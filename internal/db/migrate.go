package db

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

// Migration is one numbered schema change.
type Migration struct {
	Version int
	Name    string
	SQL     string
}

// Migrations lists the embedded migrations in order.
func Migrations() ([]Migration, error) {
	entries, err := fs.ReadDir(migrationFS, "migrations")
	if err != nil {
		return nil, err
	}
	var out []Migration
	for _, e := range entries {
		name := e.Name()
		under := strings.IndexByte(name, '_')
		if under < 1 {
			return nil, fmt.Errorf("bad migration name %q", name)
		}
		v, err := strconv.Atoi(name[:under])
		if err != nil {
			return nil, fmt.Errorf("bad migration name %q", name)
		}
		b, err := migrationFS.ReadFile("migrations/" + name)
		if err != nil {
			return nil, err
		}
		out = append(out, Migration{Version: v, Name: strings.TrimSuffix(name, ".sql"), SQL: string(b)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version < out[j].Version })
	return out, nil
}

// LastVersionKey is the settings row holding the version of Marrow that last
// opened the database.
const LastVersionKey = "app.last_version"

// updatingTable exists only inside the transaction an update runs in. Finding
// it in a database afterwards means part of an update was kept.
const updatingTable = "update_in_progress"

// Known is the highest migration number in a list, 0 for none. It is not the
// count: the numbering may have gaps.
func Known(migs []Migration) int {
	n := 0
	for _, m := range migs {
		n = max(n, m.Version)
	}
	return n
}

// ErrDamaged means the database was unsound before an update touched it.
var ErrDamaged = errors.New("the database was already damaged before the update")

// NewerError means the database was last changed by a newer Marrow than this.
type NewerError struct {
	Have, Known int
	NeedVersion string // the version that made the newest change, "" if not recorded
	LastVersion string // the version that last opened it, "" if not recorded
}

func (e *NewerError) Error() string {
	return fmt.Sprintf("the database was made by a newer Marrow (schema %d, this version knows %d)", e.Have, e.Known)
}

// querier is what *sql.DB, *sql.Conn and *DB have in common.
type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func hasTable(ctx context.Context, q querier, name string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, name).Scan(&n)
	return n > 0, err
}

func schemaVersion(ctx context.Context, q querier) (int, error) {
	if ok, err := hasTable(ctx, q, "schema_migrations"); err != nil || !ok {
		return 0, err
	}
	var v sql.NullInt64
	err := q.QueryRowContext(ctx, `SELECT MAX(version) FROM schema_migrations`).Scan(&v)
	return int(v.Int64), err
}

// SchemaVersion returns the highest applied migration, 0 for a new database.
// It only reads.
func (d *DB) SchemaVersion(ctx context.Context) (int, error) { return schemaVersion(ctx, d) }

func recordsVersions(ctx context.Context, q querier) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info('schema_migrations') WHERE name = 'app_version'`).Scan(&n)
	return n > 0, err
}

func newerError(ctx context.Context, q querier, have, known int) *NewerError {
	e := &NewerError{Have: have, Known: known}
	if ok, err := recordsVersions(ctx, q); err == nil && ok {
		_ = q.QueryRowContext(ctx, `SELECT app_version FROM schema_migrations WHERE version = ?`, have).Scan(&e.NeedVersion)
	}
	var raw string
	if q.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, LastVersionKey).Scan(&raw) == nil {
		e.LastVersion = strings.Trim(raw, `"`)
	}
	return e
}

// State is what can be read from a database file without opening it for
// writing.
type State struct {
	Schema   int
	Updating bool        // an update was cut off part-way and some of it was kept
	Newer    *NewerError // set when Schema is above the known number asked about
}

// Peek reads the state of a database file and changes nothing in it. A file
// that does not exist is an error.
func Peek(ctx context.Context, path string, known int) (State, error) {
	var st State
	if _, err := os.Stat(path); err != nil {
		return st, err
	}
	ro, err := openReadOnly(path)
	if err != nil {
		return st, err
	}
	defer ro.Close()
	if st.Schema, err = schemaVersion(ctx, ro); err != nil {
		return st, err
	}
	if st.Updating, err = hasTable(ctx, ro, updatingTable); err != nil {
		return st, err
	}
	if st.Schema > known {
		st.Newer = newerError(ctx, ro, st.Schema, known)
	}
	return st, nil
}

func openReadOnly(path string) (*sql.DB, error) {
	return sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?mode=ro&_pragma=busy_timeout(10000)")
}

// CheckFile proves that a database file can be read from end to end and holds
// the schema it should.
func CheckFile(ctx context.Context, path string, schema int) error {
	ro, err := openReadOnly(path)
	if err != nil {
		return err
	}
	defer ro.Close()
	if err := quickCheck(ctx, ro); err != nil {
		return err
	}
	have, err := schemaVersion(ctx, ro)
	if err != nil {
		return err
	}
	if have != schema {
		return fmt.Errorf("it holds schema %d, not %d", have, schema)
	}
	return nil
}

// quickCheck runs SQLite's own check of the file's structure. quick_check
// rather than integrity_check: it leaves out only the comparison of each index
// with its table, and an index is not what an update puts at risk.
func quickCheck(ctx context.Context, q querier) error {
	var res string
	if err := q.QueryRowContext(ctx, `PRAGMA quick_check(1)`).Scan(&res); err != nil {
		return err
	}
	if res != "ok" {
		return errors.New(res)
	}
	return nil
}

// brokenLinks counts rows that point at a row which is not there.
func brokenLinks(ctx context.Context, q querier) (n int, first string, err error) {
	rows, err := q.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		return 0, "", err
	}
	defer rows.Close()
	for rows.Next() {
		var table, parent string
		var row, fk sql.NullInt64
		if err := rows.Scan(&table, &row, &parent, &fk); err != nil {
			return 0, "", err
		}
		if n == 0 {
			first = fmt.Sprintf("%s row %d points at a missing row in %s", table, row.Int64, parent)
		}
		n++
	}
	return n, first, rows.Err()
}

// Update is how a database is brought up to date.
type Update struct {
	Migrations []Migration
	AppVersion string // recorded beside each migration
	// Before, when set, is called once before the first pending migration on
	// a database that already has a schema, so the caller can take a snapshot.
	Before func(from, to int) error
}

// Migrate applies this build's pending migrations.
func (d *DB) Migrate(ctx context.Context, before func(from, to int) error) (applied int, err error) {
	migs, err := Migrations()
	if err != nil {
		return 0, err
	}
	return d.Update(ctx, Update{Migrations: migs, Before: before})
}

// Update applies pending migrations and checks the result, all in one
// transaction: either every one of them is kept, or the database is left as
// it was, whether what stops it is an error or the power going off.
//
// Foreign keys are not enforced while migrations run, because SQLite would
// otherwise empty the child tables of any table a migration rebuilds. They
// are checked before the transaction is kept instead.
func (d *DB) Update(ctx context.Context, u Update) (applied int, err error) {
	known := Known(u.Migrations)
	from, err := d.SchemaVersion(ctx)
	if err != nil {
		return 0, err
	}
	if from > known {
		return 0, newerError(ctx, d, from, known)
	}
	if from == known {
		return 0, nil
	}
	if from > 0 {
		if err := quickCheck(ctx, d); err != nil {
			return 0, fmt.Errorf("%w: %w", ErrDamaged, err)
		}
		if u.Before != nil {
			if err := u.Before(from, known); err != nil {
				return 0, err
			}
		}
	}

	conn, err := d.Conn(ctx)
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
		return 0, err
	}
	defer func() { _, _ = conn.ExecContext(ctx, `PRAGMA foreign_keys = ON`) }()
	if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		return 0, err
	}
	kept := false
	defer func() {
		if !kept {
			_, _ = conn.ExecContext(ctx, `ROLLBACK`)
		}
	}()
	if applied, err = u.apply(ctx, conn, known); err != nil {
		return 0, err
	}
	if _, err := conn.ExecContext(ctx, `COMMIT`); err != nil {
		return 0, err
	}
	kept = true
	return applied, nil
}

func (u Update) apply(ctx context.Context, conn *sql.Conn, known int) (applied int, err error) {
	exec := func(q string, args ...any) error {
		_, err := conn.ExecContext(ctx, q, args...)
		return err
	}
	// Read again now that nobody else can write: another Marrow may have
	// updated the database in the meantime.
	from, err := schemaVersion(ctx, conn)
	if err != nil {
		return 0, err
	}
	if from > known {
		return 0, newerError(ctx, conn, from, known)
	}
	brokenBefore, _, err := brokenLinks(ctx, conn)
	if err != nil {
		return 0, err
	}
	if err := exec(`CREATE TABLE IF NOT EXISTS schema_migrations (version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at INTEGER NOT NULL)`); err != nil {
		return 0, err
	}
	if err := exec(`CREATE TABLE IF NOT EXISTS ` + updatingTable + ` (started_at INTEGER)`); err != nil {
		return 0, err
	}
	for _, m := range u.Migrations {
		if m.Version <= from {
			continue
		}
		if err := exec(m.SQL); err != nil {
			return 0, fmt.Errorf("migration %s: %w", m.Name, err)
		}
		// A migration that ends the transaction itself breaks the promise
		// above. Starting another only works if it did.
		if exec(`BEGIN`) == nil {
			return 0, fmt.Errorf("migration %s ends the transaction it runs in", m.Name)
		}
		if err := exec(`INSERT INTO schema_migrations (version, name, applied_at) VALUES (?, ?, ?)`, m.Version, m.Name, Now()); err != nil {
			return 0, fmt.Errorf("migration %s: %w", m.Name, err)
		}
		applied++
	}
	// Last, because one of the migrations adds the column.
	if ok, err := recordsVersions(ctx, conn); err != nil {
		return 0, err
	} else if ok {
		if err := exec(`UPDATE schema_migrations SET app_version = ? WHERE version > ?`, u.AppVersion, from); err != nil {
			return 0, err
		}
	}
	// Links that were already broken are not this update's doing, and must not
	// stop someone from updating.
	if n, first, err := brokenLinks(ctx, conn); err != nil {
		return 0, err
	} else if n > brokenBefore {
		return 0, fmt.Errorf("the updated database has broken links: %s", first)
	}
	if err := quickCheck(ctx, conn); err != nil {
		return 0, fmt.Errorf("the updated database is not sound: %w", err)
	}
	return applied, exec(`DROP TABLE ` + updatingTable)
}
