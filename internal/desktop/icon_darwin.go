package desktop

import _ "embed"

// A black-on-clear template image: macOS tints it for light and dark menu bars.
//
//go:embed icons/tray-template.png
var trayIcon []byte
