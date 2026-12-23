//go:build !windows

package desktop

import (
	"os"
	"path/filepath"
	"syscall"
)

// Lock makes this the user's one desktop instance. It returns false when
// another is already running; call release on the way out otherwise.
func Lock() (release func(), ok bool) {
	if err := os.MkdirAll(Dir(), 0o750); err != nil {
		return func() {}, true // cannot tell; do not block starting
	}
	f, err := os.OpenFile(filepath.Join(Dir(), "desktop.lock"), os.O_CREATE|os.O_RDWR, 0o640)
	if err != nil {
		return func() {}, true
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, false
	}
	return func() { f.Close() }, true
}

// Alert tells the user about a problem when there is no terminal to print to.
func Alert(title, message string) { alert(title, message) }
