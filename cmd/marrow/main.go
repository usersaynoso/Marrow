// marrow is the server: REST + SSE API, background workers and the embedded
// web interface in one binary. `marrow <command>` also runs any marrowctl
// command, so `marrow auth reset` works inside a container that only ships
// this binary.
package main

import (
	"context"
	"errors"
	"fmt"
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
	if len(os.Args) > 1 && (cli.Commands[os.Args[1]] || os.Args[1] == "-h" || os.Args[1] == "--help") {
		os.Exit(cli.Run(os.Args[1:], os.Stdout, os.Stderr))
	}
	if err := serve(); err != nil {
		fmt.Fprintln(os.Stderr, "marrow:", err)
		os.Exit(1)
	}
}

func serve() error {
	cfg := config.Load()
	a, err := app.New(cfg)
	if err != nil {
		return err
	}
	defer a.Close()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	a.Start(ctx)

	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           api.New(a, web.Dist()).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		// No WriteTimeout: SSE and media streams are long-lived.
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	a.Log.Info("marrow started", "addr", cfg.Addr, "version", config.Version, "runtime", a.Runtime.Kind, "data", cfg.DataDir, "master_key", a.Box.Source)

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
