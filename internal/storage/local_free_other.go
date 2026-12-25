//go:build !unix && !windows

package storage

import (
	"context"
	"errors"
)

// FreeAt is not available on this platform.
func FreeAt(context.Context, string) (free, total int64, err error) {
	return 0, 0, errors.New("free space is not reported on this platform")
}
