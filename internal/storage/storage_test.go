package storage

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	xwebdav "golang.org/x/net/webdav"
)

func randomBytes(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

func readAll(t *testing.T, b Backend, key string, off, length int64) []byte {
	t.Helper()
	rc, err := b.Open(context.Background(), key, off, length)
	if err != nil {
		t.Fatalf("open %s at %d+%d: %v", key, off, length, err)
	}
	defer rc.Close()
	data, err := io.ReadAll(rc)
	if err != nil {
		t.Fatalf("read %s at %d+%d: %v", key, off, length, err)
	}
	return data
}

type failingReader struct {
	data []byte
	sent int
}

func (f *failingReader) Read(p []byte) (int, error) {
	if f.sent >= len(f.data) {
		return 0, errors.New("the source went away")
	}
	n := copy(p, f.data[f.sent:])
	f.sent += n
	return n, nil
}

// contract is the behaviour every backend must share. It is CI gate 6.
func contract(t *testing.T, b Backend, root string) {
	t.Helper()
	ctx := context.Background()
	if err := b.Test(ctx); err != nil {
		t.Fatalf("test: %v", err)
	}
	data := randomBytes(200<<10 + 123)
	key := Join(root, "a/b/file.bin")
	if err := b.Put(ctx, key, bytes.NewReader(data), int64(len(data))); err != nil {
		t.Fatalf("put: %v", err)
	}
	info, err := b.Stat(ctx, key)
	if err != nil || info.Size != int64(len(data)) || info.Dir || info.Name != "file.bin" {
		t.Fatalf("stat: %+v %v", info, err)
	}
	if got := readAll(t, b, key, 0, -1); !bytes.Equal(got, data) {
		t.Fatalf("full read differs (%d bytes)", len(got))
	}
	if got := readAll(t, b, key, 1000, 5000); !bytes.Equal(got, data[1000:6000]) {
		t.Errorf("range read differs (%d bytes)", len(got))
	}
	if got := readAll(t, b, key, 70000, -1); !bytes.Equal(got, data[70000:]) {
		t.Errorf("read to end differs (%d bytes)", len(got))
	}
	if got := readAll(t, b, key, int64(len(data))-10, 500); !bytes.Equal(got, data[len(data)-10:]) {
		t.Errorf("read past the end returned %d bytes", len(got))
	}
	if got := readAll(t, b, key, int64(len(data))+5, -1); len(got) != 0 {
		t.Errorf("read beyond the end returned %d bytes", len(got))
	}

	// Seekable access, as the player uses it.
	f, err := OpenFile(ctx, b, key)
	if err != nil {
		t.Fatalf("open file: %v", err)
	}
	if _, err := f.Seek(-1000, io.SeekEnd); err != nil {
		t.Fatal(err)
	}
	tail, _ := io.ReadAll(f)
	if !bytes.Equal(tail, data[len(data)-1000:]) {
		t.Errorf("seek from end read %d bytes", len(tail))
	}
	_, _ = f.Seek(100, io.SeekStart)
	buf := make([]byte, 50)
	_, _ = io.ReadFull(f, buf)
	_, _ = f.Seek(1000, io.SeekCurrent) // a short hop forward
	buf2 := make([]byte, 50)
	if _, err := io.ReadFull(f, buf2); err != nil || !bytes.Equal(buf, data[100:150]) || !bytes.Equal(buf2, data[1150:1200]) {
		t.Errorf("seek and read: %v", err)
	}
	at := make([]byte, 64)
	if n, err := f.ReadAt(at, 4096); err != nil || n != 64 || !bytes.Equal(at, data[4096:4160]) {
		t.Errorf("read at: %d %v", n, err)
	}
	f.Close()

	// Listing shows one level, with folders marked.
	list, err := b.List(ctx, Join(root, "a/b"))
	if err != nil || len(list) != 1 || list[0].Name != "file.bin" || list[0].Size != int64(len(data)) || list[0].Key != strings.TrimPrefix(key, "/") && list[0].Key != key {
		t.Fatalf("list: %+v %v", list, err)
	}
	list, err = b.List(ctx, Join(root, "a"))
	if err != nil || len(list) != 1 || !list[0].Dir || list[0].Name != "b" {
		t.Fatalf("list parent: %+v %v", list, err)
	}
	if dir, err := b.Stat(ctx, Join(root, "a/b")); err != nil || !dir.Dir {
		t.Errorf("stat folder: %+v %v", dir, err)
	}

	// A failed upload leaves nothing behind.
	broken := Join(root, "a/b/broken.bin")
	if err := b.Put(ctx, broken, &failingReader{data: data[:100<<10]}, -1); err == nil {
		t.Error("a failed upload reported success")
	}
	if _, err := b.Stat(ctx, broken); !errors.Is(err, ErrNotFound) {
		t.Errorf("a failed upload left a file: %v", err)
	}
	if list, _ := b.List(ctx, Join(root, "a/b")); len(list) != 1 {
		t.Errorf("a failed upload shows in the listing: %+v", list)
	}

	// Replacing a file is allowed.
	if err := b.Put(ctx, key, bytes.NewReader(data[:1000]), 1000); err != nil {
		t.Fatalf("overwrite: %v", err)
	}
	if got := readAll(t, b, key, 0, -1); !bytes.Equal(got, data[:1000]) {
		t.Errorf("overwrite left %d bytes", len(got))
	}

	// Awkward names survive the round trip.
	odd := Join(root, "Films/Amélie (2001)/Amélie (2001) [1080p] & more + 100%.mkv")
	if err := b.Put(ctx, odd, strings.NewReader("hello"), 5); err != nil {
		t.Fatalf("put odd name: %v", err)
	}
	if got := readAll(t, b, odd, 1, 3); string(got) != "ell" {
		t.Errorf("odd name read %q", got)
	}
	list, err = b.List(ctx, Join(root, "Films/Amélie (2001)"))
	if err != nil || len(list) != 1 || list[0].Name != "Amélie (2001) [1080p] & more + 100%.mkv" {
		t.Errorf("odd name listing: %+v %v", list, err)
	}

	// Move, then delete.
	moved := Join(root, "c/d/moved.bin")
	if err := b.Move(ctx, odd, moved); err != nil {
		t.Fatalf("move: %v", err)
	}
	if _, err := b.Stat(ctx, odd); !errors.Is(err, ErrNotFound) {
		t.Errorf("the source survived a move: %v", err)
	}
	if got := readAll(t, b, moved, 0, -1); string(got) != "hello" {
		t.Errorf("moved file reads %q", got)
	}
	if err := b.Move(ctx, Join(root, "nope.bin"), Join(root, "x.bin")); err == nil {
		t.Error("moving a missing file reported success")
	}
	for _, k := range []string{moved, key} {
		if err := b.Delete(ctx, k); err != nil {
			t.Fatalf("delete: %v", err)
		}
		if err := b.Delete(ctx, k); err != nil {
			t.Errorf("deleting twice: %v", err)
		}
		if _, err := b.Stat(ctx, k); !errors.Is(err, ErrNotFound) {
			t.Errorf("stat after delete: %v", err)
		}
		if _, err := b.Open(ctx, k, 0, -1); !errors.Is(err, ErrNotFound) {
			t.Errorf("open after delete: %v", err)
		}
	}
	if _, err := b.Stat(ctx, Join(root, "../outside")); err == nil {
		t.Error("a path that climbs out of the root was accepted")
	}
	if rm, ok := b.(Remover); ok {
		if err := rm.RemoveEmptyDir(ctx, Join(root, "c/d")); err != nil {
			t.Errorf("remove empty folder: %v", err)
		}
		if _, err := b.Stat(ctx, Join(root, "c/d")); !errors.Is(err, ErrNotFound) {
			t.Errorf("the empty folder is still there: %v", err)
		}
	}
}

func TestLocalContract(t *testing.T) {
	b, _ := New("local", nil)
	contract(t, b, filepath.ToSlash(t.TempDir()))
	if _, err := b.Stat(context.Background(), "relative/path"); err == nil {
		t.Error("a relative local path was accepted")
	}
}

func TestLinkOrCopyAndMove(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "dl", "film.mkv")
	_ = os.MkdirAll(filepath.Dir(src), 0o755)
	_ = os.WriteFile(src, []byte("film"), 0o644)
	dst := filepath.Join(dir, "lib", "Film (2020)", "Film (2020).mkv")
	linked, err := LinkOrCopy(context.Background(), src, dst)
	if err != nil || !linked {
		t.Fatalf("link: %v %v", linked, err)
	}
	if !SameFile(src, dst) {
		t.Error("the library file is not a hardlink of the download")
	}
	if _, err := os.Stat(dst + PartSuffix); err == nil {
		t.Error("the staging name was left behind")
	}
	moved := filepath.Join(dir, "lib2", "x.mkv")
	if err := MoveLocal(src, moved); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(src); err == nil {
		t.Error("the source survived a move")
	}
	if !Within(moved, dir) || Within("/etc/passwd", dir) || Within(filepath.Join(dir, "..", "x"), dir) {
		t.Error("Within is wrong")
	}
	if err := TestDir(dir); err != nil {
		t.Error(err)
	}
	if err := TestDir(filepath.Join(dir, "missing")); err == nil {
		t.Error("a missing folder passed the test")
	}
}

// ------------------------------------------------------------------- S3

// The worked example from the AWS Signature Version 4 documentation.
func TestSignV4Vector(t *testing.T) {
	req, _ := http.NewRequest("GET", "https://iam.amazonaws.com/?Action=ListUsers&Version=2010-05-08", nil)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")
	signV4(req, "AKIDEXAMPLE", "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY", "us-east-1", "iam", emptyBodyHash, time.Date(2015, 8, 30, 12, 36, 0, 0, time.UTC))
	want := "AWS4-HMAC-SHA256 Credential=AKIDEXAMPLE/20150830/us-east-1/iam/aws4_request, SignedHeaders=content-type;host;x-amz-date, Signature=5d672d79c15b13162d9279b0855cfba6789a8edb4c82c400e06b5924a6f2b5d7"
	if got := req.Header.Get("Authorization"); got != want {
		t.Errorf("signature\n got %s\nwant %s", got, want)
	}
}

// fakeS3 is a small in-memory S3 for one bucket, path-style. It checks every
// request's signature and body hash the way a real service would.
type fakeS3 struct {
	t       *testing.T
	mu      sync.Mutex
	objects map[string][]byte
	uploads map[string]map[int][]byte
	seq     int
	aborted int
	maxPut  int  // largest single PUT body seen
	quiet   bool // a bad signature is expected
}

func (f *fakeS3) fail(w http.ResponseWriter, status int, code string) {
	w.WriteHeader(status)
	fmt.Fprintf(w, `<Error><Code>%s</Code><Message>%s</Message></Error>`, code, code)
}

func (f *fakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	// Verify the signature by signing the request as received.
	auth := r.Header.Get("Authorization")
	i := strings.Index(auth, "SignedHeaders=")
	j := strings.Index(auth, ", Signature=")
	if i < 0 || j < 0 {
		f.fail(w, 403, "AccessDenied")
		return
	}
	check, _ := http.NewRequest(r.Method, "http://"+r.Host+r.URL.RequestURI(), nil)
	for _, h := range strings.Split(auth[i+len("SignedHeaders="):j], ";") {
		if h != "host" {
			check.Header.Set(h, r.Header.Get(h))
		}
	}
	when, _ := time.Parse("20060102T150405Z", r.Header.Get("X-Amz-Date"))
	hash := r.Header.Get("X-Amz-Content-Sha256")
	signV4(check, "AKID", "SECRET", "auto", "s3", hash, when)
	if check.Header.Get("Authorization") != auth {
		if !f.quiet {
			f.t.Errorf("bad signature on %s %s", r.Method, r.URL.RequestURI())
		}
		f.fail(w, 403, "SignatureDoesNotMatch")
		return
	}
	if hash != unsignedBody && hash != hexSHA256(body) {
		f.t.Errorf("body hash mismatch on %s %s", r.Method, r.URL.Path)
		f.fail(w, 400, "XAmzContentSHA256Mismatch")
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/media") {
		f.fail(w, 404, "NoSuchBucket")
		return
	}
	key := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/media"), "/")
	q := r.URL.Query()
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case r.Method == "GET" && key == "":
		prefix := q.Get("prefix")
		seen := map[string]bool{}
		var keys []string
		for k := range f.objects {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var sb strings.Builder
		sb.WriteString(`<ListBucketResult>`)
		start, _ := strconv.Atoi(q.Get("continuation-token"))
		n := 0
		truncated := false
		for idx, k := range keys {
			if idx < start || !strings.HasPrefix(k, prefix) {
				continue
			}
			// Pages of two exercise continuation.
			if n == 2 {
				truncated = true
				fmt.Fprintf(&sb, `<IsTruncated>true</IsTruncated><NextContinuationToken>%d</NextContinuationToken>`, idx)
				break
			}
			rest := strings.TrimPrefix(k, prefix)
			if slash := strings.Index(rest, "/"); slash >= 0 {
				cp := prefix + rest[:slash+1]
				if !seen[cp] {
					seen[cp] = true
					sb.WriteString(`<CommonPrefixes><Prefix>`)
					_ = xml.EscapeText(&sb, []byte(cp))
					sb.WriteString(`</Prefix></CommonPrefixes>`)
					n++
				}
				continue
			}
			sb.WriteString(`<Contents><Key>`)
			_ = xml.EscapeText(&sb, []byte(k))
			fmt.Fprintf(&sb, `</Key><Size>%d</Size><LastModified>2026-01-02T03:04:05.000Z</LastModified></Contents>`, len(f.objects[k]))
			n++
		}
		if !truncated {
			sb.WriteString(`<IsTruncated>false</IsTruncated>`)
		}
		sb.WriteString(`</ListBucketResult>`)
		_, _ = io.WriteString(w, sb.String())
	case r.Method == "POST" && q.Has("uploads"):
		f.seq++
		id := fmt.Sprintf("up%d", f.seq)
		f.uploads[id] = map[int][]byte{}
		fmt.Fprintf(w, `<InitiateMultipartUploadResult><UploadId>%s</UploadId></InitiateMultipartUploadResult>`, id)
	case r.Method == "PUT" && q.Get("uploadId") != "":
		up, ok := f.uploads[q.Get("uploadId")]
		if !ok {
			f.fail(w, 404, "NoSuchUpload")
			return
		}
		num, _ := strconv.Atoi(q.Get("partNumber"))
		if src := r.Header.Get("X-Amz-Copy-Source"); src != "" {
			from := f.objects[strings.TrimPrefix(decode(src), "/media/")]
			var a, b int
			fmt.Sscanf(r.Header.Get("X-Amz-Copy-Source-Range"), "bytes=%d-%d", &a, &b)
			up[num] = append([]byte(nil), from[a:b+1]...)
			fmt.Fprintf(w, `<CopyPartResult><ETag>"p%d"</ETag></CopyPartResult>`, num)
			return
		}
		up[num] = body
		w.Header().Set("ETag", fmt.Sprintf(`"p%d"`, num))
	case r.Method == "POST" && q.Get("uploadId") != "":
		up, ok := f.uploads[q.Get("uploadId")]
		if !ok {
			f.fail(w, 404, "NoSuchUpload")
			return
		}
		var req struct {
			Parts []s3Part `xml:"Part"`
		}
		_ = xml.Unmarshal(body, &req)
		var whole []byte
		for i, p := range req.Parts {
			if p.PartNumber != i+1 || p.ETag != fmt.Sprintf(`"p%d"`, p.PartNumber) {
				// A 200 with an error body, as the real service can send.
				_, _ = io.WriteString(w, `<Error><Code>InvalidPart</Code><Message>bad part</Message></Error>`)
				return
			}
			whole = append(whole, up[p.PartNumber]...)
		}
		f.objects[key] = whole
		delete(f.uploads, q.Get("uploadId"))
		_, _ = io.WriteString(w, `<CompleteMultipartUploadResult></CompleteMultipartUploadResult>`)
	case r.Method == "DELETE" && q.Get("uploadId") != "":
		delete(f.uploads, q.Get("uploadId"))
		f.aborted++
		w.WriteHeader(204)
	case r.Method == "PUT":
		if src := r.Header.Get("X-Amz-Copy-Source"); src != "" {
			from, ok := f.objects[strings.TrimPrefix(decode(src), "/media/")]
			if !ok {
				f.fail(w, 404, "NoSuchKey")
				return
			}
			f.objects[key] = append([]byte(nil), from...)
			_, _ = io.WriteString(w, `<CopyObjectResult></CopyObjectResult>`)
			return
		}
		f.maxPut = max(f.maxPut, len(body))
		f.objects[key] = body
	case r.Method == "HEAD" || r.Method == "GET":
		obj, ok := f.objects[key]
		if !ok {
			f.fail(w, 404, "NoSuchKey")
			return
		}
		w.Header().Set("Last-Modified", "Fri, 02 Jan 2026 03:04:05 GMT")
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(obj))
	case r.Method == "DELETE":
		delete(f.objects, key)
		w.WriteHeader(204)
	default:
		f.fail(w, 400, "BadRequest")
	}
}

func decode(s string) string {
	u, err := http.NewRequest("GET", "http://x"+s, nil)
	if err != nil {
		return s
	}
	return u.URL.Path
}

func newFakeS3(t *testing.T, extra map[string]any) (*s3, *fakeS3) {
	t.Helper()
	fake := &fakeS3{t: t, objects: map[string][]byte{}, uploads: map[string]map[int][]byte{}}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	cfg := map[string]any{"endpoint": srv.URL, "region": "auto", "bucket": "media", "access_key_id": "AKID", "secret_access_key": "SECRET"}
	for k, v := range extra {
		cfg[k] = v
	}
	b, err := New("s3", cfg)
	if err != nil {
		t.Fatal(err)
	}
	return b.(*s3), fake
}

func TestS3Contract(t *testing.T) {
	b, fake := newFakeS3(t, nil)
	b.partSize = 64 << 10 // forces multipart for the 200 KiB file
	contract(t, b, "lib")
	if fake.maxPut > 64<<10 {
		t.Errorf("a single request carried %d bytes: the upload was not split into parts", fake.maxPut)
	}
	if fake.aborted == 0 {
		t.Error("the failed upload was never aborted")
	}
	if len(fake.uploads) != 0 {
		t.Errorf("%d multipart uploads were left open", len(fake.uploads))
	}
	for k := range fake.objects {
		t.Errorf("left behind: %s", k)
	}
}

func TestS3PrefixAndErrors(t *testing.T) {
	b, fake := newFakeS3(t, map[string]any{"prefix": "marrow/data"})
	ctx := context.Background()
	if err := b.Put(ctx, "Films/x.mkv", strings.NewReader("abc"), 3); err != nil {
		t.Fatal(err)
	}
	if _, ok := fake.objects["marrow/data/Films/x.mkv"]; !ok {
		t.Errorf("the prefix was not applied: %v", fake.objects)
	}
	list, err := b.List(ctx, "")
	if err != nil || len(list) != 1 || list[0].Key != "Films" || !list[0].Dir {
		t.Errorf("root listing: %+v %v", list, err)
	}
	// Six objects come back across pages of two.
	for i := range 6 {
		_ = b.Put(ctx, fmt.Sprintf("many/%d.bin", i), strings.NewReader("x"), 1)
	}
	if list, err := b.List(ctx, "many"); err != nil || len(list) != 6 {
		t.Errorf("paged listing returned %d: %v", len(list), err)
	}

	bad, badFake := newFakeS3(t, map[string]any{"secret_access_key": "WRONG"})
	badFake.quiet = true
	err = bad.Test(ctx)
	if err == nil || !strings.Contains(err.Error(), "refused the access key") {
		t.Errorf("wrong secret: %v", err)
	}
	missing, _ := newFakeS3(t, map[string]any{"bucket": "nope"})
	if err := missing.Test(ctx); err == nil || !strings.Contains(err.Error(), "bucket does not exist") {
		t.Errorf("missing bucket: %v", err)
	}
	if _, err := New("s3", map[string]any{"bucket": "b"}); err == nil {
		t.Error("an S3 backend with no keys was accepted")
	}
}

func TestS3LargeMoveUsesPartCopy(t *testing.T) {
	b, fake := newFakeS3(t, nil)
	data := randomBytes(3000)
	fake.objects["big.bin"] = data
	// Exercise the multipart copy path directly, with a small range size.
	ctx := context.Background()
	id, err := b.startUpload(ctx, "copy.bin")
	if err != nil {
		t.Fatal(err)
	}
	var parts []s3Part
	for off, num := 0, 1; off < len(data); off, num = off+1024, num+1 {
		end := min(off+1024, len(data)) - 1
		res, err := b.do(ctx, "PUT", "copy.bin", map[string][]string{"partNumber": {strconv.Itoa(num)}, "uploadId": {id}},
			map[string]string{"X-Amz-Copy-Source": b.copySource("big.bin"), "X-Amz-Copy-Source-Range": fmt.Sprintf("bytes=%d-%d", off, end)}, nil, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		var out struct {
			ETag string `xml:"ETag"`
		}
		_ = xml.NewDecoder(res.Body).Decode(&out)
		res.Body.Close()
		parts = append(parts, s3Part{PartNumber: num, ETag: out.ETag})
	}
	if err := b.finishUpload(ctx, "copy.bin", id, parts); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(fake.objects["copy.bin"], data) {
		t.Error("the part copy does not match the source")
	}
	// A completion the service rejects inside a 200 is still an error.
	id, _ = b.startUpload(ctx, "bad.bin")
	if err := b.finishUpload(ctx, "bad.bin", id, []s3Part{{PartNumber: 2, ETag: `"p2"`}}); err == nil {
		t.Error("an error inside a 200 response was taken as success")
	}
}

// --------------------------------------------------------------- WebDAV

func newDAV(t *testing.T) (Backend, string) {
	t.Helper()
	dir := t.TempDir()
	h := &xwebdav.Handler{Prefix: "/dav", FileSystem: xwebdav.Dir(dir), LockSystem: xwebdav.NewMemLS()}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); !ok || u != "marrow" || p != "pw" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	b, err := New("webdav", map[string]any{"url": srv.URL + "/dav/", "username": "marrow", "password": "pw"})
	if err != nil {
		t.Fatal(err)
	}
	return b, srv.URL
}

func TestWebDAVContract(t *testing.T) {
	b, url := newDAV(t)
	contract(t, b, "lib")
	bad, _ := New("webdav", map[string]any{"url": url + "/dav", "username": "marrow", "password": "wrong"})
	if err := bad.Test(context.Background()); err == nil || !strings.Contains(err.Error(), "refused the username or password") {
		t.Errorf("wrong password: %v", err)
	}
	if _, err := New("webdav", map[string]any{"url": "ftp://x"}); err == nil {
		t.Error("a non-http address was accepted")
	}
}

// ----------------------------------------------------------------- SFTP

func startSFTP(t *testing.T) (addr, fingerprint string) {
	t.Helper()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	conf := &ssh.ServerConfig{PasswordCallback: func(c ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
		if c.User() == "marrow" && string(pw) == "pw" {
			return nil, nil
		}
		return nil, errors.New("denied")
	}}
	conf.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			raw, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				conn, chans, reqs, err := ssh.NewServerConn(raw, conf)
				if err != nil {
					raw.Close()
					return
				}
				defer conn.Close()
				go ssh.DiscardRequests(reqs)
				for nc := range chans {
					if nc.ChannelType() != "session" {
						_ = nc.Reject(ssh.UnknownChannelType, "sessions only")
						continue
					}
					ch, creqs, err := nc.Accept()
					if err != nil {
						continue
					}
					go func() {
						for req := range creqs {
							_ = req.Reply(req.Type == "subsystem" && len(req.Payload) > 4 && string(req.Payload[4:]) == "sftp", nil)
						}
					}()
					go func() {
						srv, err := sftp.NewServer(ch)
						if err != nil {
							return
						}
						_ = srv.Serve()
						srv.Close()
					}()
				}
			}()
		}
	}()
	return ln.Addr().String(), ssh.FingerprintSHA256(signer.PublicKey())
}

func TestSFTPContract(t *testing.T) {
	addr, fingerprint := startSFTP(t)
	host, port, _ := net.SplitHostPort(addr)
	cfg := map[string]any{"host": host, "port": port, "username": "marrow", "password": "pw", "base_path": filepath.ToSlash(t.TempDir())}
	ctx := context.Background()

	got, err := SFTPHostKey(ctx, cfg)
	if err != nil || got != fingerprint {
		t.Fatalf("host key: %q %v, want %q", got, err, fingerprint)
	}
	unpinned, _ := New("sftp", cfg)
	if err := unpinned.Test(ctx); err == nil || !strings.Contains(err.Error(), "host key has not been recorded") {
		t.Errorf("an unpinned server was trusted: %v", err)
	}
	cfg["host_key"] = "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	changed, _ := New("sftp", cfg)
	if err := changed.Test(ctx); err == nil || !strings.Contains(err.Error(), "host key has changed") {
		t.Errorf("a changed host key was trusted: %v", err)
	}
	cfg["host_key"] = fingerprint
	b, err := New("sftp", cfg)
	if err != nil {
		t.Fatal(err)
	}
	contract(t, b, "lib")
	if sp, ok := b.(Spacer); ok {
		if free, total, err := sp.Free(ctx); err != nil || total <= 0 || free < 0 {
			t.Logf("free space not reported by the test server: %d %d %v", free, total, err)
		}
	}
	cfg["password"] = "wrong"
	bad, _ := New("sftp", cfg)
	if err := bad.Test(ctx); err == nil || !strings.Contains(err.Error(), "refused the username") {
		t.Errorf("wrong password: %v", err)
	}
}

// ----------------------------------------------------------- encryption

func TestEncryptedContract(t *testing.T) {
	inner, fake := newFakeS3(t, nil)
	inner.partSize = 64 << 10
	b, err := Encrypted(inner, bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	contract(t, b, "lib")
	if !IsEncrypted(b) || IsEncrypted(inner) {
		t.Error("IsEncrypted is wrong")
	}
	ctx := context.Background()
	plain := []byte(strings.Repeat("the same line over and over\n", 4000))
	if err := b.Put(ctx, "secret/film.mkv", bytes.NewReader(plain), int64(len(plain))); err != nil {
		t.Fatal(err)
	}
	stored, ok := fake.objects["secret/film.mkv.mrw"]
	if !ok {
		t.Fatalf("no encrypted object stored: have %d objects", len(fake.objects))
	}
	if bytes.Contains(stored, []byte("the same line")) {
		t.Error("the stored object contains plaintext")
	}
	if int64(len(stored)) != cipherSize(int64(len(plain))) {
		t.Errorf("stored size %d, expected %d", len(stored), cipherSize(int64(len(plain))))
	}

	// Damage and truncation are both detected.
	stored[len(stored)/2] ^= 1
	if rc, err := b.Open(ctx, "secret/film.mkv", 0, -1); err == nil {
		if _, err := io.ReadAll(rc); !errors.Is(err, ErrCorrupt) {
			t.Errorf("a damaged file read without complaint: %v", err)
		}
		rc.Close()
	}
	stored[len(stored)/2] ^= 1
	fake.objects["secret/film.mkv.mrw"] = stored[:cryptHeader+cryptChunk+cryptTag]
	if rc, err := b.Open(ctx, "secret/film.mkv", 0, -1); err == nil {
		if _, err := io.ReadAll(rc); err == nil {
			t.Error("a truncated file read without complaint")
		}
		rc.Close()
	}

	// A different key cannot read it.
	fake.objects["secret/film.mkv.mrw"] = stored
	other, _ := Encrypted(inner, bytes.Repeat([]byte{8}, 32))
	if rc, err := other.Open(ctx, "secret/film.mkv", 0, -1); err == nil {
		if _, err := io.ReadAll(rc); !errors.Is(err, ErrCorrupt) {
			t.Errorf("the wrong key read the file: %v", err)
		}
		rc.Close()
	}

	// Files stored before encryption was switched on stay readable.
	fake.objects["old/plain.mkv"] = []byte("plain file")
	if got := readAll(t, b, "old/plain.mkv", 6, -1); string(got) != "file" {
		t.Errorf("plain file read %q", got)
	}
	if info, err := b.Stat(ctx, "old/plain.mkv"); err != nil || info.Size != 10 {
		t.Errorf("plain file stat: %+v %v", info, err)
	}
}

func TestEncryptionSizes(t *testing.T) {
	inner, _ := New("local", nil)
	b, _ := Encrypted(inner, bytes.Repeat([]byte{1}, 32))
	dir := filepath.ToSlash(t.TempDir())
	ctx := context.Background()
	for _, n := range []int{0, 1, cryptChunk - 1, cryptChunk, cryptChunk + 1, 2 * cryptChunk, 3*cryptChunk + 17} {
		data := randomBytes(n)
		key := Join(dir, fmt.Sprintf("f%d.bin", n))
		// Size unknown, as when a stream is piped through.
		if err := b.Put(ctx, key, bytes.NewReader(data), -1); err != nil {
			t.Fatalf("%d: %v", n, err)
		}
		info, err := b.Stat(ctx, key)
		if err != nil || info.Size != int64(n) {
			t.Errorf("%d bytes: stat says %d (%v)", n, info.Size, err)
		}
		if got := readAll(t, b, key, 0, -1); !bytes.Equal(got, data) {
			t.Errorf("%d bytes: full read differs", n)
		}
		for _, off := range []int{0, 1, cryptChunk - 1, cryptChunk, cryptChunk + 5, n - 1} {
			if off < 0 || off >= n {
				continue
			}
			want := data[off:min(off+70000, n)]
			if got := readAll(t, b, key, int64(off), 70000); !bytes.Equal(got, want) {
				t.Errorf("%d bytes: range at %d differs (%d vs %d)", n, off, len(got), len(want))
			}
		}
	}
}

func TestCleanKeyAndJoin(t *testing.T) {
	for in, want := range map[string]string{"/a//b/./c": "/a/b/c", "a/b/": "a/b", `a\b`: "a/b"} {
		if got, err := CleanKey(in); err != nil || got != want {
			t.Errorf("CleanKey(%q) = %q, %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "..", "a/../../b", "/a/../b"} {
		if _, err := CleanKey(bad); err == nil {
			t.Errorf("CleanKey(%q) was accepted", bad)
		}
	}
	if got := Join("/mnt/media/", "/Films", "x.mkv"); got != "/mnt/media/Films/x.mkv" {
		t.Errorf("Join = %q", got)
	}
	if got := Join("", "Films", "x.mkv"); got != "Films/x.mkv" {
		t.Errorf("Join = %q", got)
	}
}
