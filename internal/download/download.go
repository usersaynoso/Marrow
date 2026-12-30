// Package download drives download clients: qBittorrent, Transmission,
// Deluge, rTorrent, SABnzbd, NZBGet and a blackhole folder.
package download

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"time"

	"github.com/usersaynoso/marrow/internal/logx"
	"github.com/usersaynoso/marrow/internal/netguard"
)

// Item states, as Marrow sees them.
const (
	StateQueued      = "queued"
	StateDownloading = "downloading"
	StatePaused      = "paused"
	StateCompleted   = "completed"
	StateFailed      = "failed"
)

// Item is one download as reported by a client.
type Item struct {
	ID string `json:"id"`
	// Aliases are other IDs the same download answers to. A hybrid torrent
	// has a v1 and a v2 info hash, and qBittorrent lists it under the v2 one.
	Aliases    []string `json:"-"`
	Name       string   `json:"name"`
	State      string   `json:"state"`
	Progress   float64  `json:"progress"` // 0 to 1
	SizeBytes  int64    `json:"size_bytes"`
	SpeedBps   int64    `json:"speed_bps"`
	ETASeconds int64    `json:"eta_seconds"` // -1 unknown
	Seeders    int      `json:"seeders"`
	// Stalled: a torrent that wants data and has nobody to get it from.
	Stalled    bool   `json:"stalled"`
	OutputPath string `json:"output_path"` // on the client's filesystem
	Error      string `json:"error"`
	Category   string `json:"category"`
}

// AddRequest hands a release to a client.
type AddRequest struct {
	Title    string
	Magnet   string // torrents: a magnet link, or
	Data     []byte // the .torrent or .nzb file
	URL      string // usenet: where the NZB can be fetched, if Data is empty
	Category string
	Dir      string // optional download directory override
}

// Client is a download client.
type Client interface {
	Protocol() string // torrent or usenet
	Test(ctx context.Context) error
	Add(ctx context.Context, req AddRequest) (id string, err error)
	Items(ctx context.Context) ([]Item, error)
	Remove(ctx context.Context, id string, deleteData bool) error
}

// Config is a client's stored settings. Keys: url, username, password,
// api_key, category, directory, watch_dir, completed_dir.
type Config struct {
	Kind     string
	Settings map[string]string
	HTTP     *http.Client // overridable in tests
}

func (c Config) get(k string) string { return strings.TrimSpace(c.Settings[k]) }

func (c Config) category() string {
	if v := c.get("category"); v != "" {
		return v
	}
	return "marrow"
}

// Kinds lists every supported client with its protocol.
var Kinds = map[string]string{
	"qbittorrent": "torrent", "transmission": "torrent", "deluge": "torrent", "rtorrent": "torrent",
	"sabnzbd": "usenet", "nzbget": "usenet", "blackhole": "",
}

// New builds a client.
func New(c Config) (Client, error) {
	if _, ok := Kinds[c.Kind]; !ok {
		return nil, fmt.Errorf("unknown download client kind %q", c.Kind)
	}
	if c.Kind == "blackhole" {
		return newBlackhole(c)
	}
	u, err := url.Parse(c.get("url"))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("the client address must be a full http:// or https:// URL")
	}
	for _, k := range []string{"password", "api_key"} {
		if v := c.get(k); v != "" {
			logx.RegisterSecret(v)
		}
	}
	h := base{cfg: c, url: strings.TrimRight(c.get("url"), "/")}
	jar, _ := cookiejar.New(nil)
	if c.HTTP != nil {
		cl := *c.HTTP
		cl.Jar = jar
		h.http = &cl
	} else {
		cl := netguard.Client(netguard.LAN, 30*time.Second)
		cl.Jar = jar
		h.http = cl
	}
	switch c.Kind {
	case "qbittorrent":
		return &qbittorrent{base: h}, nil
	case "transmission":
		return &transmission{base: h}, nil
	case "deluge":
		return &deluge{base: h}, nil
	case "rtorrent":
		return &rtorrent{base: h}, nil
	case "sabnzbd":
		return &sabnzbd{base: h}, nil
	default:
		return &nzbget{base: h}, nil
	}
}

type base struct {
	cfg  Config
	url  string
	http *http.Client
}

// ErrAuth means the client refused the credentials.
var ErrAuth = errors.New("the download client refused the username, password or API key")

// send performs a request and returns the body, mapping transport noise to
// messages a person can act on.
func (b *base) send(req *http.Request) (int, []byte, http.Header, error) {
	req.Header.Set("User-Agent", "Marrow/1.0")
	resp, err := b.http.Do(req)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("could not reach the download client: %s", logx.Redact(err.Error()))
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return 0, nil, nil, err
	}
	return resp.StatusCode, body, resp.Header, nil
}

// ---- torrent identity

// InfoHash works out a torrent's v1 info hash from a magnet link or a
// .torrent file, as lower-case hex.
func InfoHash(magnet string, data []byte) (string, error) {
	if magnet != "" {
		u, err := url.Parse(magnet)
		if err != nil {
			return "", errors.New("the magnet link is malformed")
		}
		for _, xt := range u.Query()["xt"] {
			h, ok := strings.CutPrefix(xt, "urn:btih:")
			if !ok {
				continue
			}
			switch len(h) {
			case 40:
				if _, err := hex.DecodeString(h); err == nil {
					return strings.ToLower(h), nil
				}
			case 32:
				if raw, err := base32.StdEncoding.DecodeString(strings.ToUpper(h)); err == nil {
					return hex.EncodeToString(raw), nil
				}
			}
		}
		return "", errors.New("the magnet link has no usable info hash")
	}
	start, end, err := bencodeInfoSpan(data)
	if err != nil {
		return "", err
	}
	sum := sha1.Sum(data[start:end])
	return hex.EncodeToString(sum[:]), nil
}

// bencodeInfoSpan finds the byte range of the top-level "info" value.
func bencodeInfoSpan(data []byte) (int, int, error) {
	bad := errors.New("that is not a valid .torrent file")
	if len(data) < 2 || data[0] != 'd' {
		return 0, 0, bad
	}
	pos := 1
	for pos < len(data) && data[pos] != 'e' {
		key, next, err := bencodeString(data, pos)
		if err != nil {
			return 0, 0, bad
		}
		end, err := bencodeSkip(data, next, 0)
		if err != nil {
			return 0, 0, bad
		}
		if key == "info" {
			return next, end, nil
		}
		pos = end
	}
	return 0, 0, bad
}

func bencodeString(data []byte, pos int) (string, int, error) {
	colon := bytes.IndexByte(data[pos:], ':')
	if colon <= 0 || colon > 12 {
		return "", 0, errors.New("bad string")
	}
	n := 0
	for _, c := range data[pos : pos+colon] {
		if c < '0' || c > '9' {
			return "", 0, errors.New("bad length")
		}
		n = n*10 + int(c-'0')
	}
	start := pos + colon + 1
	if n < 0 || start+n > len(data) {
		return "", 0, errors.New("truncated")
	}
	return string(data[start : start+n]), start + n, nil
}

func bencodeSkip(data []byte, pos, depth int) (int, error) {
	if pos >= len(data) || depth > 64 {
		return 0, errors.New("truncated")
	}
	switch c := data[pos]; {
	case c == 'i':
		end := bytes.IndexByte(data[pos:], 'e')
		if end < 0 {
			return 0, errors.New("bad int")
		}
		return pos + end + 1, nil
	case c == 'l' || c == 'd':
		pos++
		for pos < len(data) && data[pos] != 'e' {
			next, err := bencodeSkip(data, pos, depth+1)
			if err != nil {
				return 0, err
			}
			pos = next
		}
		if pos >= len(data) {
			return 0, errors.New("truncated")
		}
		return pos + 1, nil
	case c >= '0' && c <= '9':
		_, next, err := bencodeString(data, pos)
		return next, err
	}
	return 0, errors.New("bad token")
}

// safeName makes a release title safe as a file name.
func safeName(s string) string {
	s = strings.Map(func(r rune) rune {
		if strings.ContainsRune(`<>:"/\|?*`, r) || r < 32 {
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	s = strings.Trim(s, ". ")
	if len(s) > 180 {
		s = s[:180]
	}
	if s == "" {
		s = "release"
	}
	return s
}

// MapPath rewrites a path as the client sees it into one Marrow can open,
// using the longest matching remote path mapping.
func MapPath(p string, mappings [][2]string) string {
	best, bestLen := "", -1
	norm := func(s string) string { return strings.TrimRight(strings.ReplaceAll(s, `\`, "/"), "/") }
	np := strings.ReplaceAll(p, `\`, "/")
	for _, m := range mappings {
		from := norm(m[0])
		if from == "" {
			continue
		}
		if (np == from || strings.HasPrefix(np, from+"/")) && len(from) > bestLen {
			best, bestLen = norm(m[1])+np[len(from):], len(from)
		}
	}
	if bestLen < 0 {
		return p
	}
	return best
}
