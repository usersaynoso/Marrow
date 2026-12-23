package desktop

import "github.com/godbus/dbus/v5"

// TrayAvailable reports whether an icon can be shown right now. On Linux it
// needs the desktop session's message bus; without one (a terminal over SSH,
// a server with no desktop) Marrow simply runs without the icon.
func TrayAvailable() bool {
	_, err := dbus.SessionBus()
	return err == nil
}
