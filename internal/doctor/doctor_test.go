package doctor

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/usersaynoso/marrow/internal/logx"
)

func TestRunGroupsCountsAndSurvivesBadChecks(t *testing.T) {
	logx.RegisterSecret("doctor-secret-value")
	block := make(chan struct{})
	defer close(block)
	checks := []Check{
		{ID: "a", Group: "Core", Title: "A", Run: func(context.Context) []Result { return One(OK, "fine") }},
		{ID: "b", Group: "Network", Title: "B", Run: func(context.Context) []Result {
			return Fixable(Warn, "key doctor-secret-value was refused", "Re-enter it", "/settings/x")
		}},
		{ID: "c", Group: "Core", Title: "C", Run: func(context.Context) []Result { panic("boom") }},
		{ID: "d", Group: "Network", Title: "D", Timeout: 50 * time.Millisecond, Run: func(ctx context.Context) []Result {
			<-ctx.Done()
			return One(Fail, "timed out politely")
		}},
		{ID: "e", Group: "Core", Title: "E", Run: func(context.Context) []Result {
			return []Result{{Status: OK, Message: "one"}, {Status: "nonsense", Message: "two", Title: "Own title"}}
		}},
	}
	start := time.Now()
	rep := Run(context.Background(), checks)
	if time.Since(start) > 5*time.Second {
		t.Errorf("the report took %s", time.Since(start))
	}
	if rep.Worst != Fail || rep.Counts != (Counts{OK: 2, Info: 1, Warn: 1, Fail: 2}) || len(rep.Results) != 6 {
		t.Fatalf("report: %+v", rep)
	}
	// Groups stay together, in the order they first appear.
	var groups []string
	for _, r := range rep.Results {
		if len(groups) == 0 || groups[len(groups)-1] != r.Group {
			groups = append(groups, r.Group)
		}
	}
	if strings.Join(groups, ",") != "Core,Network" {
		t.Errorf("groups: %v", groups)
	}
	by := map[string]Result{}
	for _, r := range rep.Results {
		by[r.ID] = r
	}
	if !strings.Contains(by["c"].Message, "crashed") || by["c"].Status != Fail {
		t.Errorf("a panicking check: %+v", by["c"])
	}
	if strings.Contains(by["b"].Message, "doctor-secret-value") || by["b"].Fix == "" || by["b"].Link == "" {
		t.Errorf("a secret reached the report: %+v", by["b"])
	}
	if by["e.2"].Status != Info || by["e.2"].Title != "Own title" || by["e.1"].Title != "E" {
		t.Errorf("multi-result check: %+v %+v", by["e.1"], by["e.2"])
	}

	var text bytes.Buffer
	Text(&text, rep)
	if !strings.Contains(text.String(), "Core") || !strings.Contains(text.String(), "Re-enter it") || strings.Contains(text.String(), "doctor-secret-value") {
		t.Errorf("text report:\n%s", text.String())
	}
}

func TestCheckThatIgnoresItsContextDoesNotHang(t *testing.T) {
	stuck := make(chan struct{})
	defer close(stuck)
	start := time.Now()
	rep := Run(context.Background(), []Check{{ID: "x", Group: "G", Title: "X", Timeout: 30 * time.Millisecond, Run: func(context.Context) []Result {
		<-stuck
		return nil
	}}})
	if time.Since(start) > 4*time.Second || len(rep.Results) != 1 || rep.Results[0].Status != Warn || !strings.Contains(rep.Results[0].Message, "no answer") {
		t.Errorf("stuck check: %s %+v", time.Since(start), rep)
	}
}

func TestBundleScrubsSecrets(t *testing.T) {
	logx.RegisterSecret("bundle-secret-value")
	var buf bytes.Buffer
	err := Bundle(&buf, []File{
		{Name: "z.txt", Text: "GET http://indexer/api?t=search&apikey=abc123def&q=x and password=hunter2 then bundle-secret-value"},
		{Name: "a.json", JSON: map[string]any{"url": "http://plex:32400/?X-Plex-Token=plextoken99", "fine": "kept"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil || len(zr.File) != 2 || zr.File[0].Name != "a.json" {
		t.Fatalf("zip: %v %d", err, len(zr.File))
	}
	var all strings.Builder
	for _, f := range zr.File {
		rc, _ := f.Open()
		b, _ := io.ReadAll(rc)
		rc.Close()
		all.Write(b)
	}
	got := all.String()
	for _, leak := range []string{"abc123def", "hunter2", "bundle-secret-value", "plextoken99"} {
		if strings.Contains(got, leak) {
			t.Errorf("%q survived in the bundle: %s", leak, got)
		}
	}
	if !strings.Contains(got, "apikey=[redacted]&q=x") || !strings.Contains(got, `"fine": "kept"`) {
		t.Errorf("bundle text: %s", got)
	}
}
