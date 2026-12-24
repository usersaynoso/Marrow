package player

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// A repackaging can begin part-way through a file, so that resuming does not
// wait for everything before it. The playlist still shows the times of the
// whole file: what was skipped is listed as gaps, which players know hold
// nothing, so subtitles and the seek bar stay right.

// gapSeconds is the length of one gap entry.
const gapSeconds = 6

// firstTime reads the time in the file, in seconds, at which a session's
// first segment begins. ffmpeg can only cut at a keyframe, so it is usually a
// little before the time asked for. lead is how much sound comes before the
// first picture, which ffmpeg leaves out of the segment's stated length.
func (s *Service) firstTime(ctx context.Context, dir string) (first, lead float64, err error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	src := "concat:" + filepath.Join(dir, "init.mp4") + "|" + filepath.Join(dir, "seg00000.m4s")
	out, err := exec.CommandContext(ctx, s.FFprobe, "-v", "error", "-show_entries", "packet=stream_index,pts_time", "-of", "csv=p=0", src).Output()
	if err != nil {
		return 0, 0, err
	}
	first = math.Inf(1)
	seen := map[string]float64{}
	for sc := bufio.NewScanner(bytes.NewReader(out)); sc.Scan(); {
		p := strings.Split(sc.Text(), ",")
		if len(p) < 2 {
			continue
		}
		if _, ok := seen[p[0]]; ok {
			continue
		}
		if t, err := strconv.ParseFloat(p[1], 64); err == nil {
			seen[p[0]] = t
			first = math.Min(first, t)
		}
	}
	if math.IsInf(first, 1) {
		return 0, 0, errors.New("the first segment has no times")
	}
	first = math.Max(0, first)
	if video, ok := seen["0"]; ok { // the picture is always mapped first
		lead = math.Max(0, video-first)
	}
	return first, lead, nil
}

// reached is how far into the file a session has repackaged, in seconds.
func (se *session) reached() float64 {
	b, err := os.ReadFile(filepath.Join(se.dir, "index.m3u8"))
	if err != nil {
		return 0
	}
	t := se.start + se.lead
	for sc := bufio.NewScanner(bytes.NewReader(b)); sc.Scan(); {
		if v, ok := strings.CutPrefix(sc.Text(), "#EXTINF:"); ok {
			d, _ := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(v), ","), 64)
			t += d
		}
	}
	return t
}

// HLSReached is how far into the file a session can be played so far, in
// seconds.
func (s *Service) HLSReached(id string) float64 {
	s.mu.Lock()
	se, ok := s.sessions[id]
	s.mu.Unlock()
	if !ok {
		return 0
	}
	return se.reached()
}

// covers reports whether a session can play from a time straight away.
func (se *session) covers(at float64) bool {
	if at <= 0 {
		return se.start == 0
	}
	return se.start <= at && se.reached() > at
}

// withGap turns ffmpeg's playlist for a session that began part-way into one
// for the whole file, by listing the missing beginning as gaps.
func withGap(playlist []byte, start, lead float64) []byte {
	var out bytes.Buffer
	done := false
	for sc := bufio.NewScanner(bytes.NewReader(playlist)); sc.Scan(); {
		line := sc.Text()
		if strings.HasPrefix(line, "#EXT-X-VERSION:") {
			line = "#EXT-X-VERSION:8"
		}
		if v, ok := strings.CutPrefix(line, "#EXT-X-TARGETDURATION:"); ok {
			n, _ := strconv.Atoi(strings.TrimSpace(v))
			line = fmt.Sprintf("#EXT-X-TARGETDURATION:%d", max(n+int(math.Ceil(lead)), gapSeconds))
		}
		if !done && strings.HasPrefix(line, "#EXTINF:") {
			done = true
			for left := start; left > 0.0005; left -= gapSeconds {
				fmt.Fprintf(&out, "#EXT-X-GAP\n#EXTINF:%.6f,\ngap.m4s\n", math.Min(left, gapSeconds))
			}
			d, _ := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(strings.TrimPrefix(line, "#EXTINF:")), ","), 64)
			line = fmt.Sprintf("#EXTINF:%.6f,", d+lead)
		}
		out.WriteString(line)
		out.WriteByte('\n')
	}
	return out.Bytes()
}
