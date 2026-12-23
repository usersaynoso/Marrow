package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// local stores files on this machine. Keys are absolute paths.
type local struct{}

func newLocal(map[string]any) (Backend, error) { return &local{}, nil }

func (l *local) Kind() string { return "local" }

func (l *local) path(key string) (string, error) {
	k, err := CleanKey(key)
	if err != nil {
		return "", err
	}
	p := filepath.FromSlash(k)
	if !filepath.IsAbs(p) {
		return "", fmt.Errorf("local paths must be absolute, got %q", key)
	}
	return p, nil
}

// LocalPath is the file's path on disk.
func (l *local) LocalPath(key string) string {
	p, err := l.path(key)
	if err != nil {
		return ""
	}
	return p
}

func notFound(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return ErrNotFound
	}
	return err
}

func (l *local) Stat(_ context.Context, key string) (Info, error) {
	p, err := l.path(key)
	if err != nil {
		return Info{}, err
	}
	st, err := os.Stat(p)
	if err != nil {
		return Info{}, notFound(err)
	}
	return Info{Key: filepath.ToSlash(p), Name: st.Name(), Size: st.Size(), ModTime: st.ModTime(), Dir: st.IsDir()}, nil
}

func (l *local) List(_ context.Context, dir string) ([]Info, error) {
	p, err := l.path(dir)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(p)
	if err != nil {
		return nil, notFound(err)
	}
	out := make([]Info, 0, len(entries))
	for _, e := range entries {
		if hidden(e.Name()) {
			continue
		}
		st, err := os.Stat(filepath.Join(p, e.Name())) // follows symlinks
		if err != nil {
			continue
		}
		out = append(out, Info{Key: filepath.ToSlash(filepath.Join(p, e.Name())), Name: e.Name(), Size: st.Size(), ModTime: st.ModTime(), Dir: st.IsDir()})
	}
	return out, nil
}

func (l *local) Open(_ context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	p, err := l.path(key)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, notFound(err)
	}
	if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			f.Close()
			return nil, err
		}
	}
	return limit(f, length), nil
}

func (l *local) Put(ctx context.Context, key string, r io.Reader, _ int64) error {
	p, err := l.path(key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	tmp := p + PartSuffix
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, &ctxReader{ctx: ctx, r: r})
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, p)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

func (l *local) Move(_ context.Context, from, to string) error {
	src, err := l.path(from)
	if err != nil {
		return err
	}
	dst, err := l.path(to)
	if err != nil {
		return err
	}
	return MoveLocal(src, dst)
}

func (l *local) Delete(_ context.Context, key string) error {
	p, err := l.path(key)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// RemoveEmptyDir removes dir if nothing is left in it.
func (l *local) RemoveEmptyDir(_ context.Context, dir string) error {
	p, err := l.path(dir)
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(p)
	if err != nil {
		return nil
	}
	for _, e := range entries {
		// Finder and Explorer litter: not a reason to keep a folder.
		if n := e.Name(); n != ".DS_Store" && n != "Thumbs.db" {
			return nil
		}
	}
	for _, e := range entries {
		_ = os.Remove(filepath.Join(p, e.Name()))
	}
	return os.Remove(p)
}

func (l *local) Test(context.Context) error { return nil }

// TestDir checks that a folder exists and can be written to.
func TestDir(dir string) error {
	st, err := os.Stat(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%s does not exist", dir)
		}
		return err
	}
	if !st.IsDir() {
		return fmt.Errorf("%s is not a folder", dir)
	}
	f, err := os.CreateTemp(dir, ".marrow-write-test-*")
	if err != nil {
		return fmt.Errorf("Marrow cannot write to %s: check the folder's permissions", dir)
	}
	name := f.Name()
	f.Close()
	return os.Remove(name)
}

// LinkOrCopy places src at dst without disturbing src: a hardlink when both
// are on one filesystem (instant, no extra space, the torrent keeps seeding),
// otherwise a staged copy. It reports which it did.
func LinkOrCopy(ctx context.Context, src, dst string) (linked bool, err error) {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return false, err
	}
	tmp := dst + PartSuffix
	_ = os.Remove(tmp)
	if os.Link(src, tmp) == nil {
		if err := os.Rename(tmp, dst); err != nil {
			_ = os.Remove(tmp)
			return false, err
		}
		return true, nil
	}
	return false, copyFile(ctx, src, dst)
}

func copyFile(ctx context.Context, src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	return (&local{}).Put(ctx, filepath.ToSlash(dst), in, -1)
}

// MoveLocal renames src to dst, copying across filesystems when it must.
func MoveLocal(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if err := os.Rename(src, dst); err == nil {
		return nil
	} else if errors.Is(err, fs.ErrNotExist) {
		return ErrNotFound
	}
	if err := copyFile(context.Background(), src, dst); err != nil {
		return err
	}
	return os.Remove(src)
}

// SameFile reports whether two paths are the same file on disk (hardlinks).
func SameFile(a, b string) bool {
	sa, err := os.Stat(a)
	if err != nil {
		return false
	}
	sb, err := os.Stat(b)
	if err != nil {
		return false
	}
	return os.SameFile(sa, sb)
}

// Within reports whether path is inside dir.
func Within(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// ctxReader stops a long copy when its context ends.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c *ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}
