// Package storage is Marrow's file layer. Every library file lives on a
// backend (this server's disk, an S3-compatible bucket, an SFTP server or a
// WebDAV share) behind one interface, so importing, playing and deleting work
// the same way wherever the file is.
package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"time"
)

// ErrNotFound means the key does not exist.
var ErrNotFound = errors.New("file not found")

// PartSuffix marks an upload that has not finished. Files with this suffix
// are never listed and are safe to delete.
const PartSuffix = ".marrow-part"

// TrashDir is where deleted files wait, inside each root folder.
const TrashDir = ".marrow-trash"

// Info describes a file or folder.
type Info struct {
	Key     string    `json:"key"`
	Name    string    `json:"name"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"mod_time"`
	Dir     bool      `json:"dir"`
}

// Backend is one place files can live. Keys are slash-separated paths.
type Backend interface {
	Kind() string
	Stat(ctx context.Context, key string) (Info, error)
	// List returns the direct children of a folder.
	List(ctx context.Context, dir string) ([]Info, error)
	// Open reads from offset; length < 0 reads to the end.
	Open(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error)
	// Put stores a file. It is staged: the key only appears once the whole
	// file has arrived. size is -1 when unknown.
	Put(ctx context.Context, key string, r io.Reader, size int64) error
	Move(ctx context.Context, from, to string) error
	// Delete removes a file. A missing file is not an error.
	Delete(ctx context.Context, key string) error
	// Test checks that the backend can be reached, read and written.
	Test(ctx context.Context) error
}

// LocalPather is implemented by backends whose files are ordinary paths on
// this machine: they can be hardlinked and handed straight to ffmpeg.
type LocalPather interface {
	LocalPath(key string) string
}

// Spacer reports free space where a backend knows it.
type Spacer interface {
	Free(ctx context.Context) (free, total int64, err error)
}

// Remover lets a backend tidy an empty folder.
type Remover interface {
	RemoveEmptyDir(ctx context.Context, dir string) error
}

// Kinds lists the supported backend kinds.
var Kinds = []string{"local", "s3", "sftp", "webdav"}

// Remote reports whether a kind stores files away from this machine.
func Remote(kind string) bool { return kind != "local" }

// Metered reports whether reading from a kind usually costs money.
func Metered(kind string) bool { return kind == "s3" }

// New builds a backend from its kind and settings.
func New(kind string, cfg map[string]any) (Backend, error) {
	switch kind {
	case "local":
		return newLocal(cfg)
	case "s3":
		return newS3(cfg)
	case "sftp":
		return newSFTP(cfg)
	case "webdav":
		return newWebDAV(cfg)
	}
	return nil, fmt.Errorf("unknown storage kind %q", kind)
}

// CleanKey normalises a key and refuses anything that climbs out of its root.
func CleanKey(key string) (string, error) {
	key = strings.ReplaceAll(key, "\\", "/")
	for _, part := range strings.Split(key, "/") {
		if part == ".." {
			return "", fmt.Errorf("invalid path %q", key)
		}
	}
	abs := strings.HasPrefix(key, "/")
	key = path.Clean("/" + key)
	if !abs {
		key = strings.TrimPrefix(key, "/")
	}
	if key == "" || key == "." {
		return "", errors.New("empty path")
	}
	return key, nil
}

// Join joins key parts with slashes, keeping a leading slash.
func Join(parts ...string) string {
	var keep []string
	for i, p := range parts {
		if i > 0 {
			p = strings.TrimLeft(p, "/")
		}
		p = strings.TrimRight(p, "/")
		if p != "" || i == 0 && strings.HasPrefix(parts[0], "/") {
			keep = append(keep, p)
		}
	}
	return strings.Join(keep, "/")
}

func str(cfg map[string]any, key string) string {
	switch v := cfg[key].(type) {
	case string:
		return strings.TrimSpace(v)
	case float64:
		return fmt.Sprintf("%v", v)
	}
	return ""
}

func boolean(cfg map[string]any, key string) bool {
	switch v := cfg[key].(type) {
	case bool:
		return v
	case string:
		return v == "true" || v == "1"
	}
	return false
}

func integer(cfg map[string]any, key string, def int) int {
	switch v := cfg[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case string:
		var n int
		if _, err := fmt.Sscanf(v, "%d", &n); err == nil {
			return n
		}
	}
	return def
}

func hidden(name string) bool {
	return strings.HasSuffix(name, PartSuffix)
}

// limitCloser reads at most n bytes, then closes the source with the reader.
type limitCloser struct {
	io.Reader
	c io.Closer
}

func (l limitCloser) Close() error { return l.c.Close() }

func limit(rc io.ReadCloser, length int64) io.ReadCloser {
	if length < 0 {
		return rc
	}
	return limitCloser{Reader: io.LimitReader(rc, length), c: rc}
}

// File gives random access to a stored file by opening ranges on demand. It
// is what the player, the hasher and http.ServeContent read through.
type File struct {
	ctx  context.Context
	b    Backend
	key  string
	size int64
	pos  int64
	rc   io.ReadCloser
	at   int64 // position of rc
}

// OpenFile returns a seekable view of key.
func OpenFile(ctx context.Context, b Backend, key string) (*File, error) {
	info, err := b.Stat(ctx, key)
	if err != nil {
		return nil, err
	}
	if info.Dir {
		return nil, ErrNotFound
	}
	return &File{ctx: ctx, b: b, key: key, size: info.Size}, nil
}

// Size is the file's length in bytes.
func (f *File) Size() int64 { return f.size }

func (f *File) Read(p []byte) (int, error) {
	if f.pos >= f.size {
		return 0, io.EOF
	}
	if f.rc != nil && f.at != f.pos {
		// A short hop forward is cheaper than a new request.
		if gap := f.pos - f.at; gap > 0 && gap <= 256<<10 {
			if _, err := io.CopyN(io.Discard, f.rc, gap); err == nil {
				f.at = f.pos
			}
		}
		if f.at != f.pos {
			_ = f.rc.Close()
			f.rc = nil
		}
	}
	if f.rc == nil {
		rc, err := f.b.Open(f.ctx, f.key, f.pos, -1)
		if err != nil {
			return 0, err
		}
		f.rc, f.at = rc, f.pos
	}
	n, err := f.rc.Read(p)
	f.pos += int64(n)
	f.at += int64(n)
	if err == io.EOF && f.pos < f.size {
		// The connection ended early; the next Read reopens from here.
		_ = f.rc.Close()
		f.rc = nil
		if n > 0 {
			err = nil
		} else {
			err = io.ErrUnexpectedEOF
		}
	}
	return n, err
}

func (f *File) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekCurrent:
		offset += f.pos
	case io.SeekEnd:
		offset += f.size
	}
	if offset < 0 {
		return 0, errors.New("seek before the start of the file")
	}
	f.pos = offset
	return offset, nil
}

// ReadAt reads a range without disturbing the stream position.
func (f *File) ReadAt(p []byte, off int64) (int, error) {
	if off >= f.size {
		return 0, io.EOF
	}
	rc, err := f.b.Open(f.ctx, f.key, off, int64(len(p)))
	if err != nil {
		return 0, err
	}
	defer rc.Close()
	n, err := io.ReadFull(rc, p)
	if err == io.ErrUnexpectedEOF {
		err = io.EOF
	}
	return n, err
}

func (f *File) Close() error {
	if f.rc != nil {
		err := f.rc.Close()
		f.rc = nil
		return err
	}
	return nil
}
