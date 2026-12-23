package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"sync"
	"syscall"
	"time"

	"github.com/usersaynoso/marrow/internal/config"
	"github.com/usersaynoso/marrow/internal/desktop"
)

// runDesktop is Marrow as a program on someone's own computer.
//
// Launching it a second time opens the browser instead of starting another
// copy. If a Marrow server already answers on the address (the system
// service a Linux package installs), only the icon is shown, pointing at it.
// "--background" is how the start-at-sign-in entry launches it: without the
// browser opening.
func runDesktop(args []string) error {
	background := false
	for _, a := range args {
		switch a {
		case "--background":
			background = true
		default:
			return fmt.Errorf("desktop: unknown option %q", a)
		}
	}
	// A Mac app started from the Finder is not given the shell's PATH, so
	// ffmpeg and cloudflared from Homebrew would not be found.
	if runtime.GOOS == "darwin" {
		os.Setenv("PATH", os.Getenv("PATH")+":/opt/homebrew/bin:/usr/local/bin")
	}
	if os.Getenv("MARROW_DATA_DIR") == "" {
		os.Setenv("MARROW_DATA_DIR", config.DesktopDataDir())
	}
	cfg := config.Load()
	url := desktop.URL(cfg.Addr)

	release, first := desktop.Lock()
	if !first {
		return desktop.OpenBrowser(url)
	}
	defer release()

	prefs := desktop.LoadPrefs()
	showTray := prefs.Tray && desktop.TrayAvailable()
	companion := desktop.Running(url)
	if companion && !showTray {
		return desktop.OpenBrowser(url)
	}

	// A windowed program has no terminal: keep the log in the data folder.
	if !companion && config.Mode == "desktop" {
		if f, err := desktop.LogFile(cfg.DataDir); err == nil {
			os.Stderr = f
			defer f.Close()
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	open := func() {
		if !background {
			_ = desktop.OpenBrowser(url)
		}
	}
	var serveErr error
	served := make(chan struct{})
	if companion {
		close(served)
		open()
	} else {
		go func() {
			defer close(served)
			if serveErr = serve(ctx, cfg, true, open); serveErr != nil {
				desktop.Alert("Marrow could not start", serveErr.Error())
			}
			// The server is gone, whether asked to or not: take the icon with it.
			desktop.QuitTray()
		}()
	}

	if !showTray {
		<-served
		return serveErr
	}

	// Stops the server and waits for it. On a Mac the process ends as soon
	// as this returns, so everything that must finish, finishes here.
	var once sync.Once
	shutdown := func() {
		once.Do(func() {
			stop()
			select {
			case <-served:
			case <-time.After(20 * time.Second):
			}
		})
	}
	go func() {
		<-ctx.Done() // interrupted, or the system is shutting down
		desktop.QuitTray()
	}()
	desktop.RunTray(desktop.TrayOptions{
		URL:       url,
		Companion: companion,
		OnExit:    shutdown,
		Log: func(msg string, err error) {
			fmt.Fprintf(os.Stderr, "marrow desktop: %s: %v\n", msg, err)
		},
	})
	shutdown()
	return serveErr
}
