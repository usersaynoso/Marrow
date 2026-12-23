package storage

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/usersaynoso/marrow/internal/netguard"
)

// s3 talks to any S3-compatible service: Amazon S3, Backblaze B2, Cloudflare
// R2, Wasabi, MinIO. It signs requests itself (Signature Version 4) so there
// is no SDK to carry.
type s3 struct {
	endpoint  *url.URL
	region    string
	bucket    string
	accessKey string
	secretKey string
	pathStyle bool
	prefix    string
	http      *http.Client
	partSize  int64
	now       func() time.Time
}

const (
	s3MinPart     = 16 << 20
	s3MaxParts    = 10000
	s3CopyLimit   = 5 << 30 // CopyObject stops at 5 GiB
	unsignedBody  = "UNSIGNED-PAYLOAD"
	emptyBodyHash = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
)

func newS3(cfg map[string]any) (Backend, error) {
	b := &s3{
		region:    str(cfg, "region"),
		bucket:    str(cfg, "bucket"),
		accessKey: str(cfg, "access_key_id"),
		secretKey: str(cfg, "secret_access_key"),
		prefix:    strings.Trim(str(cfg, "prefix"), "/"),
		partSize:  s3MinPart,
		now:       time.Now,
		// Buckets may be on the LAN (MinIO) or the internet.
		http: netguard.Client(netguard.LAN, 0),
	}
	if b.bucket == "" || b.accessKey == "" || b.secretKey == "" {
		return nil, errors.New("a bucket, access key ID and secret access key are required")
	}
	if b.region == "" {
		b.region = "us-east-1"
	}
	ep := str(cfg, "endpoint")
	if ep == "" {
		ep = "https://s3." + b.region + ".amazonaws.com"
	} else {
		b.pathStyle = true
	}
	if v, ok := cfg["path_style"]; ok && v != nil && v != "" {
		b.pathStyle = boolean(cfg, "path_style")
	}
	if !strings.Contains(ep, "://") {
		ep = "https://" + ep
	}
	u, err := url.Parse(strings.TrimRight(ep, "/"))
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("the endpoint %q is not a valid address", ep)
	}
	b.endpoint = u
	return b, nil
}

func (b *s3) Kind() string { return "s3" }

func (b *s3) objectKey(key string) (string, error) {
	k, err := CleanKey(key)
	if err != nil {
		return "", err
	}
	k = strings.TrimPrefix(k, "/")
	if b.prefix != "" {
		k = b.prefix + "/" + k
	}
	return k, nil
}

func (b *s3) userKey(objectKey string) string {
	if b.prefix != "" {
		objectKey = strings.TrimPrefix(objectKey, b.prefix+"/")
	}
	return objectKey
}

// uriEncode is RFC 3986 encoding as Signature Version 4 wants it.
func uriEncode(s string, keepSlash bool) string {
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-', c == '_', c == '.', c == '~':
			sb.WriteByte(c)
		case c == '/' && keepSlash:
			sb.WriteByte(c)
		default:
			fmt.Fprintf(&sb, "%%%02X", c)
		}
	}
	return sb.String()
}

func hmacSHA256(key []byte, data string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(data))
	return h.Sum(nil)
}

func hexSHA256(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// canonicalQuery encodes a query the one way the signature accepts: sorted,
// with spaces as %20.
func canonicalQuery(q url.Values) []string {
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var pairs []string
	for _, k := range keys {
		vals := append([]string(nil), q[k]...)
		sort.Strings(vals)
		for _, v := range vals {
			pairs = append(pairs, uriEncode(k, false)+"="+uriEncode(v, false))
		}
	}
	return pairs
}

// signV4 adds the Authorization header. Headers to sign must already be set;
// payloadHash is the hex SHA-256 of the body or UNSIGNED-PAYLOAD.
func signV4(req *http.Request, accessKey, secretKey, region, service, payloadHash string, now time.Time) {
	amzDate := now.UTC().Format("20060102T150405Z")
	day := amzDate[:8]
	req.Header.Set("X-Amz-Date", amzDate)
	host := req.Host
	if host == "" {
		host = req.URL.Host
	}
	headers := map[string]string{"host": host}
	names := []string{"host"}
	for name, vals := range req.Header {
		l := strings.ToLower(name)
		if l == "authorization" || l == "user-agent" || l == "accept-encoding" || l == "content-length" {
			continue
		}
		headers[l] = strings.Join(strings.Fields(strings.Join(vals, ",")), " ")
		names = append(names, l)
	}
	sort.Strings(names)
	var canonHeaders strings.Builder
	for _, n := range names {
		canonHeaders.WriteString(n + ":" + headers[n] + "\n")
	}
	signed := strings.Join(names, ";")

	pairs := canonicalQuery(req.URL.Query())
	path := req.URL.EscapedPath()
	if path == "" {
		path = "/"
	}
	canonical := strings.Join([]string{req.Method, path, strings.Join(pairs, "&"), canonHeaders.String(), signed, payloadHash}, "\n")
	scope := day + "/" + region + "/" + service + "/aws4_request"
	toSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + hexSHA256([]byte(canonical))
	k := hmacSHA256([]byte("AWS4"+secretKey), day)
	k = hmacSHA256(k, region)
	k = hmacSHA256(k, service)
	k = hmacSHA256(k, "aws4_request")
	sig := hex.EncodeToString(hmacSHA256(k, toSign))
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+accessKey+"/"+scope+", SignedHeaders="+signed+", Signature="+sig)
}

type s3Error struct {
	Status  int
	Code    string `xml:"Code"`
	Message string `xml:"Message"`
}

func (e *s3Error) Error() string {
	switch {
	case e.Status == http.StatusForbidden || e.Code == "AccessDenied" || e.Code == "InvalidAccessKeyId" || e.Code == "SignatureDoesNotMatch":
		return fmt.Sprintf("the storage service refused the access key (%s) - check the key, its secret and its permissions on this bucket", firstOf(e.Code, "403"))
	case e.Code == "NoSuchBucket":
		return "that bucket does not exist in this region"
	case e.Message != "":
		return fmt.Sprintf("storage service error: %s (%s)", e.Message, e.Code)
	}
	return fmt.Sprintf("storage service error: HTTP %d", e.Status)
}

func firstOf(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// do sends one signed request. objectKey is the full key within the bucket.
func (b *s3) do(ctx context.Context, method, objectKey string, query url.Values, headers map[string]string, body []byte, stream io.Reader, streamLen int64) (*http.Response, error) {
	u := *b.endpoint
	p := "/"
	if b.pathStyle {
		p += b.bucket
		if objectKey != "" {
			p += "/"
		}
	} else {
		u.Host = b.bucket + "." + u.Host
	}
	p += objectKey
	u.Path = strings.TrimRight(b.endpoint.Path, "/") + p
	u.RawPath = strings.TrimRight(b.endpoint.EscapedPath(), "/") + uriEncode(p, true)
	u.RawQuery = strings.Join(canonicalQuery(query), "&")

	var rd io.Reader
	hash := emptyBodyHash
	switch {
	case stream != nil:
		rd, hash = stream, unsignedBody
	case body != nil:
		rd, hash = bytes.NewReader(body), hexSHA256(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), rd)
	if err != nil {
		return nil, err
	}
	if stream != nil {
		req.ContentLength = streamLen
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("X-Amz-Content-Sha256", hash)
	signV4(req, b.accessKey, b.secretKey, b.region, "s3", hash, b.now())
	res, err := b.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("could not reach the storage service: %w", err)
	}
	if res.StatusCode >= 300 {
		defer res.Body.Close()
		raw, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
		e := &s3Error{Status: res.StatusCode}
		_ = xml.Unmarshal(raw, e)
		if res.StatusCode == http.StatusNotFound && e.Code != "NoSuchBucket" {
			return nil, ErrNotFound
		}
		return nil, e
	}
	return res, nil
}

func (b *s3) Stat(ctx context.Context, key string) (Info, error) {
	k, err := b.objectKey(key)
	if err != nil {
		return Info{}, err
	}
	res, err := b.do(ctx, http.MethodHead, k, nil, nil, nil, nil, 0)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			// A "folder" exists if anything lives under it.
			if list, lerr := b.list(ctx, k+"/", 1); lerr == nil && len(list) > 0 {
				return Info{Key: b.userKey(k), Name: lastPart(k), Dir: true}, nil
			}
		}
		return Info{}, err
	}
	res.Body.Close()
	mod, _ := http.ParseTime(res.Header.Get("Last-Modified"))
	return Info{Key: b.userKey(k), Name: lastPart(k), Size: res.ContentLength, ModTime: mod}, nil
}

func lastPart(k string) string {
	k = strings.TrimRight(k, "/")
	return k[strings.LastIndex(k, "/")+1:]
}

type s3List struct {
	Contents []struct {
		Key          string    `xml:"Key"`
		Size         int64     `xml:"Size"`
		LastModified time.Time `xml:"LastModified"`
	} `xml:"Contents"`
	CommonPrefixes []struct {
		Prefix string `xml:"Prefix"`
	} `xml:"CommonPrefixes"`
	IsTruncated           bool   `xml:"IsTruncated"`
	NextContinuationToken string `xml:"NextContinuationToken"`
}

func (b *s3) list(ctx context.Context, prefix string, max int) ([]Info, error) {
	var out []Info
	token := ""
	for {
		q := url.Values{"list-type": {"2"}, "delimiter": {"/"}, "prefix": {prefix}}
		if max > 0 {
			q.Set("max-keys", strconv.Itoa(max))
		}
		if token != "" {
			q.Set("continuation-token", token)
		}
		res, err := b.do(ctx, http.MethodGet, "", q, nil, nil, nil, 0)
		if err != nil {
			return nil, err
		}
		var page s3List
		err = xml.NewDecoder(res.Body).Decode(&page)
		res.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("could not read the storage listing: %w", err)
		}
		for _, c := range page.Contents {
			if c.Key == prefix || hidden(c.Key) {
				continue
			}
			out = append(out, Info{Key: b.userKey(c.Key), Name: lastPart(c.Key), Size: c.Size, ModTime: c.LastModified})
		}
		for _, p := range page.CommonPrefixes {
			out = append(out, Info{Key: b.userKey(strings.TrimRight(p.Prefix, "/")), Name: lastPart(p.Prefix), Dir: true})
		}
		if !page.IsTruncated || page.NextContinuationToken == "" || (max > 0 && len(out) >= max) {
			return out, nil
		}
		token = page.NextContinuationToken
	}
}

func (b *s3) List(ctx context.Context, dir string) ([]Info, error) {
	prefix := b.prefix
	if strings.Trim(dir, "/") != "" {
		k, err := b.objectKey(dir)
		if err != nil {
			return nil, err
		}
		prefix = k
	}
	if prefix != "" {
		prefix += "/"
	}
	return b.list(ctx, prefix, 0)
}

func (b *s3) Open(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	k, err := b.objectKey(key)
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
	res, err := b.do(ctx, http.MethodGet, k, nil, headers, nil, nil, 0)
	if err != nil {
		var se *s3Error
		if errors.As(err, &se) && se.Status == http.StatusRequestedRangeNotSatisfiable {
			return io.NopCloser(bytes.NewReader(nil)), nil
		}
		return nil, err
	}
	return res.Body, nil
}

type s3Part struct {
	PartNumber int    `xml:"PartNumber"`
	ETag       string `xml:"ETag"`
}

func (b *s3) startUpload(ctx context.Context, k string) (string, error) {
	res, err := b.do(ctx, http.MethodPost, k, url.Values{"uploads": {""}}, nil, nil, nil, 0)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	var out struct {
		UploadID string `xml:"UploadId"`
	}
	if err := xml.NewDecoder(res.Body).Decode(&out); err != nil || out.UploadID == "" {
		return "", errors.New("the storage service did not start the upload")
	}
	return out.UploadID, nil
}

func (b *s3) finishUpload(ctx context.Context, k, id string, parts []s3Part) error {
	body, _ := xml.Marshal(struct {
		XMLName xml.Name `xml:"CompleteMultipartUpload"`
		Parts   []s3Part `xml:"Part"`
	}{Parts: parts})
	res, err := b.do(ctx, http.MethodPost, k, url.Values{"uploadId": {id}}, nil, body, nil, 0)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	// This call can answer 200 and still carry an error document.
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	var e s3Error
	if xml.Unmarshal(raw, &e) == nil && e.Code != "" {
		e.Status = res.StatusCode
		return &e
	}
	return nil
}

func (b *s3) abortUpload(k, id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if res, err := b.do(ctx, http.MethodDelete, k, url.Values{"uploadId": {id}}, nil, nil, nil, 0); err == nil {
		res.Body.Close()
	}
}

func (b *s3) partSizeFor(size int64) int64 {
	part := b.partSize
	for size > 0 && size/part >= s3MaxParts {
		part *= 2
	}
	return part
}

// Put uploads in parts. Nothing appears at the key until the last part is
// in and the upload is completed, so a broken upload never leaves half a file.
func (b *s3) Put(ctx context.Context, key string, r io.Reader, size int64) error {
	k, err := b.objectKey(key)
	if err != nil {
		return err
	}
	part := b.partSizeFor(size)
	buf := make([]byte, part)
	n, err := io.ReadFull(r, buf)
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		res, err := b.do(ctx, http.MethodPut, k, nil, nil, buf[:n], nil, 0)
		if err != nil {
			return err
		}
		res.Body.Close()
		return nil
	}
	if err != nil {
		return err
	}
	id, err := b.startUpload(ctx, k)
	if err != nil {
		return err
	}
	var parts []s3Part
	for num := 1; ; num++ {
		if num > s3MaxParts {
			b.abortUpload(k, id)
			return errors.New("the file is too large to upload")
		}
		var res *http.Response
		// A part is small enough to retry on a dropped connection.
		for attempt := 0; ; attempt++ {
			res, err = b.do(ctx, http.MethodPut, k, url.Values{"partNumber": {strconv.Itoa(num)}, "uploadId": {id}}, nil, buf[:n], nil, 0)
			if err == nil || attempt >= 3 || ctx.Err() != nil {
				break
			}
			var se *s3Error
			if errors.As(err, &se) && se.Status < 500 {
				break
			}
			select {
			case <-ctx.Done():
			case <-time.After(time.Duration(attempt+1) * 2 * time.Second):
			}
		}
		if err != nil {
			b.abortUpload(k, id)
			return err
		}
		res.Body.Close()
		parts = append(parts, s3Part{PartNumber: num, ETag: res.Header.Get("ETag")})
		n, err = io.ReadFull(r, buf)
		if n == 0 && (err == io.EOF || err == io.ErrUnexpectedEOF) {
			break
		}
		if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
			b.abortUpload(k, id)
			return err
		}
	}
	if err := b.finishUpload(ctx, k, id, parts); err != nil {
		b.abortUpload(k, id)
		return err
	}
	return nil
}

func (b *s3) copySource(k string) string {
	return uriEncode("/"+b.bucket+"/"+k, true)
}

func (b *s3) Move(ctx context.Context, from, to string) error {
	src, err := b.objectKey(from)
	if err != nil {
		return err
	}
	dst, err := b.objectKey(to)
	if err != nil {
		return err
	}
	info, err := b.Stat(ctx, from)
	if err != nil {
		return err
	}
	if info.Dir {
		return errors.New("folders cannot be moved on this storage")
	}
	if info.Size < s3CopyLimit {
		res, err := b.do(ctx, http.MethodPut, dst, nil, map[string]string{"X-Amz-Copy-Source": b.copySource(src)}, nil, nil, 0)
		if err != nil {
			return err
		}
		raw, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
		res.Body.Close()
		var e s3Error
		if xml.Unmarshal(raw, &e) == nil && e.Code != "" {
			return &e
		}
	} else {
		id, err := b.startUpload(ctx, dst)
		if err != nil {
			return err
		}
		const chunk = 1 << 30
		var parts []s3Part
		for off, num := int64(0), 1; off < info.Size; off, num = off+chunk, num+1 {
			end := min(off+chunk, info.Size) - 1
			res, err := b.do(ctx, http.MethodPut, dst, url.Values{"partNumber": {strconv.Itoa(num)}, "uploadId": {id}},
				map[string]string{"X-Amz-Copy-Source": b.copySource(src), "X-Amz-Copy-Source-Range": fmt.Sprintf("bytes=%d-%d", off, end)}, nil, nil, 0)
			if err != nil {
				b.abortUpload(dst, id)
				return err
			}
			var out struct {
				ETag string `xml:"ETag"`
			}
			err = xml.NewDecoder(res.Body).Decode(&out)
			res.Body.Close()
			if err != nil || out.ETag == "" {
				b.abortUpload(dst, id)
				return errors.New("the storage service did not copy the file")
			}
			parts = append(parts, s3Part{PartNumber: num, ETag: out.ETag})
		}
		if err := b.finishUpload(ctx, dst, id, parts); err != nil {
			b.abortUpload(dst, id)
			return err
		}
	}
	return b.Delete(ctx, from)
}

func (b *s3) Delete(ctx context.Context, key string) error {
	k, err := b.objectKey(key)
	if err != nil {
		return err
	}
	res, err := b.do(ctx, http.MethodDelete, k, nil, nil, nil, nil, 0)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		return err
	}
	res.Body.Close()
	return nil
}

// Test lists the bucket, then writes and removes a small object.
func (b *s3) Test(ctx context.Context) error {
	prefix := b.prefix
	if prefix != "" {
		prefix += "/"
	}
	if _, err := b.list(ctx, prefix, 1); err != nil {
		if errors.Is(err, ErrNotFound) {
			return errors.New("that bucket does not exist at this endpoint")
		}
		return err
	}
	const probe = ".marrow-write-test"
	if err := b.Put(ctx, probe, strings.NewReader("marrow"), 6); err != nil {
		return fmt.Errorf("the bucket can be read but not written to: %w", err)
	}
	return b.Delete(ctx, probe)
}
