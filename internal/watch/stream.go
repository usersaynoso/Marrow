package watch

import (
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Status is what a player is told. The field names match the helper that
// Vidwell first used, so a player written for one reads the other.
type Status struct {
	Ready      bool       `json:"ready"`      // open, its start is here, and not an MP4 waiting for its index
	Streamable bool       `json:"streamable"` // false: only once it has finished
	Name       string     `json:"name"`
	Size       int64      `json:"size"` // an estimate until SizeKnown
	SizeKnown  bool       `json:"sizeKnown"`
	Complete   bool       `json:"complete"`
	Growing    bool       `json:"growing"`    // NZBGet: fills from the start
	TailFirst  bool       `json:"tailFirst"`  // torrents: the end is fetched early
	Contiguous int64      `json:"contiguous"` // bytes from the start without a gap
	Downloaded int64      `json:"downloaded"`
	Progress   float64    `json:"progress"` // 0 to 1
	State      string     `json:"state"`    // the download client's own word for it
	Reason     string     `json:"reason"`   // why it cannot be watched yet, or empty
	Ranges     [][2]int64 `json:"ranges"`   // [start, end) pairs, at most 64, only while growing
	// Unsure: the download has no file that is plainly the episode asked
	// for. Files names what there is to choose from (see Service.Choose), and
	// is also given once one has been chosen.
	Unsure bool     `json:"unsure,omitempty"`
	Files  []string `json:"files,omitempty"`
	// IndexLast is for Marrow's own player: an MP4 whose index follows its
	// media has to be read from both ends.
	IndexLast bool `json:"-"`
}

func (st state) status() Status {
	var downloaded int64
	for _, r := range st.ranges {
		downloaded += r.End - r.Start
	}
	waiting := st.waitingForIndex()
	reason := st.reason
	if waiting && reason == "" {
		reason = "This is an MP4 with its index at the very end, so it can start once the last part has arrived. The download client has been asked to fetch that part first."
	}
	out := Status{
		Ready:      st.open && st.contiguous() > 0 && !waiting,
		Streamable: st.streamable || st.complete,
		Name:       st.name,
		Size:       st.size,
		SizeKnown:  st.sizeKnown,
		Complete:   st.complete,
		Growing:    st.growing,
		TailFirst:  st.tailFirst,
		Contiguous: st.contiguous(),
		Downloaded: downloaded,
		Progress:   math.Round(st.progress*1e4) / 1e4,
		State:      st.client,
		Reason:     reason,
		Ranges:     [][2]int64{},
		Unsure:     st.unsure,
		Files:      st.files,
		IndexLast:  st.moovAt >= 0,
	}
	if st.growing {
		for _, r := range st.ranges[:min(len(st.ranges), maxRanges)] {
			out.Ranges = append(out.Ranges, [2]int64{r.Start, r.End})
		}
	}
	return out
}

// headers carry the same facts on every read, because a player keeps
// itself up to date from them.
func (st state) headers(h http.Header) {
	flag := func(b bool) string {
		if b {
			return "1"
		}
		return "0"
	}
	h.Set("X-Marrow-Watch-Size", strconv.FormatInt(st.size, 10))
	h.Set("X-Marrow-Watch-Size-Known", flag(st.sizeKnown))
	h.Set("X-Marrow-Watch-Complete", flag(st.complete))
	h.Set("X-Marrow-Watch-Growing", flag(st.growing))
	h.Set("X-Marrow-Watch-Contiguous", strconv.FormatInt(st.contiguous(), 10))
	var parts []string
	if st.growing {
		for _, r := range st.ranges[:min(len(st.ranges), maxRanges)] {
			parts = append(parts, strconv.FormatInt(r.Start, 10)+"-"+strconv.FormatInt(r.End, 10))
		}
	}
	h.Set("X-Marrow-Watch-Ranges", strings.Join(parts, ","))
}

var rangeHeader = regexp.MustCompile(`^bytes=(\d+)-(\d*)$`)

// Stream answers a Range request with bytes that are really on disk. The
// answer may be shorter than asked for and is never more than 8 MiB. When
// the first byte is not here yet it waits a while, then answers 503 with
// the status, which a player takes to mean "ask again".
//
// An error is returned only before anything has been written.
func (s *Service) Stream(w http.ResponseWriter, r *http.Request, id int64, season, episode int) error {
	spec := r.Header.Get("Range")
	if spec == "" {
		spec = "bytes=0-"
	}
	m := rangeHeader.FindStringSubmatch(spec)
	if m == nil {
		return errf(400, "Range must be bytes=start-[end].")
	}
	start, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		return errf(400, "Range must be bytes=start-[end].")
	}
	end := start + maxResponse
	if m[2] != "" {
		last, err := strconv.ParseInt(m[2], 10, 64)
		if err != nil || last < start {
			return errf(400, "Range must be bytes=start-[end].")
		}
		if last-start < maxResponse {
			end = last + 1
		}
	}
	return s.use(r.Context(), id, season, episode, func(t *Target) error {
		return s.serve(w, r, t, start, end)
	})
}

func (s *Service) serve(w http.ResponseWriter, r *http.Request, t *Target, start, end int64) error {
	ctx := r.Context()
	deadline := time.Now().Add(dur(s.Wait, 15*time.Second))
	var st state
	for {
		if err := t.refresh(ctx, false); err != nil {
			return err
		}
		st = t.snapshot()
		if st.complete && st.sizeKnown && start >= st.size {
			st.headers(w.Header())
			w.Header().Set("Content-Range", "bytes */"+strconv.FormatInt(st.size, 10))
			writeStatus(w, http.StatusRequestedRangeNotSatisfiable, st.status())
			return nil
		}
		if st.open {
			if run := st.availableFrom(start); run > start {
				end = min(end, run)
				break
			}
		}
		if !time.Now().Before(deadline) {
			st.headers(w.Header())
			w.Header().Set("Retry-After", "1")
			writeStatus(w, http.StatusServiceUnavailable, st.status())
			return nil
		}
		select {
		case <-ctx.Done():
			return nil // the caller has gone: stop waiting at once
		case <-time.After(dur(s.Poll, 500*time.Millisecond)):
		}
	}

	// The first chunk is read before the headers go out, so a file that
	// has been closed under us can still be answered properly.
	buf := make([]byte, min(chunkSize, end-start))
	n, err := t.pread(st, buf, start)
	if errors.Is(err, errDead) {
		return errDead
	}
	if n == 0 {
		st.headers(w.Header())
		w.Header().Set("Retry-After", "1")
		writeStatus(w, http.StatusServiceUnavailable, st.status())
		return nil
	}
	total := "*"
	if st.sizeKnown {
		total = strconv.FormatInt(st.size, 10)
	}
	h := w.Header()
	st.headers(h)
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Length", strconv.FormatInt(end-start, 10))
	h.Set("Content-Range", "bytes "+strconv.FormatInt(start, 10)+"-"+strconv.FormatInt(end-1, 10)+"/"+total)
	w.WriteHeader(http.StatusPartialContent)
	pos := start
	for {
		// No lock is held here: a slow player must not hold up a refresh
		// or the closing of the file.
		if _, err := w.Write(buf[:n]); err != nil {
			return nil
		}
		pos += int64(n)
		if pos >= end {
			return nil
		}
		t.touch()
		n, _ = t.pread(st, buf[:min(int64(len(buf)), end-pos)], pos)
		if n == 0 {
			return nil // cut short: the player asks again from where it got to
		}
	}
}

func writeStatus(w http.ResponseWriter, code int, st Status) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(st)
}
