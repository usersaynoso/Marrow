// marrow is the server: REST + SSE API, background workers and the embedded
// web interface in one binary. `marrow <command>` also runs any marrowctl
// command, so `marrow auth reset` works inside a container that only ships
// this binary. `marrow desktop` runs the server as a desktop app, with an
// icon in the menu bar or notification area; the Windows and Mac programs
// do that when started with no arguments.
package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/usersaynoso/marrow/internal/api"
	"github.com/usersaynoso/marrow/internal/app"
	"github.com/usersaynoso/marrow/internal/cli"
	"github.com/usersaynoso/marrow/internal/config"
	"github.com/usersaynoso/marrow/web"
)

func main() {
	args := os.Args[1:]
	if len(args) > 0 && (cli.Commands[args[0]] || args[0] == "-h" || args[0] == "--help") {
		os.Exit(cli.Run(args, os.Stdout, os.Stderr))
	}
	var err error
	switch {
	case len(args) > 0 && args[0] == "desktop":
		err = runDesktop(args[1:])
	case len(args) > 0 && args[0] == "serve":
		err = runServer()
	case len(args) > 0:
		fmt.Fprintf(os.Stderr, "marrow: unknown command %q\n\n", args[0])
		os.Exit(cli.Run([]string{"help"}, os.Stderr, os.Stderr) + 2)
	case config.Mode == "desktop":
		err = runDesktop(nil)
	default:
		err = runServer()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "marrow:", err)
		os.Exit(1)
	}
}

// runServer is the plain server: it runs until interrupted.
func runServer() error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	return serve(ctx, config.Load(), false, nil)
}

// serve runs the server until ctx is done. ready, when set, is called once
// the address is bound and requests are being answered.
func serve(ctx context.Context, cfg config.Config, desktopApp bool, ready func()) error {
	a, err := app.New(cfg)
	if err != nil {
		return err
	}
	defer a.Close()
	a.Runtime.Desktop = desktopApp
	a.Start(ctx)

	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           api.New(a, web.Dist()).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		// No WriteTimeout: SSE and media streams are long-lived.
	}
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", cfg.Addr)
	if err != nil {
		return err
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	a.Log.Info("marrow started", "addr", cfg.Addr, "version", config.Version, "runtime", a.Runtime.Kind, "desktop", desktopApp, "data", cfg.DataDir, "master_key", a.Box.Source)
	if ready != nil {
		ready()
	}

	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
		a.Log.Info("shutting down")
		shutCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}
	return nil
}
