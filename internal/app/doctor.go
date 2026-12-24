package app

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/usersaynoso/marrow/internal/config"
	"github.com/usersaynoso/marrow/internal/db"
	d "github.com/usersaynoso/marrow/internal/doctor"
	"github.com/usersaynoso/marrow/internal/download"
	"github.com/usersaynoso/marrow/internal/logx"
	"github.com/usersaynoso/marrow/internal/scoring"
	"github.com/usersaynoso/marrow/internal/storage"
	"github.com/usersaynoso/marrow/internal/tunnel"
)

func gb(n int64) string { return scoring.HumanBytes(n) }

// toolVersion runs `tool -version` and returns its first line.
func toolVersion(ctx context.Context, bin string) (string, error) {
	path, err := exec.LookPath(bin)
	if err != nil {
		return "", err
	}
	out, err := exec.CommandContext(ctx, path, "-version").Output()
	if err != nil {
		return "", err
	}
	line := strings.SplitN(string(out), "\n", 2)[0]
	if f := strings.Fields(line); len(f) >= 3 {
		line = strings.Join(f[:3], " ")
	}
	return line, nil
}

// DoctorChecks returns Marrow's self-checks. With network set it also
// contacts every outside service (indexers, clients, storage, media
// servers); without, it keeps to what can be told locally and cheaply, which
// is what the background health watch runs.
func (a *App) DoctorChecks(network bool) []d.Check {
	checks := []d.Check{
		{ID: "database", Group: "Marrow", Title: "Database", Run: func(ctx context.Context) []d.Result {
			var res string
			if err := a.DB.QueryRowContext(ctx, `PRAGMA quick_check`).Scan(&res); err != nil {
				return d.One(d.Fail, "the database could not be checked: "+err.Error())
			}
			if res != "ok" {
				return d.Fixable(d.Fail, "the database is damaged: "+res, "Stop Marrow and restore the most recent backup with: marrowctl backup restore FILE", "backups")
			}
			v, _ := a.DB.SchemaVersion(ctx)
			size := int64(0)
			if fi, err := os.Stat(a.Cfg.DBPath); err == nil {
				size = fi.Size()
			}
			return d.One(d.OK, fmt.Sprintf("sound, schema %d, %s", v, gb(size)))
		}},
		{ID: "data-dir", Group: "Marrow", Title: "Data folder", Run: func(ctx context.Context) []d.Result {
			if err := storage.TestDir(a.Cfg.DataDir); err != nil {
				return d.Fixable(d.Fail, err.Error(), "Marrow must be able to write to its data folder. Check the folder's owner and, in Docker, the volume.", "")
			}
			free, _, err := storage.FreeAt(ctx, a.Cfg.DataDir)
			if err != nil {
				return d.One(d.Info, a.Cfg.DataDir)
			}
			switch {
			case free < 200<<20:
				return d.Fixable(d.Fail, fmt.Sprintf("%s has only %s free", a.Cfg.DataDir, gb(free)), "The database cannot grow. Free some space or move the data folder.", "")
			case free < 2<<30:
				return d.Fixable(d.Warn, fmt.Sprintf("%s has %s free", a.Cfg.DataDir, gb(free)), "Space is getting short for the database, backups and playback cache.", "")
			}
			return d.One(d.OK, fmt.Sprintf("%s, %s free", a.Cfg.DataDir, gb(free)))
		}},
		{ID: "master-key", Group: "Marrow", Title: "Master key", Run: func(ctx context.Context) []d.Result {
			switch a.Box.Source {
			case "generated":
				if a.Backups.Config(ctx).IncludeKey {
					return d.One(d.OK, "kept in the data folder and included in backups")
				}
				return d.Fixable(d.Warn, "kept in master.key in the data folder, and not in your backups", "Without this file no backup can unlock your saved passwords and API keys. Copy it somewhere safe, or include it in backups.", "backups")
			case "env":
				return d.One(d.OK, "supplied through MARROW_MASTER_KEY")
			case "file":
				return d.One(d.OK, "read from the configured key file")
			case "keyring":
				return d.One(d.OK, "kept in the system keyring")
			}
			return d.One(d.Info, a.Box.Source)
		}},
		{ID: "ffmpeg", Group: "Marrow", Title: "ffmpeg", Run: func(ctx context.Context) []d.Result {
			fix := "Install ffmpeg, or set MARROW_FFMPEG and MARROW_FFPROBE to where it lives. The Docker image includes it."
			var out []d.Result
			for _, t := range []struct{ title, bin, without string }{
				{"ffmpeg", a.Cfg.FFmpegPath, "MKV files cannot be played in the browser and embedded subtitles cannot be read"},
				{"ffprobe", a.Cfg.FFprobePath, "imports cannot verify what a file really contains"},
			} {
				v, err := toolVersion(ctx, t.bin)
				if err != nil {
					out = append(out, d.Result{Title: t.title, Status: d.Warn, Message: "not found: " + t.without, Fix: fix})
				} else {
					out = append(out, d.Result{Title: t.title, Status: d.OK, Message: v})
				}
			}
			return out
		}},
		{ID: "sign-in", Group: "Marrow", Title: "Sign-in", Run: func(ctx context.Context) []d.Result {
			n, _ := a.Auth.UserCount(ctx)
			if n == 0 {
				return d.Fixable(d.Warn, "first-run setup has not been completed", "Open Marrow from this machine and create the admin account.", "")
			}
			cfg := a.Auth.Config(ctx)
			st := a.Tunnel.Status()
			if cfg.LANTrust && st.Mode != tunnel.ModeOff && st.Mode != "" {
				return d.One(d.Info, "LAN trust is on. Visitors through the tunnel still have to sign in: only devices on your own network are let straight in")
			}
			if cfg.LANTrust {
				return d.One(d.Info, "LAN trust is on: devices on your own network are let in without a password")
			}
			return d.One(d.OK, fmt.Sprintf("%d accounts, password required", n))
		}},
		{ID: "metadata", Group: "Library", Title: "Metadata (TMDB)", Timeout: 25 * time.Second, Run: func(ctx context.Context) []d.Result {
			if !a.Meta.Configured() {
				return d.Fixable(d.Fail, "no TMDB API key is set", "Marrow cannot look up films or series without one. It is free from themoviedb.org.", "metadata")
			}
			if !network {
				return d.One(d.OK, "a key is set")
			}
			res := a.Meta.Test(ctx)
			if res["tmdb"] != "ok" {
				return d.Fixable(d.Fail, res["tmdb"], "Check the TMDB key and that this server can reach api.themoviedb.org.", "metadata")
			}
			if tv := res["tvdb"]; tv != "ok" && tv != "not set" {
				return d.Fixable(d.Warn, "TMDB works; TVDB does not: "+tv, "TVDB is optional and only used for DVD and absolute episode order.", "metadata")
			}
			return d.One(d.OK, "TMDB answers")
		}},
		{ID: "folders", Group: "Library", Title: "Library folders", Run: a.checkFolders},
		{ID: "presets", Group: "Library", Title: "Quality presets", Run: func(ctx context.Context) []d.Result {
			list, err := a.Presets.List(ctx)
			if err != nil || len(list) == 0 {
				return d.Fixable(d.Fail, "there are no quality presets", "Restart Marrow to restore the built-in ones.", "presets")
			}
			return d.One(d.OK, fmt.Sprintf("%d presets", len(list)))
		}},
		{ID: "indexers", Group: "Downloads", Title: "Indexers", Run: a.checkIndexers},
		{ID: "clients", Group: "Downloads", Title: "Download clients", Timeout: 30 * time.Second, Run: func(ctx context.Context) []d.Result { return a.checkClients(ctx, network) }},
		{ID: "queue", Group: "Downloads", Title: "Queue", Run: func(ctx context.Context) []d.Result {
			var held, failed int
			_ = a.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM queue_items WHERE status = 'quarantined'`).Scan(&held)
			_ = a.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM queue_items WHERE status = 'completed' AND updated_at < ?`, db.Now()-3600).Scan(&failed)
			switch {
			case held > 0:
				return d.Fixable(d.Warn, fmt.Sprintf("%d downloads are waiting for you to look at them", held), "Open Activity: each one says why it was set aside, and can be imported anyway or removed.", "")
			case failed > 0:
				return d.Fixable(d.Warn, fmt.Sprintf("%d finished downloads have waited over an hour to be imported", failed), "Check that Marrow can read the download folder, and the remote path mappings.", "clients")
			}
			return d.One(d.OK, "nothing is stuck")
		}},
		{ID: "tasks", Group: "Marrow", Title: "Background tasks", Run: func(ctx context.Context) []d.Result {
			var bad []string
			for _, st := range a.Sched.Statuses() {
				if st.Failures >= 3 {
					bad = append(bad, fmt.Sprintf("%s (%s)", st.Label, st.LastErr))
				}
			}
			if len(bad) > 0 {
				return d.Fixable(d.Warn, "failing repeatedly: "+strings.Join(bad, "; "), "See Settings > Tasks for when each last ran.", "tasks")
			}
			return d.One(d.OK, fmt.Sprintf("%d tasks running to schedule", len(a.Sched.Statuses())))
		}},
		{ID: "backups", Group: "Marrow", Title: "Backups", Run: func(ctx context.Context) []d.Result {
			cfg := a.Backups.Config(ctx)
			last := a.Backups.LastGood(ctx)
			switch {
			case !cfg.Enabled:
				return d.Fixable(d.Warn, "scheduled backups are off", "Turn them on, or make sure the data folder is backed up some other way.", "backups")
			case last.IsZero():
				return d.One(d.Info, "none yet: the first is made a few minutes after Marrow starts")
			case time.Since(last) > time.Duration(cfg.IntervalHours)*3*time.Hour:
				return d.Fixable(d.Warn, "the last backup was "+humanAgo(last), "Backups are due more often than that. Check the Tasks page for the error.", "backups")
			}
			return d.One(d.OK, "last made "+humanAgo(last))
		}},
		{ID: "tunnel", Group: "Remote access", Title: "Cloudflare Tunnel", Run: func(ctx context.Context) []d.Result {
			st := a.Tunnel.Status()
			switch st.State {
			case "", "off":
				return d.One(d.Info, "off: Marrow is reachable only on your own network")
			case "connected":
				return d.One(d.OK, strings.TrimSpace("connected "+st.URL))
			case "starting":
				return d.One(d.Info, "connecting")
			}
			return d.Fixable(d.Fail, firstNonEmpty(st.Error, "not connected"), "See Settings > Remote access.", "remote-access")
		}},
		{ID: "runtime", Group: "Marrow", Title: "Version", Run: func(ctx context.Context) []d.Result {
			return d.One(d.Info, fmt.Sprintf("Marrow %s on %s/%s (%s), Go %s", config.Version, a.Runtime.OS, a.Runtime.Arch, a.Runtime.Kind, strings.TrimPrefix(runtime.Version(), "go")))
		}},
	}
	if network {
		checks = append(checks,
			d.Check{ID: "storage", Group: "Library", Title: "Remote storage", Timeout: 60 * time.Second, Run: a.checkStorage},
			d.Check{ID: "media-servers", Group: "Library", Title: "Media servers", Timeout: 30 * time.Second, Run: a.checkMediaServers},
		)
	}
	return checks
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func humanAgo(t time.Time) string {
	since := time.Since(t)
	switch {
	case since < 2*time.Minute:
		return "just now"
	case since < 2*time.Hour:
		return fmt.Sprintf("%d minutes ago", int(since.Minutes()))
	case since < 48*time.Hour:
		return fmt.Sprintf("%d hours ago", int(since.Hours()))
	}
	return fmt.Sprintf("%d days ago", int(since.Hours()/24))
}

func (a *App) checkFolders(ctx context.Context) []d.Result {
	rows, err := a.DB.Rows(ctx, `SELECT r.path, r.media_type, b.kind, b.name FROM root_folders r JOIN storage_backends b ON b.id = r.storage_backend_id ORDER BY r.id`)
	if err != nil {
		return d.One(d.Fail, err.Error())
	}
	have := map[string]bool{}
	var out []d.Result
	for _, r := range rows {
		p, _ := r["path"].(string)
		mt, _ := r["media_type"].(string)
		kind, _ := r["kind"].(string)
		have[mt] = true
		if kind != "local" {
			name, _ := r["name"].(string)
			out = append(out, d.Result{Title: "Folder " + p, Status: d.OK, Message: "on " + name})
			continue
		}
		local := filepath.FromSlash(p)
		res := d.Result{Title: "Folder " + p, Link: "storage"}
		if err := storage.TestDir(local); err != nil {
			res.Status, res.Message = d.Fail, err.Error()
			res.Fix = "Imports into this folder will fail. Check it exists, that the disk is mounted, and that Marrow may write to it."
		} else if free, _, err := storage.FreeAt(ctx, local); err == nil && free < 5<<30 {
			res.Status, res.Message = d.Warn, gb(free)+" free"
			res.Fix = "Downloads will stop importing when the disk fills."
		} else {
			res.Status, res.Message = d.OK, "writable, "+gb(free)+" free"
		}
		out = append(out, res)
	}
	for _, mt := range []struct{ id, name string }{{"movie", "films"}, {"tv", "series"}} {
		if !have[mt.id] {
			out = append(out, d.Result{Title: "Folder for " + mt.name, Status: d.Warn, Message: "none set", Fix: "Add one before adding " + mt.name + ": Marrow has nowhere to put them.", Link: "storage"})
		}
	}
	return out
}

func (a *App) checkIndexers(ctx context.Context) []d.Result {
	rows, err := a.DB.Rows(ctx, `SELECT name, enabled, failure_count, backoff_until, last_error FROM indexers ORDER BY priority, id`)
	if err != nil {
		return d.One(d.Fail, err.Error())
	}
	enabled := 0
	var out []d.Result
	for _, r := range rows {
		if on, _ := r["enabled"].(int64); on == 0 {
			continue
		}
		enabled++
		name, _ := r["name"].(string)
		fails, _ := r["failure_count"].(int64)
		until, _ := r["backoff_until"].(int64)
		last, _ := r["last_error"].(string)
		if fails > 0 || until > db.Now() {
			msg := fmt.Sprintf("failed %d times in a row: %s", fails, logx.Redact(last))
			if until > db.Now() {
				msg += fmt.Sprintf(" (resting for %d more minutes)", (until-db.Now())/60+1)
			}
			status := d.Warn
			if fails >= 5 {
				status = d.Fail
			}
			out = append(out, d.Result{Title: "Indexer " + name, Status: status, Message: msg, Fix: "Open the indexer and press Test.", Link: "indexers"})
		}
	}
	if enabled == 0 {
		return d.Fixable(d.Warn, "none set up", "Marrow cannot search for releases until an indexer is added.", "indexers")
	}
	if len(out) == 0 {
		return d.One(d.OK, fmt.Sprintf("%d working", enabled))
	}
	return out
}

func (a *App) checkClients(ctx context.Context, network bool) []d.Result {
	rows, err := a.DB.Rows(ctx, `SELECT id, name FROM download_clients WHERE enabled = 1 ORDER BY id`)
	if err != nil {
		return d.One(d.Fail, err.Error())
	}
	if len(rows) == 0 {
		return d.Fixable(d.Warn, "none set up", "Marrow hands releases to a download client such as qBittorrent or SABnzbd. Add one.", "clients")
	}
	if !network {
		return d.One(d.OK, fmt.Sprintf("%d set up", len(rows)))
	}
	var out []d.Result
	for _, r := range rows {
		id, _ := r["id"].(int64)
		name, _ := r["name"].(string)
		res := d.Result{Title: "Client " + name, Status: d.OK, Message: "answers and accepts Marrow's sign-in", Link: "clients"}
		cl, _, err := a.Engine.ClientByID(ctx, id)
		if err == nil {
			err = cl.Test(ctx)
		}
		if err != nil {
			res.Status, res.Message, res.Fix = d.Fail, err.Error(), "Check the address and password, and that the client is running."
		}
		out = append(out, res)
		if err == nil {
			if note, ok := a.checkWatchFolder(ctx, cl, name, id); ok {
				out = append(out, note)
			}
		}
	}
	// A path the client reports must exist as Marrow sees it.
	maps, _ := a.DB.Rows(ctx, `SELECT local_path FROM remote_path_mappings`)
	for _, m := range maps {
		p, _ := m["local_path"].(string)
		if _, err := os.Stat(p); err != nil {
			out = append(out, d.Result{Title: "Path mapping " + p, Status: d.Fail, Message: "that folder does not exist on this machine", Fix: "Imports from that client will fail. Correct the mapping, or mount the folder.", Link: "clients"})
		}
	}
	return out
}

func (a *App) checkStorage(ctx context.Context) []d.Result {
	metas, err := a.Store.Metas(ctx)
	if err != nil {
		return d.One(d.Fail, err.Error())
	}
	var out []d.Result
	for _, m := range metas {
		if !m.Remote || !m.Enabled {
			continue
		}
		res := d.Result{Title: "Storage " + m.Name, Status: d.OK, Message: "reachable, readable and writable", Link: "storage"}
		b, _, err := a.Store.Get(ctx, m.ID)
		if err == nil {
			err = b.Test(ctx)
		}
		if err != nil {
			res.Status, res.Message, res.Fix = d.Fail, err.Error(), "Files kept there cannot be played or imported until this is fixed."
		}
		out = append(out, res)
	}
	if len(out) == 0 {
		return d.One(d.Info, "none: the whole library is on this server's disks")
	}
	return out
}

func (a *App) checkMediaServers(ctx context.Context) []d.Result {
	targets, err := a.Sync.Targets(ctx)
	if err != nil {
		return d.One(d.Fail, err.Error())
	}
	if len(targets) == 0 {
		return d.One(d.Info, "none set up: new files will wait for the server's own scan")
	}
	var out []d.Result
	for _, t := range targets {
		res := d.Result{Title: t.Name, Status: d.OK, Link: "media-servers"}
		msg, err := a.Sync.Test(ctx, t)
		if err != nil {
			res.Status, res.Message, res.Fix = d.Fail, err.Error(), "Marrow cannot tell this server about new files."
		} else {
			res.Message = msg
		}
		out = append(out, res)
	}
	return out
}

// SupportBundle gathers everything useful for a bug report. Nothing in it
// is secret: stored credentials are never read, and text is scrubbed of any
// that happen to appear.
func (a *App) SupportBundle(ctx context.Context) []d.File {
	rep := d.Run(ctx, a.DoctorChecks(true))
	var text strings.Builder
	d.Text(&text, rep)

	counts := map[string]int64{}
	for _, t := range []string{"users", "media_items", "episodes", "media_files", "queue_items", "grab_history", "blocklist", "indexers", "download_clients", "storage_backends", "root_folders", "sync_targets", "notification_channels", "media_requests", "import_lists", "subtitle_tracks", "trash", "backups"} {
		var n int64
		_ = a.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+t).Scan(&n)
		counts[t] = n
	}
	// Shapes only: kinds and states, never addresses or credentials.
	shape := func(q string) any {
		rows, _ := a.DB.Rows(ctx, q)
		return rows
	}
	var logs strings.Builder
	for _, ev := range a.Hub.RecentLogs() {
		if e, ok := ev.Data.(logx.Entry); ok {
			fmt.Fprintf(&logs, "%s %-5s %s", time.UnixMilli(ev.Time).UTC().Format(time.RFC3339), e.Level, e.Message)
			for k, v := range e.Attrs {
				fmt.Fprintf(&logs, " %s=%v", k, v)
			}
			logs.WriteByte('\n')
		}
	}
	schema, _ := a.DB.SchemaVersion(ctx)
	return []d.File{
		{Name: "README.txt", Text: "Marrow support bundle, made " + time.Now().UTC().Format(time.RFC3339) + ".\n\nIt holds the health report, recent log lines, table sizes and the kinds of\nservice that are set up. Passwords, API keys, tokens and addresses with\ncredentials in them are not included. Read it before you send it anyway.\n"},
		{Name: "doctor.txt", Text: text.String()},
		{Name: "doctor.json", JSON: rep},
		{Name: "runtime.json", JSON: map[string]any{"version": config.Version, "runtime": a.Runtime, "go": runtime.Version(), "schema": schema, "master_key_source": a.Box.Source, "addr": a.Cfg.Addr, "base_url_set": a.Cfg.BaseURL != "", "cpus": runtime.NumCPU()}},
		{Name: "counts.json", JSON: counts},
		{Name: "tasks.json", JSON: a.Sched.Statuses()},
		{Name: "tunnel.json", JSON: a.Tunnel.Status()},
		{Name: "setup.json", JSON: map[string]any{
			"indexers":         shape(`SELECT protocol, enabled, priority, failure_count, last_error FROM indexers`),
			"download_clients": shape(`SELECT kind, enabled FROM download_clients`),
			"storage":          shape(`SELECT kind, enabled FROM storage_backends`),
			"root_folders":     shape(`SELECT media_type, naming_preset, naming_template != '' AS custom_naming FROM root_folders`),
			"media_servers":    shape(`SELECT kind, enabled FROM sync_targets`),
			"notifications":    shape(`SELECT kind, enabled, events_json FROM notification_channels`),
			"trakt":            shape(`SELECT needs_reconnect, last_error != '' AS in_trouble, retry_at > 0 AS waiting FROM trakt_links`),
			"queue":            shape(`SELECT status, protocol, COUNT(*) AS n FROM queue_items GROUP BY status, protocol`),
		}},
		{Name: "logs.txt", Text: logs.String()},
	}
}

// checkWatchFolder notes when Marrow cannot read the folder a client keeps
// its unfinished downloads in. Everything else works without it, so it is
// a note, never a failure: only watching a download before it has finished
// needs that folder.
func (a *App) checkWatchFolder(ctx context.Context, cl download.Client, name string, id int64) (d.Result, bool) {
	uf, ok := cl.(download.UnfinishedFolder)
	if !ok {
		return d.Result{}, false
	}
	dir, err := uf.UnfinishedDir(ctx)
	if err != nil || dir == "" {
		return d.Result{}, false
	}
	var maps [][2]string
	rows, _ := a.DB.Rows(ctx, `SELECT client_path, local_path FROM remote_path_mappings WHERE download_client_id = ?`, id)
	for _, m := range rows {
		from, _ := m["client_path"].(string)
		to, _ := m["local_path"].(string)
		maps = append(maps, [2]string{from, to})
	}
	here := filepath.FromSlash(download.MapPath(dir, maps))
	if runtime.GOOS == "windows" {
		return d.Result{Title: "Watching downloads from " + name, Status: d.Info, Message: "on Windows a download can only be watched once it has finished", Link: "clients"}, true
	}
	if fi, err := os.Stat(here); err == nil && fi.IsDir() {
		return d.Result{}, false
	}
	return d.Result{Title: "Watching downloads from " + name, Status: d.Info,
		Message: "Marrow cannot see the folder " + name + " keeps unfinished downloads in (" + dir + ")",
		Fix:     "Downloads still import as normal. To watch one before it has finished, share that folder with Marrow or add a path mapping for it.", Link: "clients"}, true
}
