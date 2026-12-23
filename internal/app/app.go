// Package app wires every Marrow service together. Both the server and
// marrowctl build an App; the server then starts its background workers.
package app

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/usersaynoso/marrow/internal/auth"
	"github.com/usersaynoso/marrow/internal/config"
	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/doctor"
	"github.com/usersaynoso/marrow/internal/events"
	"github.com/usersaynoso/marrow/internal/logx"
	"github.com/usersaynoso/marrow/internal/secrets"
	"github.com/usersaynoso/marrow/internal/settings"
)

// App holds the shared services.
type App struct {
	Cfg      config.Config
	Runtime  config.Runtime
	DB       *db.DB
	Settings *settings.Store
	Box      *secrets.Box
	Hub      *events.Hub
	Log      *slog.Logger
	Auth     *auth.Service
	Features

	closers []func()

	healthMu   sync.Mutex
	failing    map[string]bool
	lastHealth *doctor.Report
}

// New opens the database, applies migrations (snapshotting first when an
// existing schema is being upgraded) and builds the core services.
func New(cfg config.Config) (*App, error) {
	if err := os.MkdirAll(cfg.DataDir, 0o750); err != nil {
		return nil, fmt.Errorf("data directory: %w", err)
	}
	hub := events.NewHub()
	log := logx.New(os.Stderr, cfg.LogLevel, hub)
	slog.SetDefault(log)

	box, err := secrets.New(secrets.Options{Key: cfg.MasterKey, KeyFile: cfg.MasterKeyFile, UseKeyring: cfg.UseKeyring, DataDir: cfg.DataDir})
	if err != nil {
		return nil, fmt.Errorf("master key: %w", err)
	}
	d, err := db.Open(cfg.DBPath)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	ctx := context.Background()
	var snapshot string
	var fromVersion int
	applied, err := d.Migrate(ctx, func(from, to int) error {
		fromVersion = from
		snapshot = filepath.Join(cfg.DataDir, "backups", fmt.Sprintf("pre-migration-v%d-%s.db", from, time.Now().UTC().Format("20060102-150405")))
		log.Info("taking pre-migration snapshot", "from", from, "to", to, "path", snapshot)
		return d.SnapshotTo(ctx, snapshot)
	})
	if err != nil {
		d.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	if snapshot != "" {
		var size int64
		if fi, err := os.Stat(snapshot); err == nil {
			size = fi.Size()
		}
		_, _ = d.ExecContext(ctx, `INSERT INTO backups (path, kind, size_bytes, schema_version, created_at) VALUES (?, 'pre-migration', ?, ?, ?)`, snapshot, size, fromVersion, db.Now())
	}
	if applied > 0 {
		log.Info("database migrated", "applied", applied)
	}
	st := settings.New(d)
	a := &App{
		Cfg: cfg, Runtime: config.Detect(), DB: d, Settings: st, Box: box, Hub: hub, Log: log,
		Auth: auth.NewService(d, st, box),
	}
	if err := a.build(ctx); err != nil {
		d.Close()
		return nil, err
	}
	return a, nil
}

// OnClose registers a shutdown hook, run in reverse order.
func (a *App) OnClose(fn func()) { a.closers = append(a.closers, fn) }

// Close stops services and closes the database.
func (a *App) Close() {
	for i := len(a.closers) - 1; i >= 0; i-- {
		a.closers[i]()
	}
	_ = a.DB.Close()
}
