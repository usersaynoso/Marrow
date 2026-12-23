package desktop

import (
	"os"
	"path/filepath"
)

func agentPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "LaunchAgents", launchAgentLabel+".plist"), nil
}

// AutostartSupported reports whether Marrow can start itself at sign-in here.
func AutostartSupported() bool { return true }

// Autostart reports whether Marrow starts when the user signs in.
func Autostart() bool {
	p, err := agentPath()
	if err != nil {
		return false
	}
	_, err = os.Stat(p)
	return err == nil
}

// SetAutostart turns starting at sign-in on or off. launchd reads the file
// at the next sign-in, so nothing needs loading now.
func SetAutostart(on bool) error {
	p, err := agentPath()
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
	return writeFile(p, launchAgent(exe))
}
