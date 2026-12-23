package storage

import (
	"context"
	"errors"
	"fmt"
	"github.com/usersaynoso/marrow/internal/netguard"
	"io"
	"io/fs"
	"net"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// sftpBackend stores files on an SSH server. The server's host key is pinned:
// Marrow records it the first time the backend is saved and refuses to
// connect if it ever changes.
type sftpBackend struct {
	addr    string
	user    string
	auth    []ssh.AuthMethod
	hostKey string // SHA256 fingerprint
	base    string

	mu     sync.Mutex
	conn   *ssh.Client
	client *sftp.Client
}

func sftpAddr(cfg map[string]any) (string, error) {
	host := str(cfg, "host")
	if host == "" {
		return "", errors.New("a host is required")
	}
	return net.JoinHostPort(host, strconv.Itoa(integer(cfg, "port", 22))), nil
}

func sftpAuth(cfg map[string]any) ([]ssh.AuthMethod, error) {
	var auth []ssh.AuthMethod
	if key := str(cfg, "private_key"); key != "" {
		var signer ssh.Signer
		var err error
		if pass := str(cfg, "passphrase"); pass != "" {
			signer, err = ssh.ParsePrivateKeyWithPassphrase([]byte(key+"\n"), []byte(pass))
		} else {
			signer, err = ssh.ParsePrivateKey([]byte(key + "\n"))
		}
		if err != nil {
			return nil, fmt.Errorf("the private key could not be read: %w", err)
		}
		auth = append(auth, ssh.PublicKeys(signer))
	}
	if pw := str(cfg, "password"); pw != "" {
		auth = append(auth, ssh.Password(pw))
	}
	if len(auth) == 0 {
		return nil, errors.New("a password or a private key is required")
	}
	return auth, nil
}

func newSFTP(cfg map[string]any) (Backend, error) {
	addr, err := sftpAddr(cfg)
	if err != nil {
		return nil, err
	}
	auth, err := sftpAuth(cfg)
	if err != nil {
		return nil, err
	}
	user := str(cfg, "username")
	if user == "" {
		return nil, errors.New("a username is required")
	}
	return &sftpBackend{addr: addr, user: user, auth: auth, hostKey: str(cfg, "host_key"), base: strings.TrimRight(str(cfg, "base_path"), "/")}, nil
}

// SFTPHostKey connects far enough to read the server's host key fingerprint.
// It is used once, when a backend is first saved, to pin the key.
func SFTPHostKey(ctx context.Context, cfg map[string]any) (string, error) {
	addr, err := sftpAddr(cfg)
	if err != nil {
		return "", err
	}
	var seen string
	conf := &ssh.ClientConfig{
		User:    firstOf(str(cfg, "username"), "marrow"),
		Timeout: 15 * time.Second,
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			seen = ssh.FingerprintSHA256(key)
			return errors.New("host key read")
		},
	}
	d := netguard.Dialer(netguard.LAN, 15*time.Second)
	raw, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return "", fmt.Errorf("could not reach %s: %w", addr, err)
	}
	defer raw.Close()
	_, _, _, _ = ssh.NewClientConn(raw, addr, conf)
	if seen == "" {
		return "", fmt.Errorf("%s did not answer as an SSH server", addr)
	}
	return seen, nil
}

func (b *sftpBackend) Kind() string { return "sftp" }

func (b *sftpBackend) dial(ctx context.Context) (*sftp.Client, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.client != nil {
		if _, err := b.client.Getwd(); err == nil {
			return b.client, nil
		}
		b.closeLocked()
	}
	if b.hostKey == "" {
		return nil, errors.New("this server's host key has not been recorded yet - save the storage settings again")
	}
	conf := &ssh.ClientConfig{
		User:    b.user,
		Auth:    b.auth,
		Timeout: 20 * time.Second,
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			if got := ssh.FingerprintSHA256(key); got != b.hostKey {
				return fmt.Errorf("the server's host key has changed (now %s). If you expected this, clear the saved host key in the storage settings", got)
			}
			return nil
		},
	}
	d := netguard.Dialer(netguard.LAN, 20*time.Second)
	raw, err := d.DialContext(ctx, "tcp", b.addr)
	if err != nil {
		return nil, fmt.Errorf("could not reach %s: %w", b.addr, err)
	}
	cc, chans, reqs, err := ssh.NewClientConn(raw, b.addr, conf)
	if err != nil {
		raw.Close()
		if strings.Contains(err.Error(), "unable to authenticate") {
			return nil, errors.New("the server refused the username, password or key")
		}
		return nil, err
	}
	conn := ssh.NewClient(cc, chans, reqs)
	client, err := sftp.NewClient(conn)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("the server does not offer SFTP: %w", err)
	}
	b.conn, b.client = conn, client
	return client, nil
}

func (b *sftpBackend) closeLocked() {
	if b.client != nil {
		b.client.Close()
	}
	if b.conn != nil {
		b.conn.Close()
	}
	b.client, b.conn = nil, nil
}

func (b *sftpBackend) path(key string) (string, error) {
	k, err := CleanKey(key)
	if err != nil {
		return "", err
	}
	if b.base != "" {
		return b.base + "/" + strings.TrimPrefix(k, "/"), nil
	}
	return k, nil
}

func (b *sftpBackend) userKey(p string) string {
	if b.base != "" {
		return strings.TrimPrefix(strings.TrimPrefix(p, b.base), "/")
	}
	return p
}

func (b *sftpBackend) Stat(ctx context.Context, key string) (Info, error) {
	p, err := b.path(key)
	if err != nil {
		return Info{}, err
	}
	c, err := b.dial(ctx)
	if err != nil {
		return Info{}, err
	}
	st, err := c.Stat(p)
	if err != nil {
		return Info{}, sftpNotFound(err)
	}
	return Info{Key: b.userKey(p), Name: st.Name(), Size: st.Size(), ModTime: st.ModTime(), Dir: st.IsDir()}, nil
}

func sftpNotFound(err error) error {
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, os.ErrNotExist) {
		return ErrNotFound
	}
	return err
}

func (b *sftpBackend) List(ctx context.Context, dir string) ([]Info, error) {
	p := b.base
	if strings.Trim(dir, "/") != "" || b.base == "" {
		var err error
		if p, err = b.path(firstOf(dir, "/")); err != nil {
			return nil, err
		}
	}
	c, err := b.dial(ctx)
	if err != nil {
		return nil, err
	}
	entries, err := c.ReadDir(p)
	if err != nil {
		return nil, sftpNotFound(err)
	}
	out := make([]Info, 0, len(entries))
	for _, e := range entries {
		if hidden(e.Name()) {
			continue
		}
		out = append(out, Info{Key: b.userKey(path.Join(p, e.Name())), Name: e.Name(), Size: e.Size(), ModTime: e.ModTime(), Dir: e.IsDir()})
	}
	return out, nil
}

func (b *sftpBackend) Open(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	p, err := b.path(key)
	if err != nil {
		return nil, err
	}
	c, err := b.dial(ctx)
	if err != nil {
		return nil, err
	}
	f, err := c.Open(p)
	if err != nil {
		return nil, sftpNotFound(err)
	}
	if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			f.Close()
			return nil, err
		}
	}
	return limit(f, length), nil
}

func (b *sftpBackend) Put(ctx context.Context, key string, r io.Reader, _ int64) error {
	p, err := b.path(key)
	if err != nil {
		return err
	}
	c, err := b.dial(ctx)
	if err != nil {
		return err
	}
	if err := c.MkdirAll(path.Dir(p)); err != nil {
		return fmt.Errorf("could not create the folder: %w", err)
	}
	tmp := p + PartSuffix
	f, err := c.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC)
	if err != nil {
		return err
	}
	_, err = f.ReadFrom(&ctxReader{ctx: ctx, r: r})
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = b.rename(c, tmp, p)
	}
	if err != nil {
		_ = c.Remove(tmp)
	}
	return err
}

// rename replaces the destination atomically where the server allows it.
func (b *sftpBackend) rename(c *sftp.Client, from, to string) error {
	if err := c.PosixRename(from, to); err == nil {
		return nil
	}
	_ = c.Remove(to)
	return c.Rename(from, to)
}

func (b *sftpBackend) Move(ctx context.Context, from, to string) error {
	src, err := b.path(from)
	if err != nil {
		return err
	}
	dst, err := b.path(to)
	if err != nil {
		return err
	}
	c, err := b.dial(ctx)
	if err != nil {
		return err
	}
	if _, err := c.Stat(src); err != nil {
		return sftpNotFound(err)
	}
	if err := c.MkdirAll(path.Dir(dst)); err != nil {
		return err
	}
	return b.rename(c, src, dst)
}

func (b *sftpBackend) Delete(ctx context.Context, key string) error {
	p, err := b.path(key)
	if err != nil {
		return err
	}
	c, err := b.dial(ctx)
	if err != nil {
		return err
	}
	if err := c.Remove(p); err != nil && sftpNotFound(err) != ErrNotFound {
		return err
	}
	return nil
}

// RemoveEmptyDir removes dir if nothing is left in it.
func (b *sftpBackend) RemoveEmptyDir(ctx context.Context, dir string) error {
	p, err := b.path(dir)
	if err != nil {
		return err
	}
	c, err := b.dial(ctx)
	if err != nil {
		return err
	}
	if entries, err := c.ReadDir(p); err != nil || len(entries) > 0 {
		return nil
	}
	return c.RemoveDirectory(p)
}

// Free reports free space where the server supports the statvfs extension.
func (b *sftpBackend) Free(ctx context.Context) (free, total int64, err error) {
	c, err := b.dial(ctx)
	if err != nil {
		return 0, 0, err
	}
	st, err := c.StatVFS(firstOf(b.base, "."))
	if err != nil {
		return 0, 0, err
	}
	return int64(st.FreeSpace()), int64(st.TotalSpace()), nil
}

func (b *sftpBackend) Test(ctx context.Context) error {
	c, err := b.dial(ctx)
	if err != nil {
		return err
	}
	dir := firstOf(b.base, ".")
	if st, err := c.Stat(dir); err != nil || !st.IsDir() {
		return fmt.Errorf("the folder %s does not exist on the server", dir)
	}
	probe := path.Join(dir, ".marrow-write-test")
	f, err := c.Create(probe)
	if err != nil {
		return fmt.Errorf("Marrow can sign in but cannot write to %s", dir)
	}
	f.Close()
	return c.Remove(probe)
}
