package storage

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/usersaynoso/marrow/internal/netguard"
)

// webdav stores files on a WebDAV share (Nextcloud, a NAS, Apache, rclone).
type webdav struct {
	base *url.URL
	user string
	pass string
	http *http.Client

	mu    sync.Mutex
	known map[string]bool // folders already created
}

func newWebDAV(cfg map[string]any) (Backend, error) {
	raw := str(cfg, "url")
	if raw == "" {
		return nil, errors.New("an address is required")
	}
	u, err := url.Parse(strings.TrimRight(raw, "/"))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, fmt.Errorf("%q is not a valid http or https address", raw)
	}
	return &webdav{base: u, user: str(cfg, "username"), pass: str(cfg, "password"), http: netguard.Client(netguard.LAN, 0), known: map[string]bool{}}, nil
}

func (b *webdav) Kind() string { return "webdav" }

func (b *webdav) clean(key string) (string, error) {
	if strings.Trim(key, "/") == "" {
		return "", nil
	}
	k, err := CleanKey(key)
	return strings.TrimPrefix(k, "/"), err
}

func (b *webdav) url(k string) string {
	u := *b.base
	u.Path = strings.TrimRight(b.base.Path, "/") + "/" + k
	u.RawPath = ""
	return u.String()
}

func (b *webdav) do(ctx context.Context, method, k string, headers map[string]string, body io.Reader, size int64) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, b.url(k), body)
	if err != nil {
		return nil, err
	}
	if body != nil && size >= 0 {
		req.ContentLength = size
	}
	if b.user != "" || b.pass != "" {
		req.SetBasicAuth(b.user, b.pass)
	}
	for h, v := range headers {
		req.Header.Set(h, v)
	}
	res, err := b.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("could not reach the WebDAV server: %w", err)
	}
	switch {
	case res.StatusCode == http.StatusNotFound:
		res.Body.Close()
		return nil, ErrNotFound
	case res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden:
		res.Body.Close()
		return nil, errors.New("the WebDAV server refused the username or password")
	case res.StatusCode == http.StatusInsufficientStorage:
		res.Body.Close()
		return nil, errors.New("the WebDAV server is out of space")
	}
	return res, nil
}

type davResponse struct {
	Href  string `xml:"href"`
	Props []struct {
		Status string `xml:"status"`
		Prop   struct {
			Length   string `xml:"getcontentlength"`
			Modified string `xml:"getlastmodified"`
			Type     struct {
				Collection *struct{} `xml:"collection"`
			} `xml:"resourcetype"`
		} `xml:"prop"`
	} `xml:"propstat"`
}

const propfindBody = `<?xml version="1.0" encoding="utf-8"?><d:propfind xmlns:d="DAV:"><d:prop><d:getcontentlength/><d:getlastmodified/><d:resourcetype/></d:prop></d:propfind>`

func (b *webdav) propfind(ctx context.Context, k, depth string) ([]Info, error) {
	res, err := b.do(ctx, "PROPFIND", k, map[string]string{"Depth": depth, "Content-Type": "application/xml"}, strings.NewReader(propfindBody), int64(len(propfindBody)))
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusMultiStatus {
		return nil, fmt.Errorf("the WebDAV server answered HTTP %d", res.StatusCode)
	}
	var ms struct {
		Responses []davResponse `xml:"response"`
	}
	if err := xml.NewDecoder(res.Body).Decode(&ms); err != nil {
		return nil, fmt.Errorf("could not read the WebDAV listing: %w", err)
	}
	root := strings.TrimRight(b.base.Path, "/") + "/"
	out := make([]Info, 0, len(ms.Responses))
	for _, r := range ms.Responses {
		href := r.Href
		if u, err := url.Parse(href); err == nil {
			href = u.Path
		}
		key := strings.Trim(strings.TrimPrefix(href, root), "/")
		info := Info{Key: key, Name: path.Base(key)}
		for _, ps := range r.Props {
			if !strings.Contains(ps.Status, " 200") {
				continue
			}
			info.Dir = ps.Prop.Type.Collection != nil
			fmt.Sscanf(ps.Prop.Length, "%d", &info.Size)
			if t, err := http.ParseTime(ps.Prop.Modified); err == nil {
				info.ModTime = t
			}
		}
		out = append(out, info)
	}
	return out, nil
}

func (b *webdav) Stat(ctx context.Context, key string) (Info, error) {
	k, err := b.clean(key)
	if err != nil {
		return Info{}, err
	}
	list, err := b.propfind(ctx, k, "0")
	if err != nil {
		return Info{}, err
	}
	if len(list) == 0 {
		return Info{}, ErrNotFound
	}
	return list[0], nil
}

func (b *webdav) List(ctx context.Context, dir string) ([]Info, error) {
	k, err := b.clean(dir)
	if err != nil {
		return nil, err
	}
	list, err := b.propfind(ctx, k, "1")
	if err != nil {
		return nil, err
	}
	out := list[:0]
	for _, i := range list {
		// The folder itself is in its own listing.
		if i.Key == k || hidden(i.Name) {
			continue
		}
		out = append(out, i)
	}
	return out, nil
}

func (b *webdav) Open(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	k, err := b.clean(key)
	if err != nil {
		return nil, err
	}
	if length == 0 {
		return io.NopCloser(bytes.NewReader(nil)), nil
	}
	headers := map[string]string{}
	if offset > 0 || length > 0 {
		if length > 0 {
			headers["Range"] = fmt.Sprintf("bytes=%d-%d", offset, offset+length-1)
		} else {
			headers["Range"] = fmt.Sprintf("bytes=%d-", offset)
		}
	}
	res, err := b.do(ctx, http.MethodGet, k, headers, nil, 0)
	if err != nil {
		return nil, err
	}
	switch res.StatusCode {
	case http.StatusPartialContent:
		return limit(res.Body, length), nil
	case http.StatusOK:
		// The server ignored the range: skip to the offset ourselves.
		if offset > 0 {
			if _, err := io.CopyN(io.Discard, res.Body, offset); err != nil {
				res.Body.Close()
				return io.NopCloser(bytes.NewReader(nil)), nil
			}
		}
		return limit(res.Body, length), nil
	case http.StatusRequestedRangeNotSatisfiable:
		res.Body.Close()
		return io.NopCloser(bytes.NewReader(nil)), nil
	}
	res.Body.Close()
	return nil, fmt.Errorf("the WebDAV server answered HTTP %d", res.StatusCode)
}

// mkdirs creates every missing folder above k.
func (b *webdav) mkdirs(ctx context.Context, k string) error {
	dir := path.Dir(k)
	if dir == "." || dir == "/" {
		return nil
	}
	b.mu.Lock()
	done := b.known[dir]
	b.mu.Unlock()
	if done {
		return nil
	}
	cur := ""
	for _, part := range strings.Split(dir, "/") {
		cur = path.Join(cur, part)
		res, err := b.do(ctx, "MKCOL", cur+"/", nil, nil, 0)
		if err != nil {
			// A missing parent answers 409 below; 404 here means the share
			// itself is gone.
			return err
		}
		res.Body.Close()
		// 201 created; 405 already exists; some servers answer 301 or 200.
		if res.StatusCode >= 400 && res.StatusCode != http.StatusMethodNotAllowed {
			return fmt.Errorf("could not create the folder %s (HTTP %d)", cur, res.StatusCode)
		}
	}
	b.mu.Lock()
	b.known[dir] = true
	b.mu.Unlock()
	return nil
}

func (b *webdav) Put(ctx context.Context, key string, r io.Reader, size int64) error {
	k, err := b.clean(key)
	if err != nil {
		return err
	}
	if err := b.mkdirs(ctx, k); err != nil {
		return err
	}
	tmp := k + PartSuffix
	res, err := b.do(ctx, http.MethodPut, tmp, map[string]string{"Content-Type": "application/octet-stream"}, io.NopCloser(r), size)
	if err != nil {
		return err
	}
	res.Body.Close()
	if res.StatusCode >= 300 {
		_ = b.Delete(context.WithoutCancel(ctx), tmp)
		return fmt.Errorf("the WebDAV server refused the upload (HTTP %d)", res.StatusCode)
	}
	if err := b.move(ctx, tmp, k); err != nil {
		_ = b.Delete(context.WithoutCancel(ctx), tmp)
		return err
	}
	return nil
}

func (b *webdav) move(ctx context.Context, from, to string) error {
	res, err := b.do(ctx, "MOVE", from, map[string]string{"Destination": b.url(to), "Overwrite": "T"}, nil, 0)
	if err != nil {
		return err
	}
	res.Body.Close()
	if res.StatusCode >= 300 {
		return fmt.Errorf("the WebDAV server refused the move (HTTP %d)", res.StatusCode)
	}
	return nil
}

func (b *webdav) Move(ctx context.Context, from, to string) error {
	src, err := b.clean(from)
	if err != nil {
		return err
	}
	dst, err := b.clean(to)
	if err != nil {
		return err
	}
	if err := b.mkdirs(ctx, dst); err != nil {
		return err
	}
	return b.move(ctx, src, dst)
}

func (b *webdav) Delete(ctx context.Context, key string) error {
	k, err := b.clean(key)
	if err != nil {
		return err
	}
	res, err := b.do(ctx, http.MethodDelete, k, nil, nil, 0)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		return err
	}
	res.Body.Close()
	if res.StatusCode >= 300 {
		return fmt.Errorf("the WebDAV server refused the delete (HTTP %d)", res.StatusCode)
	}
	return nil
}

// RemoveEmptyDir removes dir if nothing is left in it.
func (b *webdav) RemoveEmptyDir(ctx context.Context, dir string) error {
	k, err := b.clean(dir)
	if err != nil || k == "" {
		return err
	}
	if list, err := b.List(ctx, k); err != nil || len(list) > 0 {
		return nil
	}
	b.mu.Lock()
	delete(b.known, k)
	b.mu.Unlock()
	return b.Delete(ctx, k+"/")
}

func (b *webdav) Test(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	if _, err := b.propfind(ctx, "", "0"); err != nil {
		if errors.Is(err, ErrNotFound) {
			return errors.New("that folder does not exist on the WebDAV server")
		}
		return err
	}
	const probe = ".marrow-write-test"
	if err := b.Put(ctx, probe, strings.NewReader("marrow"), 6); err != nil {
		return fmt.Errorf("the share can be read but not written to: %w", err)
	}
	return b.Delete(ctx, probe)
}
