package watch

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"
)

// Feed sends the video as one unbroken response, for a reader that cannot
// ask again by itself: a browser's own video element, or ffmpeg. Where
// Stream stops at the first byte that has not arrived, Feed holds the
// connection open and carries on when it does. It ends at the end of the
// file, when the reader goes away, or when the download can no longer be
// vouched for.
//
// started reports whether anything has been sent. After that an error can
// only be shown by cutting the connection, which the caller must do: a clean
// end would look like the end of the film.
func (s *Service) Feed(w http.ResponseWriter, r *http.Request, id int64, season, episode int) (started bool, err error) {
	f := &feed{svc: s, w: w, r: r, end: -1}
	if spec := r.Header.Get("Range"); spec != "" {
		m := rangeHeader.FindStringSubmatch(spec)
		if m == nil {
			return false, errf(400, "Range must be bytes=start-[end].")
		}
		f.ranged = true
		if f.pos, err = strconv.ParseInt(m[1], 10, 64); err != nil {
			return false, errf(400, "Range must be bytes=start-[end].")
		}
		if m[2] != "" {
			last, err := strconv.ParseInt(m[2], 10, 64)
			if err != nil || last < f.pos {
				return false, errf(400, "Range must be bytes=start-[end].")
			}
			f.end = last + 1
		}
	}
	for {
		// The target is found once and then held, not looked up for every
		// chunk: an imported download may be cleared from the queue while
		// its file is still being read.
		err := s.use(r.Context(), id, season, episode, f.run)
		if r.Context().Err() != nil {
			return f.started, nil
		}
		// 503 here is "closed under us twice running": find it afresh.
		var we *Error
		if errors.As(err, &we) && we.Code == 503 && f.pause() {
			continue
		}
		return f.started, err
	}
}

type feed struct {
	svc     *Service
	w       http.ResponseWriter
	r       *http.Request
	pos     int64 // the next byte to send
	end     int64 // where the reader asked to stop, or -1 for the end of the file
	ranged  bool
	size    int64 // the size promised in the headers, or 0
	started bool
	buf     []byte
}

// pause waits before looking again, and is false when the reader has gone.
func (f *feed) pause() bool {
	select {
	case <-f.r.Context().Done():
		return false
	case <-time.After(dur(f.svc.Poll, 500*time.Millisecond)):
		return true
	}
}

func (f *feed) run(t *Target) error {
	ctx := f.r.Context()
	for {
		if err := t.refresh(ctx, false); err != nil {
			var we *Error
			if errors.Is(err, errDead) || errors.Is(err, context.Canceled) {
				return err
			}
			if errors.As(err, &we) && we.Code < 500 {
				return err // cancelled, or its client was removed
			}
			// Anything else (a busy database, a client restarting) passes.
			if !f.pause() {
				return nil
			}
			continue
		}
		st := t.snapshot()
		if f.size > 0 && st.sizeKnown && st.size != f.size {
			return errf(409, "The file changed while it was being watched.")
		}
		if !f.started && !st.streamable && !st.complete {
			return errf(409, "%s", st.reason)
		}
		if st.open && !f.started {
			done, err := f.begin(&st)
			if err != nil || done {
				return err
			}
		}
		if f.end >= 0 && f.pos >= f.end {
			return nil
		}
		if st.open && st.complete && st.sizeKnown && f.pos >= st.size {
			return nil
		}
		run := st.availableFrom(f.pos)
		if !st.open || run <= f.pos {
			if !f.pause() {
				return nil
			}
			continue
		}
		if f.end >= 0 {
			run = min(run, f.end)
		}
		if gone, err := f.send(t, st, run); gone || err != nil {
			return err
		}
	}
}

// begin sends the headers, once enough is known to send true ones. done is
// true when there is nothing to follow them.
func (f *feed) begin(st *state) (done bool, err error) {
	h := f.w.Header()
	if !st.sizeKnown {
		if f.pos > 0 {
			return false, errf(416, "The size of this file is not known yet, so it can only be read from the start.")
		}
		if st.availableFrom(0) <= 0 {
			return false, nil // the size may well be known by the time there is something to send
		}
		h.Set("Cache-Control", "no-store")
		f.end = -1
		f.w.WriteHeader(http.StatusOK)
		f.started = true
		return false, nil
	}
	if f.pos >= st.size {
		h.Set("Content-Range", "bytes */"+strconv.FormatInt(st.size, 10))
		return false, errf(416, "That is past the end of the file.")
	}
	f.size = st.size
	end := st.size
	if f.end >= 0 {
		end = min(end, f.end)
	}
	f.end = end
	h.Set("Cache-Control", "no-store")
	h.Set("Accept-Ranges", "bytes")
	h.Set("Content-Length", strconv.FormatInt(end-f.pos, 10))
	code := http.StatusOK
	if f.ranged {
		code = http.StatusPartialContent
		h.Set("Content-Range", "bytes "+strconv.FormatInt(f.pos, 10)+"-"+strconv.FormatInt(end-1, 10)+"/"+strconv.FormatInt(st.size, 10))
	}
	f.w.WriteHeader(code)
	f.started = true
	_ = http.NewResponseController(f.w).Flush()
	return f.r.Method == http.MethodHead, nil
}

// send writes what is on disk up to run. gone means the reader has left.
func (f *feed) send(t *Target, st state, run int64) (gone bool, err error) {
	if f.buf == nil {
		f.buf = make([]byte, chunkSize)
	}
	for f.pos < run {
		n, err := t.pread(st, f.buf[:min(int64(len(f.buf)), run-f.pos)], f.pos)
		if errors.Is(err, errDead) {
			return false, errDead
		}
		if n == 0 {
			// On the list but not readable: look again shortly.
			return !f.pause(), nil
		}
		if _, err := f.w.Write(f.buf[:n]); err != nil {
			return true, nil
		}
		f.pos += int64(n)
		if !t.touch() {
			return false, errDead
		}
	}
	_ = http.NewResponseController(f.w).Flush()
	return false, nil
}
