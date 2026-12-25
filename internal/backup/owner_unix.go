//go:build unix

package backup

import (
	"os"
	"syscall"
)

// SameOwner gives a file the owner of another, when Marrow has the right to:
// a command run by root on a service's data folder must not leave files there
// that the service cannot read.
func SameOwner(path, like string) {
	if os.Geteuid() != 0 {
		return
	}
	if fi, err := os.Stat(like); err == nil {
		if st, ok := fi.Sys().(*syscall.Stat_t); ok {
			_ = os.Lchown(path, int(st.Uid), int(st.Gid))
		}
	}
}
