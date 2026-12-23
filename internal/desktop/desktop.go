// Package desktop is what makes Marrow behave like an installed program on a
// personal computer: an icon in the menu bar or notification area, starting
// when you sign in, and opening the browser when you launch it a second time.
// The server itself is unchanged; `marrow desktop` wraps it.
package desktop

import (
	"encoding/json"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

// Prefs are the per-user choices for the desktop app. They live outside the
// data folder so the icon can read them when the server belongs to a system
// service.
type Prefs struct {
	Tray bool `json:"tray"` // show the icon; takes effect at the next start
}

// Dir is the per-user folder for desktop preferences.
func Dir() string {
	base, err := os.UserConfigDir()
	if err != nil {
		base = os.TempDir()
	}
	name := "Marrow"
	if runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		name = "marrow"
	}
	return filepath.Join(base, name)
}

func prefsPath() string { return filepath.Join(Dir(), "desktop.json") }

// LoadPrefs returns the saved preferences. The icon is on until turned off.
func LoadPrefs() Prefs {
	p := Prefs{Tray: true}
	if b, err := os.ReadFile(prefsPath()); err == nil {
		_ = json.Unmarshal(b, &p)
	}
	return p
}

// SavePrefs writes the preferences.
func SavePrefs(p Prefs) error {
	if err := os.MkdirAll(Dir(), 0o750); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(p, "", "  ")
	return os.WriteFile(prefsPath(), append(b, '\n'), 0o640)
}

// URL is the address to open in a browser on this computer for a listen
// address such as ":7373" or "0.0.0.0:7373".
func URL(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "http://localhost:7373"
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "localhost"
	}
	return "http://" + net.JoinHostPort(host, port)
}

// Running reports whether a Marrow server already answers at url.
func Running(url string) bool {
	c := http.Client{Timeout: 2 * time.Second}
	resp, err := c.Get(url + "/healthz")
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var out struct {
		App string `json:"app"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return out.App == "marrow"
}

// OpenBrowser opens url in the user's default browser.
func OpenBrowser(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// LogFile opens (and, past 10 MB, starts afresh) the log a windowed app
// writes to, since it has no terminal.
func LogFile(dataDir string) (*os.File, error) {
	dir := filepath.Join(dataDir, "logs")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "marrow.log")
	if fi, err := os.Stat(path); err == nil && fi.Size() > 10<<20 {
		_ = os.Remove(path + ".old")
		_ = os.Rename(path, path+".old")
	}
	return os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o640)
}

// TrayOptions describe the icon's menu.
type TrayOptions struct {
	URL string
	// Companion means the server is someone else's (a system service): the
	// icon only opens it, and Quit closes the icon alone.
	Companion bool
	// OnExit runs when the icon is closed, by Quit or by the system. It must
	// stop the server and wait for it: on a Mac the process ends right after.
	OnExit func()
	// Log receives problems worth recording.
	Log func(msg string, err error)
}
