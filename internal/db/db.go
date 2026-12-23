// Package db owns the database connection, the dialect adapter and schema
// migrations. v1 ships the SQLite dialect only; every caller goes through DB
// so a PostgreSQL dialect can be added without touching them.
package db

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

// Dialect is the seam for a second database engine.
type Dialect interface {
	Name() string
	// Rebind converts '?' placeholders into the engine's native form.
	Rebind(query string) string
}

type sqliteDialect struct{}

func (sqliteDialect) Name() string           { return "sqlite" }
func (sqliteDialect) Rebind(q string) string { return q }

// DB wraps *sql.DB with the active dialect.
type DB struct {
	*sql.DB
	Dialect Dialect
	Path    string
}

// Open opens (creating if needed) a SQLite database in WAL mode.
func Open(path string) (*DB, error) {
	if path != ":memory:" && !strings.HasPrefix(path, "file:") {
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			return nil, err
		}
	}
	dsn := path
	if !strings.HasPrefix(path, "file:") {
		dsn = "file:" + path
	}
	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	dsn += sep + "_pragma=journal_mode(WAL)&_pragma=busy_timeout(10000)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)&_txlock=immediate"
	sdb, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	if strings.Contains(path, ":memory:") || strings.Contains(path, "mode=memory") {
		sdb.SetMaxOpenConns(1) // an in-memory database is per connection
	} else {
		sdb.SetMaxOpenConns(8)
	}
	if err := sdb.Ping(); err != nil {
		return nil, err
	}
	return &DB{DB: sdb, Dialect: sqliteDialect{}, Path: path}, nil
}

// OpenMemory returns a fresh migrated in-memory database, for tests.
func OpenMemory() (*DB, error) {
	d, err := Open(fmt.Sprintf("file:mem%d?mode=memory&cache=shared", time.Now().UnixNano()))
	if err != nil {
		return nil, err
	}
	if _, err := d.Migrate(context.Background(), nil); err != nil {
		return nil, err
	}
	return d, nil
}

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

// SchemaVersion returns the highest applied migration, 0 for a new database.
func (d *DB) SchemaVersion(ctx context.Context) (int, error) {
	if _, err := d.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at INTEGER NOT NULL)`); err != nil {
		return 0, err
	}
	var v sql.NullInt64
	if err := d.QueryRowContext(ctx, `SELECT MAX(version) FROM schema_migrations`).Scan(&v); err != nil {
		return 0, err
	}
	return int(v.Int64), nil
}

// Migrate applies pending migrations. beforeUpgrade, when set, is called once
// before the first pending migration on a database that already has a schema,
// so the caller can take a pre-migration snapshot.
func (d *DB) Migrate(ctx context.Context, beforeUpgrade func(from, to int) error) (applied int, err error) {
	cur, err := d.SchemaVersion(ctx)
	if err != nil {
		return 0, err
	}
	migs, err := Migrations()
	if err != nil {
		return 0, err
	}
	var pending []Migration
	for _, m := range migs {
		if m.Version > cur {
			pending = append(pending, m)
		}
	}
	if len(pending) == 0 {
		return 0, nil
	}
	if cur > 0 && beforeUpgrade != nil {
		if err := beforeUpgrade(cur, pending[len(pending)-1].Version); err != nil {
			return 0, fmt.Errorf("pre-migration snapshot: %w", err)
		}
	}
	for _, m := range pending {
		tx, err := d.BeginTx(ctx, nil)
		if err != nil {
			return applied, err
		}
		if _, err := tx.ExecContext(ctx, m.SQL); err != nil {
			_ = tx.Rollback()
			return applied, fmt.Errorf("migration %s: %w", m.Name, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations (version, name, applied_at) VALUES (?, ?, ?)`, m.Version, m.Name, time.Now().Unix()); err != nil {
			_ = tx.Rollback()
			return applied, err
		}
		if err := tx.Commit(); err != nil {
			return applied, err
		}
		applied++
	}
	return applied, nil
}

// Tx runs fn in a transaction, rolling back on error or panic.
func (d *DB) Tx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback()
			panic(p)
		}
	}()
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// Now is the timestamp format used across the schema: unix seconds.
func Now() int64 { return time.Now().Unix() }

// Rows scans every row of a query into maps keyed by column name. It backs the
// generic resource handlers and the support bundle; hot paths use typed scans.
func (d *DB) Rows(ctx context.Context, query string, args ...any) ([]map[string]any, error) {
	rows, err := d.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	out := []map[string]any{}
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		m := make(map[string]any, len(cols))
		for i, c := range cols {
			if b, ok := vals[i].([]byte); ok {
				m[c] = string(b)
			} else {
				m[c] = vals[i]
			}
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// Row is Rows for a single row; ok is false when nothing matched.
func (d *DB) Row(ctx context.Context, query string, args ...any) (map[string]any, bool, error) {
	rs, err := d.Rows(ctx, query, args...)
	if err != nil || len(rs) == 0 {
		return nil, false, err
	}
	return rs[0], true, nil
}

// SnapshotTo writes a consistent copy of the live database to path using
// VACUUM INTO, which is safe while other connections are writing.
func (d *DB) SnapshotTo(ctx context.Context, path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	_ = os.Remove(path)
	_, err := d.ExecContext(ctx, `VACUUM INTO ?`, path)
	return err
}
