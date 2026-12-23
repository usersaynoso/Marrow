package app

import (
	"context"
	"time"

	"github.com/usersaynoso/marrow/internal/engine"
	"github.com/usersaynoso/marrow/internal/sched"
	"github.com/usersaynoso/marrow/internal/subtitles"
)

// buildPhase3 adds the search engine and the subtitle engine.
func (a *App) buildPhase3(ctx context.Context) error {
	a.Engine = engine.New(a.DB, a.Box, a.Settings, a.Hub, a.Log, a.Presets, a.Library)
	a.Library.OnAdded = a.Engine.OnAdded
	a.Subs = &subtitles.Service{DB: a.DB, Box: a.Box, Settings: a.Settings, Log: a.Log, FFmpeg: a.Cfg.FFmpegPath, FFprobe: a.Cfg.FFprobePath}

	a.Sched.Add(sched.Job{Name: "queue.poll", Label: "Check downloads", Every: 20 * time.Second, StartDelay: 10 * time.Second, MaxBackoff: 2 * time.Minute, Run: a.Engine.PollQueue})
	// The feed job ticks every minute; each indexer has its own interval or
	// cron expression and is only read when it is due.
	a.Sched.Add(sched.Job{Name: "indexers.rss", Label: "Read indexer feeds", Every: time.Minute, Jitter: 0.2, StartDelay: 30 * time.Second, MaxBackoff: 5 * time.Minute, Run: a.Engine.RSSSync})
	a.Sched.Add(sched.Job{Name: "search.wanted", Label: "Search for missing titles", Every: 30 * time.Minute, Jitter: 0.3, StartDelay: 3 * time.Minute, Run: func(ctx context.Context) error {
		return a.Engine.SearchWanted(ctx, 10)
	}})
	a.Sched.Add(sched.Job{Name: "queue.prune", Label: "Tidy the download queue", Every: 6 * time.Hour, Jitter: 0.2, StartDelay: 10 * time.Minute, Run: a.Engine.PruneQueue})
	return a.buildPhase4(ctx)
}

func (a *App) startPhase3(ctx context.Context) { a.startPhase4(ctx) }
