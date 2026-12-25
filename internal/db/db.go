// Package db owns the database connection, the dialect adapter and schema
// migrations. v1 ships the SQLite dialect only; every caller goes through DB
// so a PostgreSQL dialect can be added without touching them.
package db

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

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
	if _, err := d.ExecContext(ctx, `VACUUM INTO ?`, path); err != nil {
		return err
	}
	return os.Chmod(path, 0o600) // it holds everything the database does
}
