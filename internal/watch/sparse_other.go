//go:build !(linux || darwin || freebsd)

package watch

import (
	"errors"
	"os"
)

// dataRuns cannot be answered here (Windows has no SEEK_DATA), so a file
// NZBGet writes in place can only be watched once it has finished.
func dataRuns(*os.File, int64) ([]Range, int64, error) {
	return nil, 0, errors.New("this system cannot say which parts of a file are written")
}
