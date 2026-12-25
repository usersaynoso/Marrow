package update

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/usersaynoso/marrow/internal/config"
	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/settings"
)

const releases = `[
 {"tag_name":"v0.1.5","draft":true,"prerelease":false,"html_url":"https://example.test/r/0.1.5","assets":[]},
 {"tag_name":"v0.1.4","prerelease":true,"html_url":"https://example.test/r/0.1.4","published_at":"2026-12-24T10:00:00Z","body":"## Fixed\r\n\r\n- Four\r\n","assets":[
   {"name":"Marrow-0.1.4-macOS-Apple-Silicon.dmg","browser_download_url":"https://example.test/d/mac.dmg","size":123},
   {"name":"Marrow-0.1.4-Linux-Intel-AMD-64-bit.tar.gz","browser_download_url":"https://example.test/d/linux.tar.gz","size":456}]},
 {"tag_name":"v0.1.10","prerelease":true,"html_url":"https://example.test/r/0.1.10","body":"Ten","assets":[]},
 {"tag_name":"v0.1.3","prerelease":false,"html_url":"https://example.test/r/0.1.3","body":"Three","assets":[
   {"name":"Marrow-0.1.3-macOS-Apple-Silicon.dmg","browser_download_url":"https://example.test/d/mac3.dmg","size":99}]},
 {"tag_name":"nightly","prerelease":true,"assets":[]}
]`

func newService(t *testing.T, rt config.Runtime, body string, code int) (*Service, *int) {
	t.Helper()
	d, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/repos/"+Repo+"/releases" {
			t.Errorf("asked for %s", r.URL.Path)
		}
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	// These tests begin on the stable channel, as someone who chose it would.
	s := &Service{Settings: settings.New(d), Runtime: rt, API: srv.URL}
	if err := s.SaveConfig(context.Background(), Config{Channel: Stable}); err != nil {
		t.Fatal(err)
	}
	return s, &calls
}

// With every release still marked a pre-release, an install where nobody has
// chosen a channel must be told about them.
func TestBetaUntilSomeoneChooses(t *testing.T) {
	ctx := context.Background()
	s, _ := newService(t, config.Runtime{Version: "0.1.2", OS: "linux", Arch: "amd64"}, `[{"tag_name":"v0.1.9","prerelease":true}]`, 200)
	// A service on a database where nothing has been saved.
	d, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	s = &Service{Settings: settings.New(d), Runtime: s.Runtime, API: s.API}
	st, err := s.Check(ctx)
	if err != nil || st.Channel != Beta || st.Latest == nil || st.Latest.Version != "0.1.9" || !st.Available {
		t.Fatalf("nothing chosen: %+v %+v %v", st, st.Latest, err)
	}
}

func TestChannels(t *testing.T) {
	ctx := context.Background()
	s, _ := newService(t, config.Runtime{Version: "0.1.2-leo2", OS: "darwin", Arch: "arm64"}, releases, 200)

	// Stable takes only releases not marked pre-release.
	st, err := s.Check(ctx)
	if err != nil || st.Channel != Stable || st.Latest == nil || st.Latest.Version != "0.1.3" || !st.Available || st.Latest.Beta {
		t.Fatalf("stable: %+v %+v %v", st, st.Latest, err)
	}
	if st.Latest.File != "Marrow-0.1.3-macOS-Apple-Silicon.dmg" || st.Latest.FileURL != "https://example.test/d/mac3.dmg" {
		t.Errorf("stable file: %+v", st.Latest)
	}

	// Beta takes everything: 0.1.10 is later than 0.1.4, and drafts never count.
	if err := s.SaveConfig(ctx, Config{Channel: Beta}); err != nil {
		t.Fatal(err)
	}
	st, _ = s.Check(ctx)
	if st.Latest == nil || st.Latest.Version != "0.1.10" || !st.Latest.Beta || !st.Available {
		t.Fatalf("beta: %+v %+v", st, st.Latest)
	}
	// That release has no file for this Mac: none is invented.
	if st.Latest.File != "" || st.Latest.Page == "" {
		t.Errorf("beta file: %+v", st.Latest)
	}
	if got := s.Status(ctx); got.Latest == nil || got.Latest.Version != "0.1.10" || got.CheckedAt == 0 {
		t.Errorf("the last check was not remembered: %+v", got)
	}
	if err := s.SaveConfig(ctx, Config{Channel: "nightly"}); err == nil {
		t.Error("an unknown channel was accepted")
	}
}

func TestNothingNewer(t *testing.T) {
	ctx := context.Background()
	// Already on the newest stable release.
	s, _ := newService(t, config.Runtime{Version: "0.1.3", OS: "linux", Arch: "amd64"}, releases, 200)
	if st, _ := s.Check(ctx); st.Available || st.Latest == nil {
		t.Fatalf("up to date: %+v", st)
	}
	// Only pre-releases exist: the stable channel has nothing to offer.
	s, _ = newService(t, config.Runtime{Version: "0.1.2"}, `[{"tag_name":"v0.1.9","prerelease":true}]`, 200)
	if st, err := s.Check(ctx); err != nil || st.Latest != nil || st.Available || st.Error != "" {
		t.Fatalf("stable with only pre-releases: %+v %v", st, err)
	}
}

func TestDockerGetsACommandNotAFile(t *testing.T) {
	s, _ := newService(t, config.Runtime{Version: "0.1.2", OS: "linux", Arch: "amd64", InContainer: true, Kind: "docker"}, releases, 200)
	_ = s.SaveConfig(context.Background(), Config{Channel: Beta})
	st, _ := s.Check(context.Background())
	if st.Latest == nil || st.Latest.DockerPull != "docker pull ghcr.io/usersaynoso/marrow:0.1.10" || st.Latest.File != "" {
		t.Fatalf("docker: %+v", st.Latest)
	}
}

func TestGitHubTrouble(t *testing.T) {
	for _, code := range []int{403, 500} {
		s, _ := newService(t, config.Runtime{Version: "0.1.2"}, `{"message":"no"}`, code)
		st, err := s.Check(context.Background())
		if err == nil || st.Error == "" || st.Available || st.Latest != nil {
			t.Errorf("%d: %+v %v", code, st, err)
		}
	}
	s, _ := newService(t, config.Runtime{Version: "0.1.2"}, `not json`, 200)
	if st, err := s.Check(context.Background()); err == nil || st.Error == "" {
		t.Errorf("bad body: %+v", st)
	}
}

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"0.1.3", "0.1.2", true}, {"v0.1.10", "0.1.9", true}, {"0.1.2", "0.1.2", false}, {"0.1.2", "0.1.3", false},
		{"0.1.3", "0.1.2-leo2", true}, {"0.1.2", "0.1.2-leo2", false}, {"0.1.1", "0.1.0-dev", true},
		{"nightly", "0.1.0", false}, {"0.2.0", "0.1.99", true}, {"1.0", "0.1.0", false},
	} {
		if got := Newer(c.a, c.b); got != c.want {
			t.Errorf("Newer(%q, %q) = %v", c.a, c.b, got)
		}
	}
}

func TestFileFor(t *testing.T) {
	for sys, want := range map[string]string{
		"darwin/arm64": "Marrow-0.1.3-macOS-Apple-Silicon.dmg", "darwin/amd64": "Marrow-0.1.3-macOS-Intel.dmg",
		"windows/amd64": "Marrow-0.1.3-Windows-64-bit-Setup.exe", "linux/amd64": "Marrow-0.1.3-Linux-Intel-AMD-64-bit.tar.gz",
		"linux/arm64": "Marrow-0.1.3-Linux-ARM-64-bit.tar.gz", "linux/arm": "Marrow-0.1.3-Linux-ARM-32-bit.tar.gz", "freebsd/amd64": "",
	} {
		var goos, goarch string
		for i := range sys {
			if sys[i] == '/' {
				goos, goarch = sys[:i], sys[i+1:]
			}
		}
		if got := FileFor("0.1.3", goos, goarch); got != want {
			t.Errorf("%s: %q", sys, got)
		}
	}
}

// Every release newer than this one has its notes shown, newest first, and
// only releases on the chosen channel.
func TestNotesForEveryNewerRelease(t *testing.T) {
	ctx := context.Background()
	s, _ := newService(t, config.Runtime{Version: "0.1.2", OS: "linux", Arch: "amd64"}, releases, 200)
	if got := s.Status(ctx).Notes; got == nil || len(got) != 0 {
		t.Fatalf("before any check: %+v", got)
	}
	st, _ := s.Check(ctx)
	if len(st.Notes) != 1 || st.Notes[0].Version != "0.1.3" || st.Notes[0].Body != "Three" || st.Notes[0].Beta {
		t.Fatalf("stable notes: %+v", st.Notes)
	}
	if err := s.SaveConfig(ctx, Config{Channel: Beta}); err != nil {
		t.Fatal(err)
	}
	st, _ = s.Check(ctx)
	var order []string
	for _, n := range st.Notes {
		order = append(order, n.Version)
	}
	if len(order) != 3 || order[0] != "0.1.10" || order[1] != "0.1.4" || order[2] != "0.1.3" {
		t.Fatalf("beta notes, newest first: %v", order)
	}
	if n := st.Notes[1]; n.Body != "## Fixed\n\n- Four" || !n.Beta || n.Page != "https://example.test/r/0.1.4" || n.Published == "" {
		t.Fatalf("0.1.4: %+v", n)
	}
	if got := s.Status(ctx).Notes; len(got) != 3 {
		t.Fatalf("the notes are remembered with the check: %+v", got)
	}

	// Already on the newest: nothing to show.
	up, _ := newService(t, config.Runtime{Version: "0.1.10"}, releases, 200)
	_ = up.SaveConfig(ctx, Config{Channel: Beta})
	if st, _ := up.Check(ctx); st.Notes == nil || len(st.Notes) != 0 {
		t.Fatalf("up to date: %+v", st.Notes)
	}
	// GitHub out of reach: an empty list, never null.
	down, _ := newService(t, config.Runtime{Version: "0.1.2"}, "nope", 500)
	if st, _ := down.Check(ctx); st.Notes == nil || len(st.Notes) != 0 {
		t.Fatalf("after a failed check: %+v", st.Notes)
	}
}
