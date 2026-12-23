//go:build !linux && !darwin && !windows

package desktop

import "errors"

// AutostartSupported reports whether Marrow can start itself at sign-in here.
func AutostartSupported() bool { return false }

// Autostart reports whether Marrow starts when the user signs in.
func Autostart() bool { return false }

// SetAutostart turns starting at sign-in on or off.
func SetAutostart(bool) error {
	return errors.New("starting at sign-in is not supported on this system")
}
