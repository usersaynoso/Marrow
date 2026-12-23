package api

import (
	"net/http"

	"github.com/usersaynoso/marrow/internal/auth"
	"github.com/usersaynoso/marrow/internal/desktop"
)

// desktopRoutes are the switches for Marrow as a program on someone's own
// computer: starting at sign-in and the icon. They only exist when the
// server was started as the desktop app.
func (s *Server) desktopRoutes() {
	show := func(w http.ResponseWriter, _ *http.Request) error {
		if !s.Runtime.Desktop {
			return errNotFound
		}
		return ok(w, map[string]any{
			"autostart":           desktop.Autostart(),
			"autostart_supported": desktop.AutostartSupported(),
			"tray":                desktop.LoadPrefs().Tray,
			"tray_supported":      desktop.TraySupported,
		})
	}
	s.handle("GET /api/v1/desktop", auth.RoleAdmin, show)
	s.handle("PUT /api/v1/desktop", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		if !s.Runtime.Desktop {
			return errNotFound
		}
		var in struct {
			Autostart *bool `json:"autostart"`
			Tray      *bool `json:"tray"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		if in.Autostart != nil {
			if err := desktop.SetAutostart(*in.Autostart); err != nil {
				return errf(http.StatusInternalServerError, "could not change starting at sign-in: %v", err)
			}
		}
		if in.Tray != nil {
			p := desktop.LoadPrefs()
			p.Tray = *in.Tray
			if err := desktop.SavePrefs(p); err != nil {
				return errf(http.StatusInternalServerError, "could not save the icon setting: %v", err)
			}
		}
		return show(w, r)
	})
}
