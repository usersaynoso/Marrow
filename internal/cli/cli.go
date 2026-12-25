// Package cli implements the marrowctl commands. `marrow <command>` is an
// alias for `marrowctl <command>`, so the same recovery steps work whether
// you exec into a container or sit at the host.
//
// Commands open the database directly, so they work when the server is
// stopped or when nobody can sign in.
package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/usersaynoso/marrow/internal/app"
	"github.com/usersaynoso/marrow/internal/config"
)

// Commands are the first-argument words handled here.
var Commands = map[string]bool{"auth": true, "backup": true, "doctor": true, "tunnel": true, "version": true, "help": true}

const usage = `Usage: marrowctl <command> [options]

  auth reset [--user NAME] [--password PW] [--disable-sso]
        Break-glass recovery. Gives the account (default: the first admin) a
        new password, the admin role, no two-factor and no sessions.
        --disable-sso also turns off OIDC and reverse-proxy header sign-in.
  backup create            Write a backup archive now.
  backup list              List known backups.
  backup restore FILE      Restore a backup (stop the server first). FILE is a
                           path, or the name of one in the backups folder.
  doctor                   Run the diagnostic checks and print the results.
  tunnel check             Check the cloudflared binary and tunnel settings.
  version                  Print the version.

Data directory and database are read from MARROW_DATA_DIR / MARROW_DB.
`

// Run executes a command and returns the process exit code.
func Run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprint(stdout, usage)
		return 0
	}
	if args[0] == "version" {
		fmt.Fprintln(stdout, "marrow", config.Version)
		return 0
	}
	cfg := config.Load()
	cfg.LogLevel = "warn"
	if args[0] == "backup" && len(args) > 1 && args[1] == "restore" {
		return restore(cfg, args[2:], stdout, stderr)
	}
	a, err := app.New(cfg)
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	defer a.Close()
	ctx := context.Background()
	sub := ""
	if len(args) > 1 {
		sub = args[1]
	}
	switch args[0] + " " + sub {
	case "auth reset":
		return authReset(ctx, a, args[2:], stdout, stderr)
	case "backup create", "backup list":
		return backupCmd(ctx, a, sub, stdout, stderr)
	case "doctor ":
		return doctorCmd(ctx, a, stdout, stderr)
	case "tunnel check":
		return tunnelCheck(ctx, a, stdout, stderr)
	}
	fmt.Fprintf(stderr, "unknown command %q\n\n%s", args[0]+" "+sub, usage)
	return 2
}

func authReset(ctx context.Context, a *app.App, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("auth reset", flag.ContinueOnError)
	fs.SetOutput(stderr)
	user := fs.String("user", "", "account to reset (default: first admin)")
	pass := fs.String("password", os.Getenv("MARROW_RESET_PASSWORD"), "new password (default: generate one)")
	sso := fs.Bool("disable-sso", false, "also turn off OIDC and reverse-proxy header sign-in")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	res, err := a.Auth.BreakGlassReset(ctx, *user, *pass, *sso)
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	verb := "Reset"
	if res.Created {
		verb = "Created"
	}
	fmt.Fprintf(stdout, "%s admin account %q. Two-factor is off and all its sessions are signed out.\n", verb, res.Username)
	if res.Password != "" {
		fmt.Fprintf(stdout, "Temporary password: %s\nChange it after signing in.\n", res.Password)
	}
	if *sso {
		fmt.Fprintln(stdout, "OIDC and reverse-proxy header sign-in are now off.")
	}
	fmt.Fprintln(stdout, "This reset has been recorded in the audit log.")
	return 0
}
