//go:build linux || darwin || freebsd

package watch

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// dataRuns asks the filesystem which parts of a file have been written,
// and how big its blocks are.
func dataRuns(f *os.File, size int64) ([]Range, int64, error) {
	if f == nil {
		return nil, 0, errors.New("no file")
	}
	fd := int(f.Fd())
	var fs unix.Stat_t
	if err := unix.Fstat(fd, &fs); err != nil {
		return nil, 0, err
	}
	block := int64(fs.Blksize)
	var runs []Range
	var pos int64
	for pos < size {
		a, err := unix.Seek(fd, pos, unix.SEEK_DATA)
		if err != nil {
			if errors.Is(err, unix.ENXIO) {
				break // nothing but hole from here on
			}
			return nil, 0, err
		}
		if a >= size {
			break
		}
		b, err := unix.Seek(fd, a, unix.SEEK_HOLE)
		if err != nil {
			return nil, 0, err
		}
		if b <= a {
			return nil, 0, errors.New("the filesystem's hole map makes no sense")
		}
		runs = append(runs, Range{a, min(b, size)})
		pos = b
	}
	return runs, block, nil
}
