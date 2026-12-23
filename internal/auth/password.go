package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
)

// Argon2Params are tunable so constrained NAS boxes can lower memory.
type Argon2Params struct {
	MemoryKiB uint32 `json:"memory_kib"`
	Time      uint32 `json:"time"`
	Threads   uint8  `json:"threads"`
}

// DefaultArgon2 follows the OWASP baseline for Argon2id.
var DefaultArgon2 = Argon2Params{MemoryKiB: 64 * 1024, Time: 3, Threads: 2}

func (p Argon2Params) normalised() Argon2Params {
	if p.MemoryKiB < 8*1024 {
		p.MemoryKiB = DefaultArgon2.MemoryKiB
	}
	if p.Time < 1 {
		p.Time = DefaultArgon2.Time
	}
	if p.Threads < 1 {
		p.Threads = DefaultArgon2.Threads
	}
	return p
}

const (
	saltLen = 16
	keyLen  = 32
)

// HashPassword returns a PHC-format Argon2id hash.
func HashPassword(password string, p Argon2Params) (string, error) {
	p = p.normalised()
	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(password), salt, p.Time, p.MemoryKiB, p.Threads, keyLen)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, p.MemoryKiB, p.Time, p.Threads,
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key)), nil
}

func parseHash(encoded string) (p Argon2Params, salt, key []byte, err error) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return p, nil, nil, errors.New("not an argon2id hash")
	}
	var version int
	if _, err = fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return p, nil, nil, errors.New("unsupported argon2 version")
	}
	if _, err = fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &p.MemoryKiB, &p.Time, &p.Threads); err != nil {
		return p, nil, nil, errors.New("bad argon2 parameters")
	}
	if salt, err = base64.RawStdEncoding.DecodeString(parts[4]); err != nil {
		return p, nil, nil, err
	}
	if key, err = base64.RawStdEncoding.DecodeString(parts[5]); err != nil {
		return p, nil, nil, err
	}
	// Refuse absurd parameters from a tampered row rather than allocate them.
	if p.MemoryKiB > 4*1024*1024 || p.Time > 64 || p.Threads == 0 || len(key) == 0 || len(key) > 128 {
		return p, nil, nil, errors.New("argon2 parameters out of range")
	}
	return p, salt, key, nil
}

// VerifyPassword checks password against an encoded hash in constant time.
func VerifyPassword(password, encoded string) bool {
	p, salt, key, err := parseHash(encoded)
	if err != nil {
		return false
	}
	other := argon2.IDKey([]byte(password), salt, p.Time, p.MemoryKiB, p.Threads, uint32(len(key)))
	return subtle.ConstantTimeCompare(key, other) == 1
}

// NeedsRehash reports whether encoded was made with different parameters.
func NeedsRehash(encoded string, want Argon2Params) bool {
	p, _, _, err := parseHash(encoded)
	return err != nil || p != want.normalised()
}

// MinPasswordLength is the shortest password accepted. The web forms use the
// same figure (web/src/lib/password.ts).
const MinPasswordLength = 4

// ValidatePassword enforces the minimum password policy.
func ValidatePassword(pw string) error {
	if len(pw) < MinPasswordLength {
		return fmt.Errorf("password must be at least %d characters", MinPasswordLength)
	}
	if len(pw) > 1024 {
		return errors.New("password is too long")
	}
	return nil
}
