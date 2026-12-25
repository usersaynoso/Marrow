// Package backup writes and restores Marrow's state: the database, and
// optionally the master key that unlocks the secrets inside it.
package backup

import (
	"archive/zip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/events"
	"github.com/usersaynoso/marrow/internal/settings"
)

const settingsKey = "backups"

// Config is the "backups" settings key.
type Config struct {
	Enabled       bool `json:"enabled"`
	IntervalHours int  `json:"interval_hours"`
	Keep          int  `json:"keep"`
	// IncludeKey puts the master key in each archive. Without it a backup
	// restores onto this installation only (or anywhere the key is supplied
	// separately); with it, the archive alone unlocks every stored password.
	IncludeKey bool `json:"include_key"`
}

// Manifest describes an archive.
type Manifest struct {
	App           string `json:"app"`
	Version       string `json:"version"`
	SchemaVersion int    `json:"schema_version"`
	Kind          string `json:"kind"`
	CreatedAt     string `json:"created_at"`
	IncludesKey   bool   `json:"includes_key"`
	KeySource     string `json:"key_source"`
}

// Entry is a known backup.
type Entry struct {
	ID            int64  `json:"id"`
	Name          string `json:"name"`
	Path          string `json:"-"`
	Kind          string `json:"kind"`
	Size          int64  `json:"size_bytes"`
	SchemaVersion int    `json:"schema_version"`
	CreatedAt     int64  `json:"created_at"`
	Missing       bool   `json:"missing"`
}

// Service makes and keeps backups.
type Service struct {
	DB       *db.DB
	Settings *settings.Store
	Log      *slog.Logger
	Hub      *events.Hub
	Dir      string // where archives are written
	DataDir  string
	Version  string
	// KeySource is how the master key is held: only a key Marrow generated
	// itself lives in a file it can copy.
	KeySource string

	mu sync.Mutex
}

// Config returns the saved settings with defaults filled in.
func (s *Service) Config(ctx context.Context) Config {
	c := Config{Enabled: true, IntervalHours: 24, Keep: 7}
	_, _ = s.Settings.Get(ctx, settingsKey, &c)
	return c
}

// SaveConfig validates and stores the settings.
func (s *Service) SaveConfig(ctx context.Context, c Config) error {
	if c.IntervalHours < 1 || c.IntervalHours > 24*30 {
		return errors.New("back up between once an hour and once a month")
	}
	if c.Keep < 1 || c.Keep > 365 {
		return errors.New("keep between 1 and 365 backups")
	}
	return s.Settings.Set(ctx, settingsKey, c)
}

// KeyFile is the master key file backups can carry, "" when the key is held
// somewhere Marrow cannot copy it from (the environment, a keyring).
func (s *Service) KeyFile() string {
	if s.KeySource != "generated" {
		return ""
	}
	p := filepath.Join(s.DataDir, "master.key")
	if _, err := os.Stat(p); err != nil {
		return ""
	}
	return p
}

// Create writes an archive now.
func (s *Service) Create(ctx context.Context, kind string) (Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var e Entry
	if err := os.MkdirAll(s.Dir, 0o750); err != nil {
		return e, fmt.Errorf("the backup folder cannot be created: %w", err)
	}
	now := time.Now().UTC()
	name := fmt.Sprintf("marrow-%s-%s.zip", now.Format("20060102-150405"), kind)
	final := filepath.Join(s.Dir, name)
	// Two in the same second must not share a file.
	for n := 2; ; n++ {
		if _, err := os.Stat(final); err != nil {
			break
		}
		name = fmt.Sprintf("marrow-%s-%s-%d.zip", now.Format("20060102-150405"), kind, n)
		final = filepath.Join(s.Dir, name)
	}
	snap := filepath.Join(s.Dir, "."+name+".db")
	part := final + ".part"
	defer os.Remove(snap)
	defer os.Remove(part)

	if err := s.DB.SnapshotTo(ctx, snap); err != nil {
		return e, fmt.Errorf("the database could not be copied: %w", err)
	}
	schema, err := s.DB.SchemaVersion(ctx)
	if err != nil {
		return e, err
	}
	cfg := s.Config(ctx)
	keyFile := ""
	if cfg.IncludeKey {
		keyFile = s.KeyFile()
	}
	man := Manifest{App: "marrow", Version: s.Version, SchemaVersion: schema, Kind: kind, CreatedAt: now.Format(time.RFC3339), IncludesKey: keyFile != "", KeySource: s.KeySource}

	f, err := os.OpenFile(part, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return e, err
	}
	zw := zip.NewWriter(f)
	add := func(name, src string) error {
		in, err := os.Open(src)
		if err != nil {
			return err
		}
		defer in.Close()
		w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: now})
		if err != nil {
			return err
		}
		_, err = io.Copy(w, in)
		return err
	}
	err = func() error {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: "manifest.json", Method: zip.Deflate, Modified: now})
		if err != nil {
			return err
		}
		b, _ := json.MarshalIndent(man, "", "  ")
		if _, err := w.Write(b); err != nil {
			return err
		}
		if err := add("marrow.db", snap); err != nil {
			return err
		}
		if keyFile != "" {
			if err := add("master.key", keyFile); err != nil {
				return err
			}
		}
		return zw.Close()
	}()
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return e, fmt.Errorf("the archive could not be written: %w", err)
	}
	if err := os.Rename(part, final); err != nil {
		return e, err
	}
	fi, _ := os.Stat(final)
	e = Entry{Name: name, Path: final, Kind: kind, SchemaVersion: schema, CreatedAt: now.Unix()}
	if fi != nil {
		e.Size = fi.Size()
	}
	res, err := s.DB.ExecContext(ctx, `INSERT INTO backups (path, kind, size_bytes, schema_version, created_at) VALUES (?, ?, ?, ?, ?)`, final, kind, e.Size, schema, e.CreatedAt)
	if err != nil {
		return e, err
	}
	e.ID, _ = res.LastInsertId()
	s.prune(ctx, map[string]int{"scheduled": cfg.Keep, SnapshotKind: keepSnapshots})
	return e, nil
}

// List returns known backups, newest first. Rows whose file has gone are
// forgotten.
func (s *Service) List(ctx context.Context) ([]Entry, error) {
	rows, err := s.DB.Rows(ctx, `SELECT id, path, kind, size_bytes, schema_version, created_at FROM backups ORDER BY created_at DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	out := make([]Entry, 0, len(rows))
	for _, r := range rows {
		e := Entry{}
		e.ID, _ = r["id"].(int64)
		e.Path, _ = r["path"].(string)
		e.Kind, _ = r["kind"].(string)
		e.Size, _ = r["size_bytes"].(int64)
		v, _ := r["schema_version"].(int64)
		e.SchemaVersion = int(v)
		e.CreatedAt, _ = r["created_at"].(int64)
		e.Name = filepath.Base(e.Path)
		if _, err := os.Stat(e.Path); err != nil {
			_, _ = s.DB.ExecContext(ctx, `DELETE FROM backups WHERE id = ?`, e.ID)
			continue
		}
		out = append(out, e)
	}
	return out, nil
}

// Get returns one backup.
func (s *Service) Get(ctx context.Context, id int64) (Entry, error) {
	list, err := s.List(ctx)
	if err != nil {
		return Entry{}, err
	}
	for _, e := range list {
		if e.ID == id {
			return e, nil
		}
	}
	return Entry{}, sql.ErrNoRows
}

// Delete removes a backup and its file.
func (s *Service) Delete(ctx context.Context, id int64) error {
	e, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	// Only ever delete inside the backup folder, whatever the row says.
	if rel, err := filepath.Rel(s.Dir, e.Path); err == nil && !strings.HasPrefix(rel, "..") {
		if err := os.Remove(e.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	_, err = s.DB.ExecContext(ctx, `DELETE FROM backups WHERE id = ?`, id)
	return err
}

// SnapshotKind marks the copy of the database taken before an update changes
// it, and keepSnapshots is how many of those are kept.
const (
	SnapshotKind  = "pre-migration"
	keepSnapshots = 3
)

// SnapshotName is the file name for a copy of a database with the given
// schema, taken before an update.
func SnapshotName(schema int, at time.Time) string {
	return fmt.Sprintf("pre-migration-v%d-%s.db", schema, at.UTC().Format("20060102-150405"))
}

// FailedSnapshotName is what the copy is called once the update it was for has
// failed. The name is the same each time, so that a Marrow which is restarted
// over and over does not fill the disk.
func FailedSnapshotName(schema int) string {
	return fmt.Sprintf("pre-migration-v%d-failed-update.db", schema)
}

var snapshotName = regexp.MustCompile(`^pre-migration-v(\d+)-(\d{8}-\d{6})\.db$`)

// Snapshots finds the copies taken before updates in a backup folder, newest
// first. It works from the file names, so it needs no database.
func Snapshots(dir string) []Entry {
	files, _ := os.ReadDir(dir)
	var out []Entry
	for _, f := range files {
		m := snapshotName.FindStringSubmatch(f.Name())
		if m == nil {
			continue
		}
		schema, err := strconv.Atoi(m[1])
		at, terr := time.Parse("20060102-150405", m[2])
		fi, ferr := f.Info()
		if err != nil || terr != nil || ferr != nil {
			continue
		}
		out = append(out, Entry{Name: f.Name(), Path: filepath.Join(dir, f.Name()), Kind: SnapshotKind, Size: fi.Size(), SchemaVersion: schema, CreatedAt: at.Unix()})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	return out
}

// TidySnapshots lists the pre-update copies the database does not know about
// (it forgets them when one of them is restored) and removes all but the
// newest few.
func (s *Service) TidySnapshots(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.List(ctx) // forgets files that have gone or moved
	if err != nil {
		return
	}
	known := map[string]bool{}
	for _, e := range list {
		known[e.Name] = true // the name, not the path: the folder can be written in two ways
	}
	for _, e := range Snapshots(s.Dir) {
		if known[e.Name] {
			continue
		}
		if _, err := s.DB.ExecContext(ctx, `INSERT INTO backups (path, kind, size_bytes, schema_version, created_at) VALUES (?, ?, ?, ?, ?)`, e.Path, e.Kind, e.Size, e.SchemaVersion, e.CreatedAt); err != nil {
			s.Log.Warn("snapshot not listed", "backup", e.Name, "err", err)
		}
	}
	s.prune(ctx, map[string]int{SnapshotKind: keepSnapshots})
}

// prune keeps the newest few of each kind that has a limit. Manual backups are
// the user's to delete.
func (s *Service) prune(ctx context.Context, keep map[string]int) {
	list, err := s.List(ctx)
	if err != nil {
		return
	}
	seen := map[string]int{}
	for _, e := range list {
		limit, limited := keep[e.Kind]
		if !limited {
			continue
		}
		seen[e.Kind]++
		if seen[e.Kind] > limit {
			if err := s.Delete(ctx, e.ID); err != nil {
				s.Log.Warn("old backup not removed", "backup", e.Name, "err", err)
			}
		}
	}
}

// RunScheduled makes a backup when one is due.
func (s *Service) RunScheduled(ctx context.Context) error {
	cfg := s.Config(ctx)
	if !cfg.Enabled {
		return nil
	}
	var last sql.NullInt64
	_ = s.DB.QueryRowContext(ctx, `SELECT MAX(created_at) FROM backups WHERE kind IN ('scheduled', 'manual')`).Scan(&last)
	if last.Valid && time.Since(time.Unix(last.Int64, 0)) < time.Duration(cfg.IntervalHours)*time.Hour {
		return nil
	}
	e, err := s.Create(ctx, "scheduled")
	if err != nil {
		if s.Hub != nil {
			s.Hub.Notify("backup", "Backup failed", err.Error(), nil)
		}
		return err
	}
	s.Log.Info("backup written", "file", e.Name, "bytes", e.Size)
	return nil
}

// LastGood returns when the newest backup was made, zero if never.
func (s *Service) LastGood(ctx context.Context) time.Time {
	list, err := s.List(ctx)
	if err != nil || len(list) == 0 {
		return time.Time{}
	}
	return time.Unix(list[0].CreatedAt, 0)
}

// ------------------------------------------------------------------ restore

// RestoreResult says what a restore did.
type RestoreResult struct {
	Manifest    Manifest
	PreviousDB  string // where the replaced database was moved, "" if none
	KeyRestored bool
	KeyNeeded   bool // the archive has no key and none is present
}

// Inspect reads an archive's manifest. A bare .db snapshot (as taken before
// a migration) has none and returns a zero manifest with ok=false.
func Inspect(archive string) (m Manifest, ok bool, err error) {
	zr, err := zip.OpenReader(archive)
	if err != nil {
		if isSQLite(archive) {
			return Manifest{App: "marrow", Kind: "snapshot"}, false, nil
		}
		return m, false, errors.New("that file is not a Marrow backup")
	}
	defer zr.Close()
	for _, f := range zr.File {
		if f.Name != "manifest.json" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return m, false, err
		}
		defer rc.Close()
		if err := json.NewDecoder(io.LimitReader(rc, 1<<20)).Decode(&m); err != nil || m.App != "marrow" {
			return m, false, errors.New("that file is not a Marrow backup")
		}
		return m, true, nil
	}
	return m, false, errors.New("that archive has no manifest: it is not a Marrow backup")
}

func isSQLite(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, 16)
	_, _ = io.ReadFull(f, head)
	return string(head) == "SQLite format 3\x00"
}

// Restore replaces the database at dbPath with the one in archive. The server
// must not be running. The current database is kept beside the new one.
func Restore(ctx context.Context, archive, dbPath, dataDir string) (RestoreResult, error) {
	var res RestoreResult
	man, isZip, err := Inspect(archive)
	if err != nil {
		return res, err
	}
	res.Manifest = man
	migrations, err := db.Migrations()
	if err != nil {
		return res, err
	}
	known := db.Known(migrations)
	newer := func(schema int) error {
		return fmt.Errorf("that backup was made by a newer Marrow (schema %d, this build knows %d). Upgrade Marrow first", schema, known)
	}
	if man.SchemaVersion > known {
		return res, newer(man.SchemaVersion)
	}
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o750); err != nil {
		return res, err
	}
	staged := dbPath + ".restoring"
	defer os.Remove(staged)
	var key []byte
	if !isZip {
		if err := copyFile(archive, staged); err != nil {
			return res, err
		}
	} else {
		zr, err := zip.OpenReader(archive)
		if err != nil {
			return res, err
		}
		defer zr.Close()
		found := false
		for _, f := range zr.File {
			switch f.Name {
			case "marrow.db":
				if err := extract(f, staged); err != nil {
					return res, fmt.Errorf("the database could not be unpacked: %w", err)
				}
				found = true
			case "master.key":
				rc, err := f.Open()
				if err != nil {
					return res, err
				}
				key, err = io.ReadAll(io.LimitReader(rc, 4096))
				rc.Close()
				if err != nil {
					return res, err
				}
			}
		}
		if !found {
			return res, errors.New("that archive has no database in it")
		}
	}
	// Prove the database opens and is sound before anything is replaced.
	if err := check(ctx, staged); err != nil {
		return res, fmt.Errorf("the database in that backup is damaged: %w", err)
	}
	// A bare snapshot has no manifest to say so.
	if st, err := db.Peek(ctx, staged, known); err != nil {
		return res, fmt.Errorf("the database in that backup cannot be read: %w", err)
	} else if st.Newer != nil {
		return res, newer(st.Schema)
	}
	SameOwner(staged, dataDir)

	stamp := time.Now().UTC().Format("20060102-150405")
	if _, err := os.Stat(dbPath); err == nil {
		res.PreviousDB = dbPath + ".before-restore-" + stamp
		if err := os.Rename(dbPath, res.PreviousDB); err != nil {
			return res, fmt.Errorf("the current database could not be moved aside: %w", err)
		}
	}
	// A leftover write-ahead log belongs to the old database, and may hold its
	// latest changes, so it goes with it.
	if res.PreviousDB != "" {
		_ = os.Rename(dbPath+"-wal", res.PreviousDB+"-wal")
	}
	_ = os.Remove(dbPath + "-wal")
	_ = os.Remove(dbPath + "-shm")
	if err := os.Rename(staged, dbPath); err != nil {
		if res.PreviousDB != "" {
			_ = os.Rename(res.PreviousDB+"-wal", dbPath+"-wal")
			_ = os.Rename(res.PreviousDB, dbPath)
		}
		return res, err
	}

	keyPath := filepath.Join(dataDir, "master.key")
	current, haveKey := os.ReadFile(keyPath)
	switch {
	case len(key) > 0 && (haveKey != nil || strings.TrimSpace(string(current)) != strings.TrimSpace(string(key))):
		if haveKey == nil {
			_ = os.Rename(keyPath, keyPath+".before-restore-"+stamp)
		}
		if err := os.WriteFile(keyPath, key, 0o600); err != nil {
			return res, fmt.Errorf("the database was restored but the master key could not be written: %w", err)
		}
		SameOwner(keyPath, dataDir)
		res.KeyRestored = true
	case len(key) == 0 && haveKey != nil && man.KeySource == "generated":
		res.KeyNeeded = true
	}
	return res, nil
}

// PutBack makes the database at dbPath a copy of a snapshot again. Nothing may
// have the database open. The snapshot stays where it is.
func PutBack(snapshot, dbPath string) error {
	staged := dbPath + ".restoring"
	defer os.Remove(staged)
	if err := copyFile(snapshot, staged); err != nil {
		return err
	}
	SameOwner(staged, filepath.Dir(dbPath))
	// The log belongs to the database being replaced, and would be played into
	// the new one if it were still there.
	for _, p := range []string{dbPath + "-wal", dbPath + "-shm"} {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return os.Rename(staged, dbPath)
}

func extract(f *zip.File, dst string) error {
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	return finish(out, rc)
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	return finish(out, in)
}

// finish fills a new file and makes sure it has reached the disk.
func finish(out *os.File, in io.Reader) error {
	_, err := io.Copy(out, in)
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}

// check opens a database file read-only and runs SQLite's integrity check.
func check(ctx context.Context, path string) error {
	if !isSQLite(path) {
		return errors.New("not a SQLite database")
	}
	d, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?mode=ro")
	if err != nil {
		return err
	}
	defer d.Close()
	var result string
	if err := d.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return errors.New(result)
	}
	var n int
	if err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'settings'`).Scan(&n); err != nil || n == 0 {
		return errors.New("it is not a Marrow database")
	}
	return nil
}
