//go:build !(windows || linux || (darwin && cgo))

package desktop

// TraySupported reports whether this build can show an icon.
const TraySupported = false

// RunTray does nothing in a build without an icon.
func RunTray(TrayOptions) {}

// QuitTray does nothing in a build without an icon.
func QuitTray() {}
