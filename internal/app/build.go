package app

import (
	"context"
	"github.com/usersaynoso/marrow/internal/engine"
	"github.com/usersaynoso/marrow/internal/subtitles"
	"time"

	"github.com/usersaynoso/marrow/internal/backup"
	"github.com/usersaynoso/marrow/internal/importer"
	"github.com/usersaynoso/marrow/internal/library"
	"github.com/usersaynoso/marrow/internal/lists"
	"github.com/usersaynoso/marrow/internal/logx"
	"github.com/usersaynoso/marrow/internal/mediafiles"
	"github.com/usersaynoso/marrow/internal/mediasync"
	"github.com/usersaynoso/marrow/internal/metadata"
	"github.com/usersaynoso/marrow/internal/notify"
	"github.com/usersaynoso/marrow/internal/player"
	"github.com/usersaynoso/marrow/internal/portal"
	"github.com/usersaynoso/marrow/internal/requests"
	"github.com/usersaynoso/marrow/internal/sched"
	"github.com/usersaynoso/marrow/internal/scoring"
	"github.com/usersaynoso/marrow/internal/storage"
	"github.com/usersaynoso/marrow/internal/trakt"
	"github.com/usersaynoso/marrow/internal/tunnel"
	"github.com/usersaynoso/marrow/internal/update"
	"github.com/usersaynoso/marrow/internal/watch"
	"github.com/usersaynoso/marrow/internal/watched"
)

// Features are the services built on top of the core ones.
type Features struct {
	Sched    *sched.Scheduler
	Meta     *metadata.TMDB
	Presets  *scoring.Store
	Library  *library.Service
	Requests *requests.Service
	Lists    *lists.Service
	Portal   *portal.Service
	Engine   *engine.Engine
	Subs     *subtitles.Service
	Store    *storage.Manager
	Files    *mediafiles.Service
	Updates  *update.Service
	Watch    *watch.Service
	Importer *importer.Service
	Sync     *mediasync.Service
	Player   *player.Service
	Watched  *watched.Service
	Trakt    *trakt.Service
	Notify   *notify.Service
	Backups  *backup.Service
	Tunnel   *tunnel.Service
}

// storedMetadata is the "metadata" settings key: keys encrypted at rest.
type storedMetadata struct {
	TMDBKeyEnc string `json:"tmdb_api_key_enc"`
	TVDBKeyEnc string `json:"tvdb_api_key_enc"`
	Language   string `json:"language"`
	Region     string `json:"region"`
	ProxyURL   string `json:"proxy_url"`
}

const metadataKey = "metadata"

// MetadataConfig returns the metadata settings with keys in clear text.
func (a *App) MetadataConfig(ctx context.Context) metadata.Config {
	var st storedMetadata
	_, _ = a.Settings.Get(ctx, metadataKey, &st)
	c := metadata.Config{Language: st.Language, Region: st.Region, ProxyURL: st.ProxyURL}
	if c.Language == "" {
		c.Language = "en-GB"
	}
	if c.Region == "" {
		c.Region = "GB"
	}
	if st.TMDBKeyEnc != "" {
		c.TMDBKey, _ = a.Box.Decrypt(st.TMDBKeyEnc)
	}
	if st.TVDBKeyEnc != "" {
		c.TVDBKey, _ = a.Box.Decrypt(st.TVDBKeyEnc)
	}
	return c
}

// SaveMetadataConfig stores the metadata settings, encrypting the keys.
func (a *App) SaveMetadataConfig(ctx context.Context, c metadata.Config) error {
	st := storedMetadata{Language: c.Language, Region: c.Region, ProxyURL: c.ProxyURL}
	var err error
	if c.TMDBKey != "" {
		logx.RegisterSecret(c.TMDBKey)
		if st.TMDBKeyEnc, err = a.Box.Encrypt(c.TMDBKey); err != nil {
			return err
		}
	}
	if c.TVDBKey != "" {
		logx.RegisterSecret(c.TVDBKey)
		if st.TVDBKeyEnc, err = a.Box.Encrypt(c.TVDBKey); err != nil {
			return err
		}
	}
	return a.Settings.Set(ctx, metadataKey, st)
}

// LibraryDefaults is the "library.defaults" settings key.
type LibraryDefault struct {
	PresetID         *int64 `json:"preset_id"`
	StorageBackendID *int64 `json:"storage_backend_id"`
	RootPath         string `json:"root_path"`
}
type LibraryDefaults struct {
	Movie LibraryDefault `json:"movie"`
	TV    LibraryDefault `json:"tv"`
}

const LibraryDefaultsKey = "library.defaults"

// libraryDefaults resolves where a new item goes when the caller does not
// say: the saved default, else the first preset and the first root folder
// for that media type.
func (a *App) libraryDefaults(ctx context.Context, mediaType string) (*int64, *int64, string) {
	var all LibraryDefaults
	_, _ = a.Settings.Get(ctx, LibraryDefaultsKey, &all)
	d := all.Movie
	if mediaType == "tv" {
		d = all.TV
	}
	exists := func(table string, id *int64) bool {
		if id == nil {
			return false
		}
		var n int
		_ = a.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table+` WHERE id = ?`, *id).Scan(&n)
		return n > 0
	}
	if !exists("presets", d.PresetID) {
		d.PresetID = nil
		var id int64
		if a.DB.QueryRowContext(ctx, `SELECT id FROM presets ORDER BY is_builtin DESC, id LIMIT 1`).Scan(&id) == nil {
			d.PresetID = &id
		}
	}
	if !exists("storage_backends", d.StorageBackendID) || d.RootPath == "" {
		d.StorageBackendID, d.RootPath = nil, ""
		var id int64
		var path string
		if a.DB.QueryRowContext(ctx, `SELECT storage_backend_id, path FROM root_folders WHERE media_type = ? ORDER BY id LIMIT 1`, mediaType).Scan(&id, &path) == nil {
			d.StorageBackendID, d.RootPath = &id, path
		}
	}
	return d.PresetID, d.StorageBackendID, d.RootPath
}

// build constructs the feature services on top of the core ones.
func (a *App) build(ctx context.Context) error {
	a.Sched = sched.New(a.Log)
	a.Meta = metadata.NewTMDB(a.DB, func() metadata.Config { return a.MetadataConfig(context.Background()) })
	a.Presets = &scoring.Store{DB: a.DB}
	if err := a.Presets.EnsureBuiltins(ctx); err != nil {
		return err
	}
	a.Library = &library.Service{DB: a.DB, Meta: a.Meta, Hub: a.Hub, Log: a.Log, Defaults: a.libraryDefaults}
	a.Requests = &requests.Service{DB: a.DB, Settings: a.Settings, Library: a.Library, Meta: a.Meta, Hub: a.Hub}
	a.Lists = lists.New(a.DB, a.Box, a.Meta, a.Library, a.Log)
	a.Portal = portal.New(a.DB, a.Hub)

	a.Sched.Add(sched.Job{Name: "portal.health", Label: "Check portal tiles", Every: 2 * time.Minute, Jitter: 0.2, Run: a.Portal.CheckAll})
	a.Sched.Add(sched.Job{Name: "lists.sync", Label: "Sync import lists", Every: 10 * time.Minute, Jitter: 0.2, StartDelay: 45 * time.Second, Run: func(ctx context.Context) error {
		if a.Meta.Configured() {
			a.Lists.SyncDue(ctx)
		}
		return nil
	}})
	a.Sched.Add(sched.Job{Name: "metadata.refresh", Label: "Refresh metadata", Every: time.Hour, Jitter: 0.3, StartDelay: 2 * time.Minute, Run: func(ctx context.Context) error {
		if a.Meta.Configured() {
			a.Library.RefreshStale(ctx, 40)
			a.Meta.PurgeCache(ctx, false)
		}
		return nil
	}})
	return a.buildPhase3(ctx)
}

// Start launches background workers. Only the server calls it; marrowctl
// builds an App without starting anything.
func (a *App) Start(ctx context.Context) {
	go a.Requests.Run(ctx)
	a.Sched.Start(ctx)
	a.startPhase3(ctx)
}
