package desktop

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestURL(t *testing.T) {
	for addr, want := range map[string]string{
		":7373":          "http://localhost:7373",
		"0.0.0.0:8080":   "http://localhost:8080",
		"[::]:7373":      "http://localhost:7373",
		"127.0.0.1:7373": "http://127.0.0.1:7373",
		"192.168.1.5:80": "http://192.168.1.5:80",
		"nonsense":       "http://localhost:7373",
	} {
		if got := URL(addr); got != want {
			t.Errorf("URL(%q) = %q, want %q", addr, got, want)
		}
	}
}

func TestPrefs(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("AppData", filepath.Join(home, "AppData"))
	if !LoadPrefs().Tray {
		t.Fatal("the icon should be on until it is turned off")
	}
	if err := SavePrefs(Prefs{Tray: false}); err != nil {
		t.Fatal(err)
	}
	if LoadPrefs().Tray {
		t.Fatal("the icon setting was not kept")
	}
}

func TestRunning(t *testing.T) {
	marrow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"ok","app":"marrow"}`))
	}))
	defer marrow.Close()
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<html>something else on this port</html>`))
	}))
	defer other.Close()
	if !Running(marrow.URL) {
		t.Error("a Marrow server was not recognised")
	}
	if Running(other.URL) {
		t.Error("another program was taken for Marrow")
	}
	if Running("http://127.0.0.1:1") {
		t.Error("nothing listening was taken for Marrow")
	}
}

func TestLockIsExclusive(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	release, ok := Lock()
	if !ok {
		t.Fatal("the first instance was refused")
	}
	if _, again := Lock(); again {
		t.Fatal("a second instance was allowed")
	}
	release()
	release, ok = Lock()
	if !ok {
		t.Fatal("the lock was not released")
	}
	release()
}

func TestStartAtSignInEntries(t *testing.T) {
	agent := launchAgent("/Applications/Marrow & Co.app/Contents/MacOS/marrow")
	for _, want := range []string{
		"<string>/Applications/Marrow &amp; Co.app/Contents/MacOS/marrow</string>",
		"<string>desktop</string>", "<string>--background</string>", "<key>RunAtLoad</key>",
	} {
		if !strings.Contains(agent, want) {
			t.Errorf("launch agent lacks %q:\n%s", want, agent)
		}
	}
	entry := desktopEntry(`/home/me/My Apps/100%/marrow`)
	if want := `Exec="/home/me/My Apps/100%%/marrow" desktop --background`; !strings.Contains(entry, want) {
		t.Errorf("desktop entry lacks %q:\n%s", want, entry)
	}
	if got, want := runCommand(`C:\Users\Me\AppData\Local\Programs\Marrow\Marrow.exe`), `"C:\Users\Me\AppData\Local\Programs\Marrow\Marrow.exe" desktop --background`; got != want {
		t.Errorf("run command = %q, want %q", got, want)
	}
}
