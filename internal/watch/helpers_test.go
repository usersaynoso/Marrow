package watch

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/usersaynoso/marrow/internal/download"
)

// fakeTorrents stands in for qBittorrent.
type fakeTorrents struct {
	download.Client
	mu        sync.Mutex
	watch     *download.TorrentWatch // nil: the client no longer has it
	pieceSize int64
	have      []bool
	asked     int
	prepared  []int
}

func (f *fakeTorrents) WatchTorrent(context.Context, string) (*download.TorrentWatch, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked++
	if f.watch == nil {
		return nil, download.ErrGone
	}
	w := *f.watch
	w.Files = append([]download.TorrentFile{}, f.watch.Files...)
	return &w, nil
}

func (f *fakeTorrents) TorrentPieces(context.Context, string) (int64, []bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.pieceSize, append([]bool{}, f.have...), nil
}

func (f *fakeTorrents) PrepareTorrent(_ context.Context, _ string, file int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.watch == nil {
		return download.ErrGone
	}
	f.prepared = append(f.prepared, file)
	f.watch.Sequential, f.watch.FirstLast = true, true
	return nil
}

func (f *fakeTorrents) set(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

// fakeUsenet stands in for NZBGet.
type fakeUsenet struct {
	download.Client
	mu       sync.Mutex
	job      *download.UsenetJob // nil: gone from queue and history
	prepared int
}

func (f *fakeUsenet) WatchUsenet(context.Context, string) (*download.UsenetJob, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.job == nil {
		return nil, download.ErrGone
	}
	j := *f.job
	j.Files = append([]download.UsenetFile{}, f.job.Files...)
	return &j, nil
}

func (f *fakeUsenet) PrepareUsenet(context.Context, string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prepared++
	return nil
}

func (f *fakeUsenet) set(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

// plain is a client that can say nothing about a download in progress.
type plain struct{ download.Client }

// rig is a Service wired to one queue row and one client.
type rig struct {
	t       *testing.T
	svc     *Service
	mu      sync.Mutex
	row     *Row
	client  *Client
	resumed int
	library *LibraryFile
	clock   time.Time
}

func newRig(t *testing.T, protocol string, cl download.Client) *rig {
	t.Helper()
	r := &rig{t: t, clock: time.Unix(1_800_000_000, 0)}
	r.row = &Row{ID: 5, Status: "downloading", Protocol: protocol, ClientID: 1, ClientItemID: "abc", Season: -1, Episode: -1}
	r.client = &Client{Name: "qBittorrent", Kind: "qbittorrent", Client: cl}
	if protocol == "usenet" {
		r.client.Name, r.client.Kind = "NZBGet", "nzbget"
	}
	r.svc = &Service{
		Row: func(context.Context, int64) (*Row, error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			if r.row == nil {
				return nil, nil
			}
			c := *r.row
			return &c, nil
		},
		Client: func(context.Context, int64) (*Client, error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			if r.client == nil {
				return nil, nil
			}
			c := *r.client
			return &c, nil
		},
		Resume: func(context.Context, int64) error {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.resumed++
			r.row.Paused = false
			return nil
		},
		Library: func(context.Context, *Row, int, int) (*LibraryFile, error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			return r.library, nil
		},
		// Each look at the clock moves it on two seconds, so every
		// refresh in a test really asks the client again.
		Now: func() time.Time {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.clock = r.clock.Add(2 * time.Second)
			return r.clock
		},
		Wait: 300 * time.Millisecond,
		Poll: 10 * time.Millisecond,
	}
	t.Cleanup(r.svc.Close)
	return r
}

func (r *rig) setRow(fn func(*Row)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	fn(r.row)
}

func (r *rig) status() Status {
	r.t.Helper()
	st, err := r.svc.Status(context.Background(), 5, -1, -1)
	if err != nil {
		r.t.Fatalf("status: %v", err)
	}
	return st
}

// state forces a refresh and returns the target's inner state.
func (r *rig) state() state {
	r.t.Helper()
	tg, err := r.svc.target(context.Background(), 5, -1, -1)
	if err != nil {
		r.t.Fatalf("target: %v", err)
	}
	if err := tg.refresh(context.Background(), true); err != nil {
		r.t.Fatalf("refresh: %v", err)
	}
	return tg.snapshot()
}

// server exposes the stream as the API would.
func (r *rig) server() *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if err := r.svc.Stream(w, req, 5, -1, -1); err != nil {
			code := 500
			if we, ok := err.(*Error); ok {
				code = we.Code
			}
			http.Error(w, err.Error(), code)
		}
	}))
	r.t.Cleanup(srv.Close)
	return srv
}

type reply struct {
	code   int
	body   []byte
	header http.Header
	status Status
}

func get(t *testing.T, url, rng string) reply {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	if rng != "" {
		req.Header.Set("Range", rng)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("get %s: %v", rng, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s: %v", rng, err)
	}
	out := reply{code: resp.StatusCode, body: body, header: resp.Header}
	if strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
		if err := json.Unmarshal(body, &out.status); err != nil {
			t.Errorf("a %d should carry the status: %v in %q", resp.StatusCode, err, body)
		}
	}
	return out
}

func rangeOf(a, b int64) string {
	return "bytes=" + strconv.FormatInt(a, 10) + "-" + strconv.FormatInt(b-1, 10)
}

func wantRanges(t *testing.T, got []Range, want ...Range) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("ranges = %v, want %v", got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("ranges = %v, want %v", got, want)
		}
	}
}

func newRequest(ctx context.Context, rng string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
	if err == nil {
		req.Header.Set("Range", rng)
	}
	return req, err
}

// discard is a ResponseWriter that keeps nothing.
type discard struct{}

func (discard) Header() http.Header         { return http.Header{} }
func (discard) Write(p []byte) (int, error) { return len(p), nil }
func (discard) WriteHeader(int)             {}
