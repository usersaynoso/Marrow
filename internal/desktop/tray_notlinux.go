//go:build !linux

package desktop

// TrayAvailable reports whether an icon can be shown right now.
func TrayAvailable() bool { return TraySupported }
