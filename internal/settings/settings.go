// Package settings is a small JSON key/value store over the settings table
// for everything a user can change at runtime.
package settings

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sync"

	"github.com/usersaynoso/marrow/internal/db"
)

// Store reads and writes settings with a read-through cache.
type Store struct {
	db    *db.DB
	mu    sync.RWMutex
	cache map[string]string
	subs  []func(key string)
}

func New(d *db.DB) *Store { return &Store{db: d, cache: map[string]string{}} }

// OnChange registers a callback run after any key is written.
func (s *Store) OnChange(fn func(key string)) {
	s.mu.Lock()
	s.subs = append(s.subs, fn)
	s.mu.Unlock()
}

func (s *Store) raw(ctx context.Context, key string) (string, bool, error) {
	s.mu.RLock()
	v, ok := s.cache[key]
	s.mu.RUnlock()
	if ok {
		return v, v != "", nil
	}
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		v, err = "", nil
	}
	if err != nil {
		return "", false, err
	}
	s.mu.Lock()
	s.cache[key] = v
	s.mu.Unlock()
	return v, v != "", nil
}

// Get decodes the value at key into v. When the key is unset v keeps whatever
// defaults the caller put in it and found is false.
func (s *Store) Get(ctx context.Context, key string, v any) (found bool, err error) {
	raw, ok, err := s.raw(ctx, key)
	if err != nil || !ok {
		return false, err
	}
	return true, json.Unmarshal([]byte(raw), v)
}

// Set stores v as JSON at key.
func (s *Store) Set(ctx context.Context, key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, string(b)); err != nil {
		return err
	}
	s.mu.Lock()
	s.cache[key] = string(b)
	subs := append([]func(string){}, s.subs...)
	s.mu.Unlock()
	for _, fn := range subs {
		fn(key)
	}
	return nil
}

// String and Int are conveniences for scalar settings.
func (s *Store) String(ctx context.Context, key, def string) string {
	v := def
	_, _ = s.Get(ctx, key, &v)
	return v
}

func (s *Store) Int(ctx context.Context, key string, def int) int {
	v := def
	_, _ = s.Get(ctx, key, &v)
	return v
}

func (s *Store) Bool(ctx context.Context, key string, def bool) bool {
	v := def
	_, _ = s.Get(ctx, key, &v)
	return v
}

// Invalidate drops the cache, used after a restore.
func (s *Store) Invalidate() {
	s.mu.Lock()
	s.cache = map[string]string{}
	s.mu.Unlock()
}
