package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/usersaynoso/marrow/internal/backup"
	"github.com/usersaynoso/marrow/internal/config"
	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/scoring"
	"github.com/usersaynoso/marrow/internal/storage"
)

// Replaced by tests.
var (
	migrations = db.Migrations
	freeAt     = storage.FreeAt
)

// checkNotNewer stops an older Marrow from starting on a database a newer one
// has changed. It runs before anything in the data folder is touched.
func checkNotNewer(ctx context.Context, cfg config.Config) error {
	migs, err := migrations()
	if err != nil {
		return err
	}
	st, err := db.Peek(ctx, cfg.DBPath, db.Known(migs))
	if err != nil {
		// A new installation, or a file that cannot be read this way: opening
		// it properly will say what is wrong, and checks the number again.
		return nil
	}
	if st.Newer != nil {
		return newerMessage(cfg, st.Newer)
	}
	return nil
}

func newerMessage(cfg config.Config, e *db.NewerError) error {
	by, need := "a newer version of Marrow", "that version or a newer one"
	if e.LastVersion != "" {
		by += " (" + e.LastVersion + ")"
	}
	if e.NeedVersion != "" {
		need = "Marrow " + e.NeedVersion + " or newer"
	}
	msg := fmt.Sprintf("this data folder was last used by %s. Its database is at schema %d and this version (%s) only knows up to %d, so Marrow has stopped and changed nothing. Install %s.",
		by, e.Have, config.Version, e.Known, need)
	for _, s := range backup.Snapshots(backupDir(cfg)) {
		if s.SchemaVersion <= e.Known {
			msg += fmt.Sprintf(" To stay on this version instead, put back the copy of the database made before the update, which loses anything done since: marrowctl backup restore \"%s\"", absolute(s.Path))
			break
		}
	}
	return errors.New(msg)
}

func backupDir(cfg config.Config) string { return filepath.Join(cfg.DataDir, "backups") }

func absolute(p string) string {
	if a, err := filepath.Abs(p); err == nil {
		return a
	}
	return p
}

// openDatabase opens the database and brings it up to date. Before anything
// changes in an existing one, a copy is put in the backups folder and proved
// readable. If the update fails, the database is left as it was before.
func openDatabase(ctx context.Context, cfg config.Config, log *slog.Logger) (*db.DB, error) {
	migs, err := migrations()
	if err != nil {
		return nil, err
	}
	d, err := db.Open(cfg.DBPath)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	var snapshot string
	from, err := d.SchemaVersion(ctx)
	if err != nil {
		d.Close()
		return nil, fmt.Errorf("the database cannot be read: %w", err)
	}
	applied, err := d.Update(ctx, db.Update{Migrations: migs, AppVersion: config.Version, Before: func(have, to int) error {
		log.Info("updating the database: taking a copy first", "from", have, "to", to)
		var err error
		snapshot, err = takeSnapshot(ctx, cfg, d, have)
		return err
	}})
	if err != nil {
		d.Close()
		var newer *db.NewerError
		if errors.As(err, &newer) {
			return nil, newerMessage(cfg, newer)
		}
		return nil, updateFailed(ctx, cfg, err, snapshot, from)
	}
	if snapshot != "" {
		size := int64(0)
		if fi, err := os.Stat(snapshot); err == nil {
			size = fi.Size()
		}
		// Never older than the ones already there, even on a machine whose clock
		// is not set yet: the oldest are removed.
		if _, err := d.ExecContext(ctx, `INSERT INTO backups (path, kind, size_bytes, schema_version, created_at)
			VALUES (?1, ?2, ?3, ?4, MAX(?5, (SELECT COALESCE(MAX(created_at), 0) + 1 FROM backups WHERE kind = ?2)))`, snapshot, backup.SnapshotKind, size, from, db.Now()); err != nil {
			log.Warn("snapshot not listed", "err", err)
		}
		// Copies from attempts at this update that failed hold nothing more.
		for v := 0; v <= from; v++ {
			_ = os.Remove(filepath.Join(backupDir(cfg), backup.FailedSnapshotName(v)))
		}
	}
	if applied > 0 {
		log.Info("database up to date", "applied", applied, "schema", db.Known(migs))
	}
	return d, nil
}

// takeSnapshot writes a copy of the database to the backups folder and checks
// it. The file only gets its name once it is known to be good.
func takeSnapshot(ctx context.Context, cfg config.Config, d *db.DB, schema int) (string, error) {
	dir := backupDir(cfg)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", fmt.Errorf("the backups folder cannot be made: %w", err)
	}
	if err := enoughSpace(ctx, cfg, dir); err != nil {
		return "", err
	}
	// Left by a copy that was cut off, long enough ago not to be under way.
	if old, _ := filepath.Glob(filepath.Join(dir, "pre-migration-*.part")); len(old) > 0 {
		for _, p := range old {
			if fi, err := os.Stat(p); err == nil && time.Since(fi.ModTime()) > time.Hour {
				_ = os.Remove(p)
			}
		}
	}
	at := time.Now()
	path := filepath.Join(dir, backup.SnapshotName(schema, at))
	for ; exists(path); path = filepath.Join(dir, backup.SnapshotName(schema, at)) {
		at = at.Add(time.Second)
	}
	part := fmt.Sprintf("%s.%d.part", path, os.Getpid())
	defer os.Remove(part)
	if err := d.SnapshotTo(ctx, part); err != nil {
		return "", fmt.Errorf("the database could not be copied to %s: %w", dir, err)
	}
	if err := db.CheckFile(ctx, part, schema); err != nil {
		return "", fmt.Errorf("the copy of the database could not be read back: %w", err)
	}
	backup.SameOwner(part, cfg.DataDir)
	if err := os.Rename(part, path); err != nil {
		return "", err
	}
	return path, nil
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// enoughSpace makes sure there is room for the copy and for the update itself,
// which can need as much again while it runs.
func enoughSpace(ctx context.Context, cfg config.Config, dir string) error {
	var size int64
	for _, p := range []string{cfg.DBPath, cfg.DBPath + "-wal"} {
		if fi, err := os.Stat(p); err == nil {
			size += fi.Size()
		}
	}
	need := 2*size + 20<<20
	for _, p := range []string{dir, filepath.Dir(cfg.DBPath)} {
		// Some network and container file systems report nothing; that is no
		// reason to stop.
		free, total, err := freeAt(ctx, p)
		if err == nil && total > 0 && free < need {
			return fmt.Errorf("there is not enough free space: updating needs %s in %s and there is %s. Free some space, then start Marrow again", scoring.HumanBytes(need), absolute(p), scoring.HumanBytes(free))
		}
	}
	return nil
}

// updateFailed makes sure the database is as it was before a failed update and
// says so. The database must be closed.
//
// The update runs in one transaction, so there is normally nothing to put
// back. The copy is only needed if part of the update was kept all the same.
func updateFailed(ctx context.Context, cfg config.Config, cause error, snapshot string, from int) error {
	reason := strings.TrimRight(cause.Error(), ".")
	if from == 0 {
		return fmt.Errorf("the database could not be set up: %s. Details are in %s", reason, logPlace(cfg))
	}
	if errors.Is(cause, db.ErrDamaged) {
		reason += ". Put back your newest good backup with marrowctl backup restore FILE, then start Marrow again"
	}
	kept := ""
	if snapshot != "" {
		st, err := db.Peek(ctx, cfg.DBPath, from)
		if err != nil || st.Updating {
			if err := backup.PutBack(snapshot, cfg.DBPath); err != nil {
				return fmt.Errorf("the database could not be updated (%s), and putting it back as it was failed too: %w. Do not start Marrow again yet. A good copy from just before the update is at %s: with Marrow stopped, run marrowctl backup restore \"%s\"", reason, err, absolute(snapshot), absolute(snapshot))
			}
		}
		// One name for every failed attempt: a service that keeps restarting
		// must not leave a copy each time.
		failed := filepath.Join(backupDir(cfg), backup.FailedSnapshotName(from))
		if os.Rename(snapshot, failed) == nil {
			snapshot = failed
		}
		kept = fmt.Sprintf(" A copy of the database from just before the update is at %s.", absolute(snapshot))
	}
	return fmt.Errorf("the database could not be updated, so Marrow has not started. Nothing was changed: your library and settings are as they were, and the version of Marrow you had before will still work. What went wrong: %s.%s Details are in %s", reason, kept, logPlace(cfg))
}

// logPlace says where this process's log can be read.
func logPlace(cfg config.Config) string {
	rt := config.Detect()
	switch {
	case config.Mode == "desktop":
		return absolute(filepath.Join(cfg.DataDir, "logs", "marrow.log"))
	case rt.InContainer:
		return "the container's log (docker logs)"
	case rt.Service == "systemd":
		return "the service's log (journalctl -u marrow)"
	}
	return "the log above"
}
