// Package config loads process configuration from the environment and
// detects the runtime Marrow is running in (container or bare metal).
package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Version is stamped at build time with -ldflags "-X .../config.Version=...".
var Version = "0.1.0-dev"

// TraktClientID is the client ID of Marrow's own Trakt app, stamped like
// Version in release builds and empty in others. It is not kept in the
// repository. An admin can use a Trakt app of their own instead.
var TraktClientID = ""

// Mode is "desktop" in the builds that are installed as a program (the
// Windows installer and the Mac app), stamped like Version. There, running
// marrow with no arguments starts the desktop app, and the data folder
// defaults to the user's own rather than ./data. Elsewhere `marrow desktop`
// asks for the same thing.
var Mode = ""

// DesktopDataDir is where the desktop app keeps its data unless
// MARROW_DATA_DIR says otherwise: the user's application data folder.
func DesktopDataDir() string {
	home, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "windows":
		if d := os.Getenv("LOCALAPPDATA"); d != "" {
			return filepath.Join(d, "Marrow")
		}
		return filepath.Join(home, "AppData", "Local", "Marrow")
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", "Marrow")
	}
	if d := os.Getenv("XDG_DATA_HOME"); filepath.IsAbs(d) {
		return filepath.Join(d, "marrow")
	}
	return filepath.Join(home, ".local", "share", "marrow")
}

// Config is the process-level configuration. Everything a user can change at
// runtime lives in the settings table instead; this is only what is needed to
// find the database and bind a socket.
type Config struct {
	DataDir       string // database, master key, backups, trash, caches
	Addr          string // listen address
	DBPath        string
	MasterKey     string // base64 key from MARROW_MASTER_KEY
	MasterKeyFile string
	UseKeyring    bool
	BaseURL       string // external URL, used for OIDC redirects and iCal links
	FFmpegPath    string
	FFprobePath   string
	LogLevel      string
	SetupToken    string // allows first-run setup from a non-local address
	DevCORS       string // Vite dev server origin, development only
}

func env(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

// Load reads configuration from MARROW_* environment variables.
func Load() Config {
	rt := Detect()
	defData := "./data"
	if rt.InContainer {
		defData = "/config"
	} else if Mode == "desktop" {
		defData = DesktopDataDir()
	}
	c := Config{
		DataDir:       env("MARROW_DATA_DIR", defData),
		Addr:          env("MARROW_ADDR", ":7373"),
		MasterKey:     os.Getenv("MARROW_MASTER_KEY"),
		MasterKeyFile: os.Getenv("MARROW_MASTER_KEY_FILE"),
		UseKeyring:    env("MARROW_KEYRING", "") == "1",
		BaseURL:       strings.TrimRight(env("MARROW_BASE_URL", ""), "/"),
		FFmpegPath:    env("MARROW_FFMPEG", "ffmpeg"),
		FFprobePath:   env("MARROW_FFPROBE", "ffprobe"),
		LogLevel:      env("MARROW_LOG_LEVEL", "info"),
		SetupToken:    os.Getenv("MARROW_SETUP_TOKEN"),
		DevCORS:       os.Getenv("MARROW_DEV_CORS"),
	}
	c.DBPath = env("MARROW_DB", filepath.Join(c.DataDir, "marrow.db"))
	return c
}

// Sub returns a path inside the data directory, creating the directory.
func (c Config) Sub(parts ...string) string {
	p := filepath.Join(append([]string{c.DataDir}, parts...)...)
	_ = os.MkdirAll(p, 0o750)
	return p
}
