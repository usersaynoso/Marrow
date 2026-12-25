package cli

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/usersaynoso/marrow/internal/app"
	"github.com/usersaynoso/marrow/internal/backup"
	"github.com/usersaynoso/marrow/internal/config"
	"github.com/usersaynoso/marrow/internal/doctor"
	"github.com/usersaynoso/marrow/internal/scoring"
)

// serverRunning reports whether a Marrow server answers on the configured
// address. Restoring under a running server would corrupt its database.
func serverRunning(addr string) bool {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	c := &http.Client{Timeout: 2 * time.Second}
	resp, err := c.Get("http://" + net.JoinHostPort(host, port) + "/healthz")
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
	return strings.Contains(string(b), "marrow") || resp.StatusCode == http.StatusOK
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

func restore(cfg config.Config, args []string, stdout, stderr io.Writer) int {
	force := false
	var file string
	for _, a := range args {
		switch {
		case a == "--force":
			force = true
		case strings.HasPrefix(a, "-"):
			fmt.Fprintf(stderr, "unknown option %s\n", a)
			return 2
		default:
			file = a
		}
	}
	if file == "" {
		fmt.Fprintln(stderr, "usage: marrowctl backup restore FILE [--force]")
		return 2
	}
	// A bare name, as Settings, Backups shows it, means one in the backups folder.
	if _, err := os.Stat(file); err != nil && filepath.Base(file) == file {
		if p := filepath.Join(cfg.DataDir, "backups", file); fileExists(p) {
			file = p
		}
	}
	if !force && serverRunning(cfg.Addr) {
		fmt.Fprintf(stderr, "Marrow is running on %s. Stop it first, then run this again.\n(--force skips this check; restoring under a running server damages its database.)\n", cfg.Addr)
		return 1
	}
	res, err := backup.Restore(context.Background(), file, cfg.DBPath, cfg.DataDir)
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	fmt.Fprintf(stdout, "Restored %s", cfg.DBPath)
	if res.Manifest.CreatedAt != "" {
		fmt.Fprintf(stdout, " from the backup made %s (Marrow %s)", res.Manifest.CreatedAt, res.Manifest.Version)
	}
	fmt.Fprintln(stdout, ".")
	if res.PreviousDB != "" {
		fmt.Fprintf(stdout, "The database it replaced was kept at %s.\n", res.PreviousDB)
	}
	switch {
	case res.KeyRestored:
		fmt.Fprintln(stdout, "The master key from the backup was put in place.")
	case res.KeyNeeded:
		fmt.Fprintln(stdout, "\nThis backup does not include the master key, and there is none in the data folder.\nPut the original master.key there (or set MARROW_MASTER_KEY) before starting Marrow,\nor every saved password and API key will have to be entered again.")
	}
	fmt.Fprintln(stdout, "Start Marrow again to use it.")
	return 0
}

func backupCmd(ctx context.Context, a *app.App, sub string, stdout, stderr io.Writer) int {
	if sub == "create" {
		e, err := a.Backups.Create(ctx, "manual")
		if err != nil {
			fmt.Fprintln(stderr, "error:", err)
			return 1
		}
		fmt.Fprintf(stdout, "%s (%s)\n", e.Path, scoring.HumanBytes(e.Size))
		if a.Box.Source == "generated" && !a.Backups.Config(ctx).IncludeKey {
			fmt.Fprintln(stdout, "Note: the master key is not in this backup. Keep a copy of master.key from the data folder with it.")
		}
		return 0
	}
	list, err := a.Backups.List(ctx)
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	if len(list) == 0 {
		fmt.Fprintln(stdout, "No backups yet.")
		return 0
	}
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "MADE\tKIND\tSIZE\tFILE")
	for _, e := range list {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", time.Unix(e.CreatedAt, 0).Format("2006-01-02 15:04"), e.Kind, scoring.HumanBytes(e.Size), e.Path)
	}
	tw.Flush()
	return 0
}

func doctorCmd(ctx context.Context, a *app.App, stdout, stderr io.Writer) int {
	rep := doctor.Run(ctx, a.DoctorChecks(true))
	doctor.Text(stdout, rep)
	if rep.Counts.Fail > 0 {
		return 1
	}
	return 0
}

func tunnelCheck(ctx context.Context, a *app.App, stdout, stderr io.Writer) int {
	cfg, err := a.Tunnel.Load(ctx, false)
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	fmt.Fprintf(stdout, "Mode:      %s\n", cfg.Mode)
	if cfg.Hostname != "" {
		fmt.Fprintf(stdout, "Hostname:  %s\n", cfg.Hostname)
	}
	if cfg.Mode == "token" {
		fmt.Fprintf(stdout, "Token:     %s\n", map[bool]string{true: "saved", false: "missing"}[cfg.HasToken])
	}
	path, version, err := a.Tunnel.Check(ctx)
	if err != nil {
		fmt.Fprintln(stdout, "cloudflared:", err)
		if cfg.Mode == "token" || cfg.Mode == "quick" {
			return 1
		}
		return 0
	}
	fmt.Fprintf(stdout, "cloudflared: %s\n             %s\n", path, version)
	if cfg.Mode == "token" && !cfg.HasToken {
		fmt.Fprintln(stdout, "The tunnel is set to use a token but none is saved.")
		return 1
	}
	return 0
}
