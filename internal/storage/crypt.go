package storage

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
)

// Client-side encryption for remote backends. A file is a 16-byte header
// followed by AES-256-GCM chunks of 64 KiB, so any range can be decrypted
// without reading what comes before it, and every chunk is authenticated.
//
//	header: "MRWENC1\0" | 8 random bytes (nonce prefix)
//	chunk:  ciphertext | 16-byte tag
//	nonce:  prefix | big-endian chunk index
//	AAD:    one byte, 1 on the final chunk (so truncation is detected)
//
// File names are not encrypted. Encrypted objects carry the suffix .mrw so
// they can sit beside files stored before encryption was switched on.

const (
	cryptMagic  = "MRWENC1\x00"
	cryptHeader = 16
	cryptChunk  = 64 << 10
	cryptTag    = 16
	// CryptSuffix marks an encrypted object.
	CryptSuffix = ".mrw"
)

// ErrCorrupt means an encrypted file failed authentication.
var ErrCorrupt = errors.New("the encrypted file is damaged or was written with a different key")

type crypt struct {
	Backend
	aead cipher.AEAD
}

// Encrypted wraps a backend so that everything written through it is
// encrypted with key (32 bytes). Files already stored in the clear stay
// readable.
func Encrypted(b Backend, key []byte) (Backend, error) {
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(blk)
	if err != nil {
		return nil, err
	}
	return &crypt{Backend: b, aead: aead}, nil
}

// IsEncrypted reports whether a backend encrypts what it stores.
func IsEncrypted(b Backend) bool {
	_, ok := b.(*crypt)
	return ok
}

func cipherSize(plain int64) int64 {
	chunks := (plain + cryptChunk - 1) / cryptChunk
	if chunks == 0 {
		chunks = 1
	}
	return cryptHeader + plain + chunks*cryptTag
}

func plainSize(cipherLen int64) int64 {
	body := cipherLen - cryptHeader
	if body < cryptTag {
		return 0
	}
	full := body / (cryptChunk + cryptTag)
	rem := body % (cryptChunk + cryptTag)
	n := full * cryptChunk
	if rem > cryptTag {
		n += rem - cryptTag
	}
	return n
}

func (c *crypt) nonce(prefix []byte, index uint32) []byte {
	n := make([]byte, 12)
	copy(n, prefix)
	binary.BigEndian.PutUint32(n[8:], index)
	return n
}

// encReader turns a plaintext stream into the encrypted format.
type encReader struct {
	c      *crypt
	src    io.Reader
	prefix []byte
	index  uint32
	cur    []byte // plaintext chunk read ahead
	out    bytes.Buffer
	done   bool
	primed bool
}

func (e *encReader) fill() ([]byte, error) {
	buf := make([]byte, cryptChunk)
	n, err := io.ReadFull(e.src, buf)
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		return buf[:n], io.EOF
	}
	return buf[:n], err
}

func (e *encReader) Read(p []byte) (int, error) {
	for e.out.Len() == 0 {
		if e.done {
			return 0, io.EOF
		}
		if !e.primed {
			e.primed = true
			e.out.WriteString(cryptMagic)
			e.out.Write(e.prefix)
			cur, err := e.fill()
			if err != nil && err != io.EOF {
				return 0, err
			}
			e.cur = cur
			if err == io.EOF {
				e.seal(true)
			}
			continue
		}
		// Read one chunk ahead to learn whether the current one is the last.
		next, err := e.fill()
		if err != nil && err != io.EOF {
			return 0, err
		}
		if len(next) == 0 {
			e.seal(true)
			continue
		}
		e.seal(false)
		e.cur = next
		if err == io.EOF {
			e.seal(true)
		}
	}
	return e.out.Read(p)
}

func (e *encReader) seal(final bool) {
	aad := []byte{0}
	if final {
		aad[0] = 1
		e.done = true
	}
	e.out.Write(e.c.aead.Seal(nil, e.c.nonce(e.prefix, e.index), e.cur, aad))
	e.index++
	e.cur = nil
}

func (c *crypt) Put(ctx context.Context, key string, r io.Reader, size int64) error {
	prefix := make([]byte, 8)
	if _, err := rand.Read(prefix); err != nil {
		return err
	}
	if size >= 0 {
		size = cipherSize(size)
	}
	return c.Backend.Put(ctx, key+CryptSuffix, &encReader{c: c, src: r, prefix: prefix}, size)
}

// resolve finds the stored object for key: encrypted first, then plain.
func (c *crypt) resolve(ctx context.Context, key string) (Info, bool, error) {
	info, err := c.Backend.Stat(ctx, key+CryptSuffix)
	if err == nil && !info.Dir {
		return info, true, nil
	}
	if err != nil && !errors.Is(err, ErrNotFound) {
		return Info{}, false, err
	}
	info, err = c.Backend.Stat(ctx, key)
	return info, false, err
}

func (c *crypt) Stat(ctx context.Context, key string) (Info, error) {
	info, enc, err := c.resolve(ctx, key)
	if err != nil {
		return Info{}, err
	}
	if enc {
		info.Key = strings.TrimSuffix(info.Key, CryptSuffix)
		info.Name = strings.TrimSuffix(info.Name, CryptSuffix)
		info.Size = plainSize(info.Size)
	}
	return info, nil
}

func (c *crypt) List(ctx context.Context, dir string) ([]Info, error) {
	list, err := c.Backend.List(ctx, dir)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if !list[i].Dir && strings.HasSuffix(list[i].Name, CryptSuffix) {
			list[i].Key = strings.TrimSuffix(list[i].Key, CryptSuffix)
			list[i].Name = strings.TrimSuffix(list[i].Name, CryptSuffix)
			list[i].Size = plainSize(list[i].Size)
		}
	}
	return list, nil
}

func (c *crypt) Open(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	info, enc, err := c.resolve(ctx, key)
	if err != nil {
		return nil, err
	}
	if !enc {
		return c.Backend.Open(ctx, key, offset, length)
	}
	size := plainSize(info.Size)
	if offset >= size {
		return io.NopCloser(bytes.NewReader(nil)), nil
	}
	if length < 0 || offset+length > size {
		length = size - offset
	}
	head, err := c.Backend.Open(ctx, key+CryptSuffix, 0, cryptHeader)
	if err != nil {
		return nil, err
	}
	header := make([]byte, cryptHeader)
	_, err = io.ReadFull(head, header)
	head.Close()
	if err != nil || string(header[:8]) != cryptMagic {
		return nil, ErrCorrupt
	}
	first := offset / cryptChunk
	last := (info.Size - cryptHeader - 1) / (cryptChunk + cryptTag)
	rc, err := c.Backend.Open(ctx, key+CryptSuffix, cryptHeader+first*(cryptChunk+cryptTag), -1)
	if err != nil {
		return nil, err
	}
	return &decReader{c: c, src: rc, prefix: header[8:], index: first, last: last, skip: offset - first*cryptChunk, left: length}, nil
}

type decReader struct {
	c      *crypt
	src    io.ReadCloser
	prefix []byte
	index  int64
	last   int64
	skip   int64
	left   int64
	buf    []byte
}

func (d *decReader) Read(p []byte) (int, error) {
	if d.left <= 0 {
		return 0, io.EOF
	}
	for len(d.buf) == 0 {
		if d.index > d.last {
			return 0, io.ErrUnexpectedEOF
		}
		sealed := make([]byte, cryptChunk+cryptTag)
		n, err := io.ReadFull(d.src, sealed)
		if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
			return 0, err
		}
		final := d.index == d.last
		if n < cryptTag || (!final && n != len(sealed)) {
			return 0, ErrCorrupt
		}
		aad := []byte{0}
		if final {
			aad[0] = 1
		}
		plain, err := d.c.aead.Open(nil, d.c.nonce(d.prefix, uint32(d.index)), sealed[:n], aad)
		if err != nil {
			return 0, fmt.Errorf("%w (chunk %d)", ErrCorrupt, d.index)
		}
		d.index++
		if d.skip > 0 {
			if d.skip >= int64(len(plain)) {
				d.skip -= int64(len(plain))
				continue
			}
			plain = plain[d.skip:]
			d.skip = 0
		}
		d.buf = plain
	}
	n := copy(p, d.buf)
	if int64(n) > d.left {
		n = int(d.left)
	}
	d.buf = d.buf[n:]
	d.left -= int64(n)
	return n, nil
}

func (d *decReader) Close() error { return d.src.Close() }

func (c *crypt) Move(ctx context.Context, from, to string) error {
	_, enc, err := c.resolve(ctx, from)
	if err != nil {
		return err
	}
	if enc {
		return c.Backend.Move(ctx, from+CryptSuffix, to+CryptSuffix)
	}
	return c.Backend.Move(ctx, from, to)
}

func (c *crypt) Delete(ctx context.Context, key string) error {
	if err := c.Backend.Delete(ctx, key+CryptSuffix); err != nil {
		return err
	}
	return c.Backend.Delete(ctx, key)
}
