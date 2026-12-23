//go:build unix

package storage

import (
	"context"

	"golang.org/x/sys/unix"
)

// FreeAt reports free and total bytes on the filesystem holding dir.
func FreeAt(_ context.Context, dir string) (free, total int64, err error) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return 0, 0, err
	}
	return int64(st.Bavail) * int64(st.Bsize), int64(st.Blocks) * int64(st.Bsize), nil
}
