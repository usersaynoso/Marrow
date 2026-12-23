//go:build !windows && !darwin

package desktop

import _ "embed"

//go:embed icons/tray.png
var trayIcon []byte
