package watch

import (
	"bytes"
	"errors"
	"io"
	"math"
	"os"
	"time"
)

var rar5Signature = []byte("Rar!\x1a\x07\x01\x00")

// rarHead is the first file header of a RAR5 volume.
type rarHead struct {
	name     string // the file's base name
	offset   int64  // where its data starts in the volume
	size     int64  // how many bytes of the file this volume holds
	unpacked int64  // the whole file's size
	stored   bool   // kept as it is: not compressed, not encrypted
}

// rarSeen remembers a volume's header, or that it had none worth having,
// until the volume changes.
type rarSeen struct {
	size  int64
	mtime time.Time
	head  *rarHead
}

var errRar = errors.New("not a RAR5 header Marrow can use")

// vint reads RAR5's variable-length number: seven bits a byte, low bits
// first, the top bit saying another byte follows.
func vint(b []byte, i int) (uint64, int, error) {
	var v uint64
	for shift := uint(0); shift < 70; shift += 7 {
		if i < 0 || i >= len(b) {
			return 0, 0, errRar
		}
		x := b[i]
		i++
		if shift == 63 && x > 1 {
			return 0, 0, errRar // would not fit in 64 bits
		}
		v |= uint64(x&0x7f) << shift
		if x&0x80 == 0 {
			return v, i, nil
		}
	}
	return 0, 0, errRar
}

// parseRar5 finds the first file header in the opening bytes of a volume.
// The bytes come from a download, so nothing in them is trusted: every
// length and offset is checked against what was actually read.
func parseRar5(b []byte) (*rarHead, error) {
	if !bytes.HasPrefix(b, rar5Signature) {
		return nil, errRar
	}
	num := func(i int) (int64, int, error) {
		v, j, err := vint(b, i)
		if err != nil || v > math.MaxInt64/4 {
			return 0, 0, errRar
		}
		return int64(v), j, nil
	}
	pos := len(rar5Signature)
	for range 64 { // a volume has a handful of headers before its first file
		if pos+8 >= len(b) {
			return nil, errRar
		}
		headSize, i, err := num(pos + 4) // after the header's CRC32
		if err != nil {
			return nil, err
		}
		start := i
		end := int64(start) + headSize // where this header stops
		if headSize == 0 || end > int64(len(b)) {
			return nil, errRar
		}
		headType, i, err := num(i)
		if err != nil {
			return nil, err
		}
		flags, i, err := num(i)
		if err != nil {
			return nil, err
		}
		var extraSize, dataSize int64
		if flags&1 != 0 {
			if extraSize, i, err = num(i); err != nil {
				return nil, err
			}
		}
		if flags&2 != 0 {
			if dataSize, i, err = num(i); err != nil {
				return nil, err
			}
		}
		switch headType {
		case 2: // a file
			return parseRarFile(b[:end], i, end, extraSize, dataSize)
		case 4, 5: // headers are encrypted, or the archive has ended
			return nil, errRar
		}
		next := end + dataSize
		if next <= int64(pos) || next > int64(len(b)) {
			return nil, errRar
		}
		pos = int(next)
	}
	return nil, errRar
}

func parseRarFile(b []byte, i int, end, extraSize, dataSize int64) (*rarHead, error) {
	num := func(i int) (int64, int, error) {
		v, j, err := vint(b, i)
		if err != nil || v > math.MaxInt64/4 {
			return 0, 0, errRar
		}
		return int64(v), j, nil
	}
	fileFlags, i, err := num(i)
	if err != nil {
		return nil, err
	}
	unpacked, i, err := num(i)
	if err != nil {
		return nil, err
	}
	if _, i, err = num(i); err != nil { // attributes
		return nil, err
	}
	if fileFlags&2 != 0 {
		i += 4 // modification time
	}
	if fileFlags&4 != 0 {
		i += 4 // CRC32
	}
	comp, i, err := num(i)
	if err != nil {
		return nil, err
	}
	if _, i, err = num(i); err != nil { // host system
		return nil, err
	}
	nameLen, i, err := num(i)
	if err != nil {
		return nil, err
	}
	if fileFlags&1 != 0 || fileFlags&8 != 0 { // a folder, or a size not yet known
		return nil, errRar
	}
	if nameLen <= 0 || nameLen > 4096 || int64(i)+nameLen+extraSize > end || extraSize < 0 {
		return nil, errRar
	}
	name := baseName(string(b[i : int64(i)+nameLen]))
	if name == "" || name == "." || name == ".." || name == "/" {
		return nil, errRar
	}
	h := &rarHead{name: name, offset: end, size: dataSize, unpacked: unpacked, stored: (comp>>7)&7 == 0}
	// The extra area sits at the end of the header. An encryption record
	// (type 1) there means the bytes are not the film's own.
	for x := int(end - extraSize); x < int(end); {
		recSize, j, err := num(x)
		if err != nil || recSize <= 0 || int64(j)+recSize > end {
			h.stored = false
			break
		}
		recType, _, err := num(j)
		if err != nil || recType == 1 {
			h.stored = false
			break
		}
		x = j + int(recSize)
	}
	return h, nil
}

// rarHeadOf reads a volume's first file header, remembering the answer
// until the file changes so a hundred volumes are not re-read every second.
func (t *Target) rarHeadOf(p string) *rarHead {
	fi, err := os.Lstat(p)
	if err != nil || !fi.Mode().IsRegular() {
		return nil
	}
	if seen, ok := t.rarHeads[p]; ok && seen.size == fi.Size() && seen.mtime.Equal(fi.ModTime()) {
		return seen.head
	}
	var head *rarHead
	if f, err := openRegular(p); err == nil {
		b := make([]byte, rarReadMax)
		n, _ := io.ReadFull(f, b)
		f.Close()
		if h, err := parseRar5(b[:n]); err == nil && h.offset >= 0 && h.size > 0 && h.offset+h.size <= fi.Size() {
			// Only a header whose data really fits inside the volume.
			head = h
		}
	}
	if t.rarHeads == nil {
		t.rarHeads = map[string]rarSeen{}
	}
	t.rarHeads[p] = rarSeen{size: fi.Size(), mtime: fi.ModTime(), head: head}
	return head
}
