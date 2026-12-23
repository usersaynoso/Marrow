package desktop

import (
	"errors"

	"golang.org/x/sys/windows"
)

// MutexName is also checked by the installer, so it can ask for Marrow to be
// closed before replacing it.
const MutexName = "MarrowDesktopInstance"

// Lock makes this the user's one desktop instance. It returns false when
// another is already running; call release on the way out otherwise.
func Lock() (release func(), ok bool) {
	name, _ := windows.UTF16PtrFromString(MutexName)
	h, err := windows.CreateMutex(nil, false, name)
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		if h != 0 {
			_ = windows.CloseHandle(h)
		}
		return nil, false
	}
	if err != nil {
		return func() {}, true // cannot tell; do not block starting
	}
	return func() { _ = windows.CloseHandle(h) }, true
}

// Alert tells the user about a problem when there is no terminal to print to.
func Alert(title, message string) {
	t, _ := windows.UTF16PtrFromString(title)
	m, _ := windows.UTF16PtrFromString(message)
	_, _ = windows.MessageBox(0, m, t, windows.MB_OK|windows.MB_ICONWARNING)
}
