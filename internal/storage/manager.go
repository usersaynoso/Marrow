package storage

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"sync"

	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/secrets"
)

// Meta is what the rest of Marrow needs to know about a backend.
type Meta struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Enabled   bool   `json:"enabled"`
	Remote    bool   `json:"remote"`
	Metered   bool   `json:"metered"`
	Encrypted bool   `json:"encrypted"`
}

// Manager builds backends from their stored settings and keeps them open.
type Manager struct {
	DB  *db.DB
	Box *secrets.Box

	mu        sync.Mutex
	cache     map[int64]cached
	overrides map[int64]Backend
}

// Override makes Get return b for a backend id, whatever its stored
// settings say. Tests use it to stand a fake in for remote storage.
func (m *Manager) Override(id int64, b Backend) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.overrides == nil {
		m.overrides = map[int64]Backend{}
	}
	m.overrides[id] = b
}

type cached struct {
	stamp string
	b     Backend
	meta  Meta
}

// NewManager returns a Manager.
func NewManager(d *db.DB, box *secrets.Box) *Manager {
	return &Manager{DB: d, Box: box, cache: map[int64]cached{}}
}

// EnsureLocal makes sure there is a backend for this server's own disks.
func (m *Manager) EnsureLocal(ctx context.Context) error {
	_, err := m.DB.ExecContext(ctx, `INSERT INTO storage_backends (name, kind, enabled, created_at)
		SELECT 'This server', 'local', 1, ? WHERE NOT EXISTS (SELECT 1 FROM storage_backends WHERE kind = 'local')`, db.Now())
	return err
}

// NewSalt returns a fresh encryption salt for a backend's settings.
func NewSalt() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.StdEncoding.EncodeToString(b)
}

// Build makes a backend from settings, adding encryption when they ask for it.
func (m *Manager) Build(kind string, cfg map[string]any) (Backend, error) {
	b, err := New(kind, cfg)
	if err != nil {
		return nil, err
	}
	if !Remote(kind) || !boolean(cfg, "encrypt") {
		return b, nil
	}
	salt, err := base64.StdEncoding.DecodeString(str(cfg, "encryption_salt"))
	if err != nil || len(salt) < 16 {
		return nil, errors.New("this storage is set to encrypt but has no encryption salt - save its settings again")
	}
	key, err := m.Box.Derive(salt, "marrow storage encryption v1")
	if err != nil {
		return nil, err
	}
	return Encrypted(b, key)
}

// Get returns the backend with the given id.
func (m *Manager) Get(ctx context.Context, id int64) (Backend, Meta, error) {
	var meta Meta
	var enc string
	err := m.DB.QueryRowContext(ctx, `SELECT id, name, kind, enabled, config_enc FROM storage_backends WHERE id = ?`, id).Scan(&meta.ID, &meta.Name, &meta.Kind, &meta.Enabled, &enc)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, meta, errors.New("that storage no longer exists")
	}
	if err != nil {
		return nil, meta, err
	}
	meta.Remote, meta.Metered = Remote(meta.Kind), Metered(meta.Kind)
	m.mu.Lock()
	c, ok := m.cache[id]
	over := m.overrides[id]
	m.mu.Unlock()
	if over != nil {
		meta.Encrypted = IsEncrypted(over)
		return over, meta, nil
	}
	stamp := meta.Kind + "\x00" + enc
	if ok && c.stamp == stamp {
		c.meta.Name, c.meta.Enabled = meta.Name, meta.Enabled
		return c.b, c.meta, nil
	}
	cfg := map[string]any{}
	if enc != "" {
		if err := m.Box.DecryptJSON(enc, &cfg); err != nil {
			return nil, meta, fmt.Errorf("the settings for %s cannot be read with this master key", meta.Name)
		}
	}
	b, err := m.Build(meta.Kind, cfg)
	if err != nil {
		return nil, meta, fmt.Errorf("%s: %w", meta.Name, err)
	}
	meta.Encrypted = IsEncrypted(b)
	m.mu.Lock()
	m.cache[id] = cached{stamp: stamp, b: b, meta: meta}
	m.mu.Unlock()
	return b, meta, nil
}

// Metas lists every backend without connecting to any.
func (m *Manager) Metas(ctx context.Context) ([]Meta, error) {
	rows, err := m.DB.QueryContext(ctx, `SELECT id, name, kind, enabled, config_enc FROM storage_backends ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Meta
	for rows.Next() {
		var meta Meta
		var enc string
		if err := rows.Scan(&meta.ID, &meta.Name, &meta.Kind, &meta.Enabled, &enc); err != nil {
			return nil, err
		}
		meta.Remote, meta.Metered = Remote(meta.Kind), Metered(meta.Kind)
		if meta.Remote && enc != "" {
			cfg := map[string]any{}
			if m.Box.DecryptJSON(enc, &cfg) == nil {
				meta.Encrypted = boolean(cfg, "encrypt")
			}
		}
		out = append(out, meta)
	}
	return out, rows.Err()
}
