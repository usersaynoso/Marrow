package desktop

import (
	"os"
	"path/filepath"
)

func autostartPath() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "autostart", "marrow.desktop"), nil
}

// AutostartSupported reports whether Marrow can start itself at sign-in here.
func AutostartSupported() bool { return true }

// Autostart reports whether Marrow starts when the user signs in.
func Autostart() bool {
	p, err := autostartPath()
	if err != nil {
		return false
	}
	_, err = os.Stat(p)
	return err == nil
}

// SetAutostart turns starting at sign-in on or off.
func SetAutostart(on bool) error {
	p, err := autostartPath()
	if err != nil {
		return err
	}
	if !on {
		return removeFile(p)
	}
	exe, err := selfPath()
	if err != nil {
		return err
	}
	return writeFile(p, desktopEntry(exe))
}
