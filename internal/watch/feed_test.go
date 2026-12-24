package watch

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/usersaynoso/marrow/internal/download"
)

// feedServer exposes Feed as the API does: an error after the first byte
// cuts the connection.
func (r *rig) feedServer() *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		started, err := r.svc.Feed(w, req, 5, -1, -1)
		if err == nil {
			return
		}
		if started {
			panic(http.ErrAbortHandler)
		}
		code := 500
		if we, ok := err.(*Error); ok {
			code = we.Code
		}
		http.Error(w, err.Error(), code)
	}))
	r.t.Cleanup(srv.Close)
	return srv
}

func TestAFeedWaitsForBytesInsteadOfEnding(t *testing.T) {
	_, ft := pack(t) // bytes 0-5 and 10-17 of 20 are here
	r := newRig(t, "torrent", ft)
	srv := r.feedServer()
	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.ContentLength != 20 || resp.Header.Get("Accept-Ranges") != "bytes" {
		t.Fatalf("got %d, %d bytes promised", resp.StatusCode, resp.ContentLength)
	}
	buf := make([]byte, 6)
	if _, err := io.ReadFull(resp.Body, buf); err != nil || string(buf) != "012345" {
		t.Fatalf("what is here should come at once: %q %v", buf, err)
	}
	time.AfterFunc(400*time.Millisecond, func() { ft.set(func() { ft.have[4] = true }) })
	time.AfterFunc(600*time.Millisecond, func() { ft.set(func() { ft.watch.Files[1].Progress = 1 }) })
	began := time.Now()
	rest, err := io.ReadAll(resp.Body)
	if err != nil || string(rest) != "6789abcdefghij" {
		t.Fatalf("the rest: %q %v", rest, err)
	}
	if time.Since(began) < 350*time.Millisecond {
		t.Fatal("it cannot have waited for the missing piece")
	}
}

func TestAFeedHonoursARange(t *testing.T) {
	_, ft := pack(t)
	r := newRig(t, "torrent", ft)
	srv := r.feedServer()
	// Safari begins by asking for two bytes and expects exactly two.
	if got := get(t, srv.URL, "bytes=0-1"); got.code != 206 || string(got.body) != "01" || got.header.Get("Content-Range") != "bytes 0-1/20" {
		t.Fatalf("got %d %q %q", got.code, got.body, got.header.Get("Content-Range"))
	}
	if got := get(t, srv.URL, "bytes=11-13"); got.code != 206 || string(got.body) != "bcd" {
		t.Fatalf("got %d %q", got.code, got.body)
	}
	if got := get(t, srv.URL, "bytes=20-"); got.code != 416 || got.header.Get("Content-Range") != "bytes */20" {
		t.Fatalf("past the end: %d %q", got.code, got.header.Get("Content-Range"))
	}
	for _, bad := range []string{"bytes=-5", "bytes=5-2", "bytes=0-1,4-5"} {
		if got := get(t, srv.URL, bad); got.code != 400 {
			t.Fatalf("Range %q: got %d, want 400", bad, got.code)
		}
	}
}

// Cancelling a download must never look like the end of the film.
func TestAFeedIsCutWhenTheDownloadIsCancelled(t *testing.T) {
	_, ft := pack(t)
	r := newRig(t, "torrent", ft)
	srv := r.feedServer()
	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	time.AfterFunc(100*time.Millisecond, func() { ft.set(func() { ft.watch = nil }) })
	got, err := io.ReadAll(resp.Body)
	if err == nil || string(got) != "012345" {
		t.Fatalf("got %q, error %v; want the connection cut", got, err)
	}
}

func TestAFeedCarriesOnThroughTheImport(t *testing.T) {
	dir, ft := pack(t)
	r := newRig(t, "torrent", ft)
	srv := r.feedServer()
	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if _, err := io.ReadFull(resp.Body, make([]byte, 6)); err != nil {
		t.Fatal(err)
	}
	// It finishes, is moved into the library, leaves the client, and its
	// row is cleared from the queue, all while the reader waits.
	if err := os.Rename(filepath.Join(dir, "Pack", "b.mkv"), filepath.Join(dir, "moved.mkv")); err != nil {
		t.Fatal(err)
	}
	ft.set(func() { ft.watch = nil })
	r.setRow(func(row *Row) { row.Status = "imported" })
	rest, err := io.ReadAll(resp.Body)
	if err != nil || string(rest) != "6789abcdefghij" {
		t.Fatalf("the rest: %q %v", rest, err)
	}
}

func TestAFeedRefusesWhatCannotBeWatchedYet(t *testing.T) {
	r := newRig(t, "torrent", nil)
	r.client = &Client{Name: "Deluge", Kind: "deluge"}
	if got := get(t, r.feedServer().URL, ""); got.code != 409 {
		t.Fatalf("got %d %q", got.code, got.body)
	}
}

func TestAFeedStopsWhenTheReaderGoesAway(t *testing.T) {
	_, ft := pack(t)
	r := newRig(t, "torrent", ft)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		req, _ := newRequest(ctx, "bytes=6-")
		_, err := r.svc.Feed(discard{}, req, 5, -1, -1)
		done <- err
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("a reader leaving is not an error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("still waiting after the reader left")
	}
}

// A file still being unpacked has no known size, so none is promised.
func TestAFeedOfAGrowingFile(t *testing.T) {
	dest := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dest, "_unpack"), 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dest, "_unpack", "Film.mkv")
	if err := os.WriteFile(file, []byte("first "), 0o644); err != nil {
		t.Fatal(err)
	}
	fu := &fakeUsenet{job: &download.UsenetJob{ID: 1, Name: "Film", Status: "DOWNLOADING", Queued: true, DestDir: dest, Size: 1000, Left: 500}}
	r := newRig(t, "usenet", fu)
	srv := r.feedServer()
	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.ContentLength != -1 || resp.Header.Get("Accept-Ranges") != "" {
		t.Fatalf("got %d with length %d", resp.StatusCode, resp.ContentLength)
	}
	time.AfterFunc(100*time.Millisecond, func() {
		f, _ := os.OpenFile(file, os.O_APPEND|os.O_WRONLY, 0)
		_, _ = f.WriteString("second")
		f.Close()
	})
	time.AfterFunc(300*time.Millisecond, func() {
		fu.set(func() { fu.job.Queued, fu.job.Status = false, "SUCCESS/ALL" })
	})
	got, err := io.ReadAll(resp.Body)
	if err != nil || string(got) != "first second" {
		t.Fatalf("got %q %v", got, err)
	}
	if got := get(t, r.feedServer().URL, "bytes=6-"); got.code != 206 || string(got.body) != "second" {
		t.Fatalf("once finished it has a size: %d %q", got.code, got.body)
	}
}
