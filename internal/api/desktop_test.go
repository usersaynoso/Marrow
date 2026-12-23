package api

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/usersaynoso/marrow/internal/auth"
)

func TestDesktopSettings(t *testing.T) {
	// Keep the test's files out of the real home folder.
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("AppData", filepath.Join(home, "AppData"))

	e := newEnv(t)
	e.setup()
	admin := e.as(auth.RoleAdmin)

	// A plain server has no desktop switches.
	if r := admin.do("GET", "/api/v1/desktop", nil, nil); r.code != 404 {
		t.Fatalf("plain server: got %d, want 404", r.code)
	}

	e.srv.Runtime.Desktop = true
	if r := e.as(auth.RoleEditor).do("GET", "/api/v1/desktop", nil, nil); r.code != 403 {
		t.Fatalf("editor: got %d, want 403", r.code)
	}
	var st struct {
		Autostart          bool `json:"autostart"`
		AutostartSupported bool `json:"autostart_supported"`
		Tray               bool `json:"tray"`
	}
	r := admin.do("GET", "/api/v1/desktop", nil, nil)
	if r.json(t, &st); r.code != 200 || st.Autostart || !st.Tray {
		t.Fatalf("defaults: %d %s", r.code, r.body)
	}
	if !st.AutostartSupported {
		t.Skip("no start at sign-in on this system")
	}

	r = admin.do("PUT", "/api/v1/desktop", map[string]any{"autostart": true, "tray": false}, nil)
	if r.json(t, &st); r.code != 200 || !st.Autostart || st.Tray {
		t.Fatalf("after turning on: %d %s", r.code, r.body)
	}
	// Changing one leaves the other alone.
	r = admin.do("PUT", "/api/v1/desktop", map[string]any{"autostart": false}, nil)
	if r.json(t, &st); r.code != 200 || st.Autostart || st.Tray {
		t.Fatalf("after turning off: %d %s", r.code, r.body)
	}
	if entries, _ := os.ReadDir(filepath.Join(home, ".config", "autostart")); len(entries) != 0 {
		t.Fatalf("the start-at-sign-in entry was left behind: %v", entries)
	}
}
