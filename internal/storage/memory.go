package storage

import (
	"bytes"
	"context"
	"io"
	"sort"
	"strings"
	"sync"
	"time"
)

// Memory is a backend that keeps files in memory. It stands in for remote
// storage in tests: it is never offered to users.
type Memory struct {
	mu    sync.Mutex
	files map[string][]byte
	// FailPut makes the next uploads fail, to exercise error paths.
	FailPut error
}

// NewMemory returns an empty in-memory backend.
func NewMemory() *Memory { return &Memory{files: map[string][]byte{}} }

func (m *Memory) Kind() string { return "memory" }

func memKey(key string) (string, error) {
	k, err := CleanKey(key)
	return strings.TrimPrefix(k, "/"), err
}

// Keys lists every stored key, sorted.
func (m *Memory) Keys() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, 0, len(m.files))
	for k := range m.files {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (m *Memory) Stat(_ context.Context, key string) (Info, error) {
	k, err := memKey(key)
	if err != nil {
		return Info{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if data, ok := m.files[k]; ok {
		return Info{Key: k, Name: lastPart(k), Size: int64(len(data)), ModTime: time.Now()}, nil
	}
	for other := range m.files {
		if strings.HasPrefix(other, k+"/") {
			return Info{Key: k, Name: lastPart(k), Dir: true}, nil
		}
	}
	return Info{}, ErrNotFound
}

func (m *Memory) List(_ context.Context, dir string) ([]Info, error) {
	prefix := ""
	if strings.Trim(dir, "/") != "" {
		k, err := memKey(dir)
		if err != nil {
			return nil, err
		}
		prefix = k + "/"
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	seen := map[string]bool{}
	var out []Info
	for k, data := range m.files {
		if !strings.HasPrefix(k, prefix) {
			continue
		}
		rest := strings.TrimPrefix(k, prefix)
		if i := strings.Index(rest, "/"); i >= 0 {
			if name := rest[:i]; !seen[name] {
				seen[name] = true
				out = append(out, Info{Key: prefix + name, Name: name, Dir: true})
			}
			continue
		}
		out = append(out, Info{Key: k, Name: rest, Size: int64(len(data))})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

func (m *Memory) Open(_ context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	k, err := memKey(key)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	data, ok := m.files[k]
	m.mu.Unlock()
	if !ok {
		return nil, ErrNotFound
	}
	if offset > int64(len(data)) {
		offset = int64(len(data))
	}
	data = data[offset:]
	if length >= 0 && length < int64(len(data)) {
		data = data[:length]
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

func (m *Memory) Put(_ context.Context, key string, r io.Reader, _ int64) error {
	k, err := memKey(key)
	if err != nil {
		return err
	}
	if m.FailPut != nil {
		return m.FailPut
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.files[k] = data
	m.mu.Unlock()
	return nil
}

func (m *Memory) Move(_ context.Context, from, to string) error {
	src, err := memKey(from)
	if err != nil {
		return err
	}
	dst, err := memKey(to)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	data, ok := m.files[src]
	if !ok {
		return ErrNotFound
	}
	m.files[dst] = data
	delete(m.files, src)
	return nil
}

func (m *Memory) Delete(_ context.Context, key string) error {
	k, err := memKey(key)
	if err != nil {
		return err
	}
	m.mu.Lock()
	delete(m.files, k)
	m.mu.Unlock()
	return nil
}

func (m *Memory) Test(context.Context) error { return nil }
