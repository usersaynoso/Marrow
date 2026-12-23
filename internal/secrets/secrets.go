// Package secrets implements envelope encryption for values stored at rest
// (API keys, tunnel tokens, TOTP secrets, client passwords).
//
// Each value is sealed with its own random data key (AES-256-GCM); the data
// key is wrapped by the master key. The master key comes from, in order:
// MARROW_MASTER_KEY, MARROW_MASTER_KEY_FILE, the OS keyring (MARROW_KEYRING=1)
// or an auto-generated file in the data directory.
package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/zalando/go-keyring"
)

const prefix = "mrw1:"

// Box seals and opens secrets with a master key.
type Box struct {
	master []byte
	Source string // env, file, keyring, generated
}

// Options selects where the master key comes from.
type Options struct {
	Key        string // base64, from the environment
	KeyFile    string
	UseKeyring bool
	DataDir    string
}

// New resolves the master key and returns a Box.
func New(o Options) (*Box, error) {
	switch {
	case o.Key != "":
		k, err := decodeKey(o.Key)
		if err != nil {
			return nil, fmt.Errorf("MARROW_MASTER_KEY: %w", err)
		}
		return &Box{master: k, Source: "env"}, nil
	case o.KeyFile != "":
		b, err := os.ReadFile(o.KeyFile)
		if err != nil {
			return nil, err
		}
		k, err := decodeKey(strings.TrimSpace(string(b)))
		if err != nil {
			return nil, fmt.Errorf("master key file: %w", err)
		}
		return &Box{master: k, Source: "file"}, nil
	case o.UseKeyring:
		s, err := keyring.Get("marrow", "master-key")
		if errors.Is(err, keyring.ErrNotFound) {
			k := randomBytes(32)
			if err := keyring.Set("marrow", "master-key", base64.StdEncoding.EncodeToString(k)); err != nil {
				return nil, fmt.Errorf("keyring: %w", err)
			}
			return &Box{master: k, Source: "keyring"}, nil
		}
		if err != nil {
			return nil, fmt.Errorf("keyring: %w", err)
		}
		k, err := decodeKey(s)
		if err != nil {
			return nil, err
		}
		return &Box{master: k, Source: "keyring"}, nil
	}
	path := filepath.Join(o.DataDir, "master.key")
	if b, err := os.ReadFile(path); err == nil {
		k, err := decodeKey(strings.TrimSpace(string(b)))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		return &Box{master: k, Source: "generated"}, nil
	}
	if err := os.MkdirAll(o.DataDir, 0o750); err != nil {
		return nil, err
	}
	k := randomBytes(32)
	if err := os.WriteFile(path, []byte(base64.StdEncoding.EncodeToString(k)+"\n"), 0o600); err != nil {
		return nil, err
	}
	return &Box{master: k, Source: "generated"}, nil
}

// NewWithKey builds a Box from raw key bytes, for tests.
func NewWithKey(k []byte) *Box { return &Box{master: k, Source: "test"} }

func decodeKey(s string) ([]byte, error) {
	k, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		if k, err = base64.RawURLEncoding.DecodeString(s); err != nil {
			return nil, errors.New("master key must be base64")
		}
	}
	if len(k) != 32 {
		return nil, fmt.Errorf("master key must be 32 bytes, got %d", len(k))
	}
	return k, nil
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}

func seal(key, plain []byte) ([]byte, error) {
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil {
		return nil, err
	}
	nonce := randomBytes(gcm.NonceSize())
	return gcm.Seal(nonce, nonce, plain, nil), nil
}

func open(key, sealed []byte) ([]byte, error) {
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil {
		return nil, err
	}
	if len(sealed) < gcm.NonceSize() {
		return nil, errors.New("ciphertext too short")
	}
	return gcm.Open(nil, sealed[:gcm.NonceSize()], sealed[gcm.NonceSize():], nil)
}

// Encrypt seals plain. An empty string stays empty so "unset" is cheap.
func (b *Box) Encrypt(plain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	dek := randomBytes(32)
	wrapped, err := seal(b.master, dek)
	if err != nil {
		return "", err
	}
	body, err := seal(dek, []byte(plain))
	if err != nil {
		return "", err
	}
	return prefix + base64.RawStdEncoding.EncodeToString(wrapped) + "." + base64.RawStdEncoding.EncodeToString(body), nil
}

// Decrypt opens a value produced by Encrypt.
func (b *Box) Decrypt(s string) (string, error) {
	if s == "" {
		return "", nil
	}
	if !strings.HasPrefix(s, prefix) {
		return "", errors.New("not a Marrow secret")
	}
	parts := strings.SplitN(s[len(prefix):], ".", 2)
	if len(parts) != 2 {
		return "", errors.New("malformed secret")
	}
	wrapped, err := base64.RawStdEncoding.DecodeString(parts[0])
	if err != nil {
		return "", err
	}
	body, err := base64.RawStdEncoding.DecodeString(parts[1])
	if err != nil {
		return "", err
	}
	dek, err := open(b.master, wrapped)
	if err != nil {
		return "", errors.New("cannot unwrap data key: wrong master key?")
	}
	plain, err := open(dek, body)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// EncryptJSON seals any JSON-serialisable value.
func (b *Box) EncryptJSON(v any) (string, error) {
	j, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return b.Encrypt(string(j))
}

// DecryptJSON opens a value sealed by EncryptJSON into v. An empty input
// leaves v untouched.
func (b *Box) DecryptJSON(s string, v any) error {
	plain, err := b.Decrypt(s)
	if err != nil || plain == "" {
		return err
	}
	return json.Unmarshal([]byte(plain), v)
}

// Mask is what the API returns in place of a stored secret.
const Mask = "********"

// secretKeys are config field names whose values are never returned.
var secretKeys = []string{"password", "pass", "api_key", "apikey", "token", "secret", "secret_key", "access_key", "private_key", "passphrase", "client_secret", "bot_token", "user_key", "app_token", "webhook_url", "encryption_key"}

// IsSecretKey reports whether a config field name holds a secret.
func IsSecretKey(k string) bool {
	k = strings.ToLower(k)
	for _, s := range secretKeys {
		if k == s || strings.HasSuffix(k, "_"+s) {
			return true
		}
	}
	return false
}

// MaskMap returns a copy of cfg with secret fields replaced by Mask.
func MaskMap(cfg map[string]any) map[string]any {
	out := make(map[string]any, len(cfg))
	for k, v := range cfg {
		if s, ok := v.(string); ok && s != "" && IsSecretKey(k) {
			out[k] = Mask
		} else {
			out[k] = v
		}
	}
	return out
}

// MergeMasked copies stored secrets into incoming wherever the client sent the
// mask back unchanged, so editing a config never wipes a secret.
func MergeMasked(incoming, stored map[string]any) map[string]any {
	out := make(map[string]any, len(incoming))
	for k, v := range incoming {
		if s, ok := v.(string); ok && s == Mask {
			if old, ok := stored[k]; ok {
				out[k] = old
				continue
			}
			out[k] = ""
			continue
		}
		out[k] = v
	}
	return out
}

// Derive returns a 32-byte key for another purpose (storage encryption),
// bound to the master key, a salt and a label. Losing the master key loses
// everything derived from it.
func (b *Box) Derive(salt []byte, label string) ([]byte, error) {
	return hkdf.Key(sha256.New, b.master, salt, label, 32)
}
