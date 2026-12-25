package app

import (
	"context"
	"os"
	"time"

	"github.com/usersaynoso/marrow/internal/backup"
	"github.com/usersaynoso/marrow/internal/config"
	"github.com/usersaynoso/marrow/internal/doctor"
	"github.com/usersaynoso/marrow/internal/notify"
	"github.com/usersaynoso/marrow/internal/sched"
	"github.com/usersaynoso/marrow/internal/trakt"
	"github.com/usersaynoso/marrow/internal/tunnel"
	"github.com/usersaynoso/marrow/internal/update"
)

// buildPhase5 adds notifications, backups, the tunnel and the health watch.
func (a *App) buildPhase5(ctx context.Context) error {
	host, _ := os.Hostname()
	a.Notify = &notify.Service{DB: a.DB, Box: a.Box, Log: a.Log, Hub: a.Hub, Instance: host}
	a.Backups = &backup.Service{DB: a.DB, Settings: a.Settings, Log: a.Log, Hub: a.Hub, Dir: a.Cfg.Sub("backups"), DataDir: a.Cfg.DataDir, Version: config.Version, KeySource: a.Box.Source}
	a.Tunnel = &tunnel.Service{DB: a.DB, Box: a.Box, Log: a.Log, Hub: a.Hub, Local: loopbackURL(a.Cfg.Addr)}
	a.OnClose(a.Tunnel.Stop)
	a.Updates = &update.Service{Settings: a.Settings, Runtime: a.Runtime}
	a.Watch = a.newWatch()
	a.Trakt = trakt.New(a.DB, a.Box, a.Settings, a.Watched, a.Hub, a.Log)
	a.OnClose(a.Trakt.Close)
	if err := a.Trakt.Tidy(ctx); err != nil {
		a.Log.Warn("old Trakt settings were not cleared", "err", err)
	}

	a.Sched.Add(sched.Job{Name: "backup.scheduled", Label: "Back up the database", Every: 30 * time.Minute, Jitter: 0.1, StartDelay: 4 * time.Minute, Run: a.Backups.RunScheduled})
	a.Sched.Add(sched.Job{Name: "health.watch", Label: "Run the health checks", Every: 30 * time.Minute, Jitter: 0.2, StartDelay: 6 * time.Minute, Run: a.watchHealth})
	a.Sched.Add(sched.Job{Name: "updates.check", Label: "Look for a newer Marrow", Every: 12 * time.Hour, Jitter: 0.2, StartDelay: 5 * time.Minute, Run: a.Updates.Job})
	a.Sched.Add(sched.Job{Name: "trakt.sync", Label: "Sync what has been watched with Trakt", Every: time.Hour, Jitter: 0.2, StartDelay: 3 * time.Minute, Run: a.Trakt.Task})
	return nil
}

func (a *App) startPhase5(ctx context.Context) {
	go a.Notify.Run(ctx)
	go a.Trakt.Run(ctx)
	a.Tunnel.Start(ctx)
}

// watchHealth runs the quick checks and tells the user when one that was
// fine starts failing. Each failure is announced once until it clears.
func (a *App) watchHealth(ctx context.Context) error {
	rep := doctor.Run(ctx, a.DoctorChecks(false))
	a.healthMu.Lock()
	defer a.healthMu.Unlock()
	if a.failing == nil {
		a.failing = map[string]bool{}
	}
	now := map[string]bool{}
	for _, r := range rep.Results {
		if r.Status != doctor.Fail {
			continue
		}
		now[r.ID] = true
		if !a.failing[r.ID] {
			a.Hub.Notify("health", r.Title, r.Message, map[string]any{"check": r.ID})
		}
	}
	a.failing = now
	a.lastHealth = &rep
	return nil
}

// LastHealth is the most recent background health report, nil before the
// first run.
func (a *App) LastHealth() *doctor.Report {
	a.healthMu.Lock()
	defer a.healthMu.Unlock()
	return a.lastHealth
}
