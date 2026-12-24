package app

import (
	"context"
	"errors"
	"net"
	"path"
	"time"

	"github.com/usersaynoso/marrow/internal/importer"
	"github.com/usersaynoso/marrow/internal/mediafiles"
	"github.com/usersaynoso/marrow/internal/mediasync"
	"github.com/usersaynoso/marrow/internal/player"
	"github.com/usersaynoso/marrow/internal/sched"
	"github.com/usersaynoso/marrow/internal/scoring"
	"github.com/usersaynoso/marrow/internal/storage"
	"github.com/usersaynoso/marrow/internal/subtitles"
	"github.com/usersaynoso/marrow/internal/watched"
)

// loopbackURL is the address this server can reach itself on. ffmpeg uses it
// to read files that are not on a local disk.
func loopbackURL(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || port == "" {
		return ""
	}
	if ip := net.ParseIP(host); host == "" || host == "localhost" || (ip != nil && ip.IsUnspecified()) {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port)
}

// buildPhase4 adds storage, the importer, the trash, media-server sync and
// the player.
func (a *App) buildPhase4(ctx context.Context) error {
	a.Store = storage.NewManager(a.DB, a.Box)
	if err := a.Store.EnsureLocal(ctx); err != nil {
		return err
	}
	a.Sync = &mediasync.Service{DB: a.DB, Box: a.Box, Log: a.Log}
	a.Files = &mediafiles.Service{DB: a.DB, Store: a.Store, Settings: a.Settings, Log: a.Log, Hub: a.Hub, Loopback: loopbackURL(a.Cfg.Addr),
		OnChanged: func(ctx context.Context, itemID int64) {
			if err := a.Library.RecomputeStatus(ctx, itemID); err != nil {
				a.Log.Debug("status not recomputed", "item", itemID, "err", err)
			}
		},
		OnRemoved: func(_ context.Context, backendID int64, dir string) {
			go func() {
				bg, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
				defer cancel()
				a.refreshServers(bg, backendID, dir)
			}()
		},
		History: a.Engine.History}
	a.Subs.Files = a.Files

	a.Player = &player.Service{Files: a.Files, Log: a.Log, FFmpeg: a.Cfg.FFmpegPath, FFprobe: a.Cfg.FFprobePath, CacheDir: a.Cfg.Sub("cache", "hls")}
	a.Player.Close() // clear segments left behind by a crash
	a.OnClose(a.Player.Close)
	a.Watched = &watched.Service{DB: a.DB, Hub: a.Hub}

	a.Importer = &importer.Service{DB: a.DB, Log: a.Log, Hub: a.Hub, Store: a.Store, Files: a.Files, Queue: a.Engine, Subs: a.Subs, FFprobe: a.Cfg.FFprobePath,
		Tier: func(ctx context.Context, presetID int64, resolution int, source string) int {
			if p, err := a.Presets.Get(ctx, presetID); err == nil {
				return p.TierOf(resolution, source)
			}
			if list, err := a.Presets.List(ctx); err == nil && len(list) > 0 {
				return list[0].TierOf(resolution, source)
			}
			return 0
		},
		Smaller: func(ctx context.Context, presetID int64, fresh, held int64) bool {
			p, err := a.Presets.Get(ctx, presetID)
			return err == nil && p.TieBreakers.SmallerReplaces && scoring.SmallerEnough(fresh, held)
		},
		Recompute: func(ctx context.Context, itemID int64) { _ = a.Library.RecomputeStatus(ctx, itemID) },
		AfterImport: func(ctx context.Context, _ int64, fileIDs []int64) {
			seen := map[string]bool{}
			for _, id := range fileIDs {
				if _, err := a.Subs.ScanEmbedded(ctx, id); err != nil && !errors.Is(err, subtitles.ErrNoFFmpeg) {
					a.Log.Debug("embedded subtitles not scanned", "file", id, "err", err)
				}
				if added, err := a.Subs.Fetch(ctx, id); err != nil {
					a.Log.Warn("subtitles not fetched", "file", id, "err", err)
				} else if len(added) > 0 {
					a.Log.Info("subtitles added", "file", id, "languages", added)
				}
				if l, err := a.Files.Locate(ctx, id); err == nil && !seen[l.Key] {
					seen[l.Key] = true
					a.refreshServers(ctx, l.BackendID, path.Dir(l.Key))
				}
			}
		}}
	a.Engine.OnCompleted = a.Importer.OnCompleted

	a.Sched.Add(sched.Job{Name: "import.pending", Label: "Import finished downloads", Every: 2 * time.Minute, StartDelay: 20 * time.Second, Run: a.Importer.ImportPending})
	a.Sched.Add(sched.Job{Name: "trash.purge", Label: "Empty expired files from the trash", Every: time.Hour, Jitter: 0.2, StartDelay: 5 * time.Minute, Run: a.Files.PurgeExpired})
	a.Sched.Add(sched.Job{Name: "files.verify", Label: "Check library files are still there", Every: 15 * time.Minute, Jitter: 0.2, StartDelay: 90 * time.Second, Run: a.Files.VerifyJob})
	a.Sched.Add(sched.Job{Name: "player.reap", Label: "Close idle playback sessions", Every: time.Minute, StartDelay: time.Minute, Run: a.Player.Reap})
	return a.buildPhase5(ctx)
}

// refreshServers tells the media servers a library folder changed. Only
// folders on this machine's disks are announced: a media server cannot scan
// a bucket.
func (a *App) refreshServers(ctx context.Context, backendID int64, dir string) {
	b, _, err := a.Store.Get(ctx, backendID)
	if err != nil {
		return
	}
	if lp, ok := b.(storage.LocalPather); ok {
		if p := lp.LocalPath(dir); p != "" {
			a.Sync.Refresh(ctx, p)
		}
	}
}

func (a *App) startPhase4(ctx context.Context) { a.startPhase5(ctx) }
