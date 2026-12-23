// Package doctor runs Marrow's self-checks and builds the support bundle. The
// checks themselves are supplied by the app, which knows every service; this
// package runs them side by side, bounds their time, and reports plainly.
package doctor

import (
	"archive/zip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/usersaynoso/marrow/internal/logx"
)

// Statuses, from best to worst.
const (
	OK   = "ok"
	Info = "info"
	Warn = "warn"
	Fail = "fail"
)

// Result is the outcome of one check.
type Result struct {
	ID      string `json:"id"`
	Group   string `json:"group"`
	Title   string `json:"title"`
	Status  string `json:"status"`
	Message string `json:"message"`
	// Fix says what to do about it, in a sentence.
	Fix string `json:"fix,omitempty"`
	// Link is the settings section where it is fixed, e.g. "storage".
	Link string `json:"link,omitempty"`
	MS   int64  `json:"ms"`
}

// Check is one self-check. Run may return several results (one per indexer,
// say); ID and Group are filled in for any it leaves blank.
type Check struct {
	ID      string
	Group   string
	Title   string
	Timeout time.Duration
	Run     func(ctx context.Context) []Result
}

// Report is a full run.
type Report struct {
	At      int64    `json:"at"`
	Worst   string   `json:"worst"`
	Counts  Counts   `json:"counts"`
	Results []Result `json:"results"`
}

// Counts tallies results by status.
type Counts struct {
	OK   int `json:"ok"`
	Info int `json:"info"`
	Warn int `json:"warn"`
	Fail int `json:"fail"`
}

var rank = map[string]int{OK: 0, Info: 1, Warn: 2, Fail: 3}

// One builds a single-result slice.
func One(status, message string) []Result { return []Result{{Status: status, Message: message}} }

// Fixable is One with advice attached.
func Fixable(status, message, fix, link string) []Result {
	return []Result{{Status: status, Message: message, Fix: fix, Link: link}}
}

// Run executes every check concurrently.
func Run(ctx context.Context, checks []Check) Report {
	out := make([][]Result, len(checks))
	var wg sync.WaitGroup
	for i, c := range checks {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i] = runOne(ctx, c)
		}()
	}
	wg.Wait()
	rep := Report{At: time.Now().Unix(), Worst: OK}
	// Keep groups together, in the order they first appear.
	order := map[string]int{}
	for _, rs := range out {
		for _, r := range rs {
			if _, seen := order[r.Group]; !seen {
				order[r.Group] = len(order)
			}
			rep.Results = append(rep.Results, r)
		}
	}
	sort.SliceStable(rep.Results, func(i, j int) bool { return order[rep.Results[i].Group] < order[rep.Results[j].Group] })
	for _, r := range rep.Results {
		switch r.Status {
		case OK:
			rep.Counts.OK++
		case Info:
			rep.Counts.Info++
		case Warn:
			rep.Counts.Warn++
		case Fail:
			rep.Counts.Fail++
		}
		if rank[r.Status] > rank[rep.Worst] {
			rep.Worst = r.Status
		}
	}
	return rep
}

func runOne(ctx context.Context, c Check) (results []Result) {
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	start := time.Now()
	done := make(chan []Result, 1)
	go func() {
		defer func() {
			if v := recover(); v != nil {
				done <- One(Fail, fmt.Sprintf("the check itself crashed: %v", v))
			}
		}()
		done <- c.Run(ctx)
	}()
	select {
	case results = <-done:
	case <-ctx.Done():
		// A check that ignores its context must not hang the whole report.
		select {
		case results = <-done:
		case <-time.After(2 * time.Second):
			results = One(Warn, fmt.Sprintf("no answer within %s", timeout))
		}
	}
	ms := time.Since(start).Milliseconds()
	for i := range results {
		r := &results[i]
		if r.ID == "" {
			r.ID = c.ID
			if len(results) > 1 {
				r.ID = fmt.Sprintf("%s.%d", c.ID, i+1)
			}
		}
		if r.Group == "" {
			r.Group = c.Group
		}
		if r.Title == "" {
			r.Title = c.Title
		}
		if _, known := rank[r.Status]; !known {
			r.Status = Info
		}
		r.Message = logx.Redact(r.Message)
		r.MS = ms
	}
	return results
}

// Text renders a report for a terminal.
func Text(w io.Writer, rep Report) {
	mark := map[string]string{OK: " ok ", Info: "info", Warn: "WARN", Fail: "FAIL"}
	group := ""
	for _, r := range rep.Results {
		if r.Group != group {
			group = r.Group
			fmt.Fprintf(w, "\n%s\n", group)
		}
		fmt.Fprintf(w, "  [%s] %s: %s\n", mark[r.Status], r.Title, r.Message)
		if r.Fix != "" && r.Status != OK {
			fmt.Fprintf(w, "         %s\n", r.Fix)
		}
	}
	fmt.Fprintf(w, "\n%d ok, %d warnings, %d failures\n", rep.Counts.OK+rep.Counts.Info, rep.Counts.Warn, rep.Counts.Fail)
}

// ------------------------------------------------------------------- bundle

// File is one entry of a support bundle. Text entries are redacted; JSON
// values are marshalled, then redacted.
type File struct {
	Name string
	Text string
	JSON any
}

// Bundle writes a zip of diagnostics with every registered secret removed.
func Bundle(w io.Writer, files []File) error {
	zw := zip.NewWriter(w)
	sort.SliceStable(files, func(i, j int) bool { return files[i].Name < files[j].Name })
	now := time.Now()
	for _, f := range files {
		body := f.Text
		if f.JSON != nil {
			b, err := json.MarshalIndent(f.JSON, "", "  ")
			if err != nil {
				body = "could not be written: " + err.Error()
			} else {
				body = string(b)
			}
		}
		fw, err := zw.CreateHeader(&zip.FileHeader{Name: f.Name, Method: zip.Deflate, Modified: now})
		if err != nil {
			return err
		}
		if _, err := io.WriteString(fw, Scrub(body)); err != nil {
			return err
		}
	}
	return zw.Close()
}

// Scrub removes registered secrets, and anything that looks like a secret in
// a URL, from text bound for a support bundle.
func Scrub(s string) string {
	s = logx.Redact(s)
	for _, marker := range []string{"apikey=", "api_key=", "token=", "passkey=", "password=", "secret=", "X-Plex-Token="} {
		lower := strings.ToLower(s)
		m := strings.ToLower(marker)
		var b strings.Builder
		i := 0
		for {
			j := strings.Index(lower[i:], m)
			if j < 0 {
				b.WriteString(s[i:])
				break
			}
			j += i + len(m)
			b.WriteString(s[i:j])
			end := j
			for end < len(s) && !strings.ContainsRune("&\"' \n\r\t<>", rune(s[end])) {
				end++
			}
			if end > j {
				b.WriteString("[redacted]")
			}
			i = end
		}
		s = b.String()
	}
	return s
}
