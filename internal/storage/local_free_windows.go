package storage

import (
	"context"

	"golang.org/x/sys/windows"
)

// FreeAt reports free and total bytes on the volume holding dir.
func FreeAt(_ context.Context, dir string) (free, total int64, err error) {
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return 0, 0, err
	}
	var avail, size uint64
	if err := windows.GetDiskFreeSpaceEx(p, &avail, &size, nil); err != nil {
		return 0, 0, err
	}
	return int64(avail), int64(size), nil
}
