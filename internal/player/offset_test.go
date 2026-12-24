package player

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/usersaynoso/marrow/internal/storage"
)

// long makes a two-minute video with a keyframe every 7.3 seconds, so that
// keyframes and round numbers do not coincide.
func long(t *testing.T, name string, extra ...string) string {
	t.Helper()
	return sample(t, name, append([]string{"-t", "120", "-r", "10", "-g", "73", "-c:a", "aac"}, extra...)...)
}

func TestHLSFromPartWay(t *testing.T) {
	for _, c := range []struct {
		name  string
		extra []string
	}{{"film.mkv", nil}, {"film.ts", []string{"-output_ts_offset", "1000"}}} {
		t.Run(c.name, func(t *testing.T) {
			src := long(t, c.name, c.extra...)
			e := newEnv(t)
			st, _ := os.Stat(src)
			id := e.addFile(t, e.localID(), filepath.ToSlash(src), st.Size())
			sid, start, err := e.svc.HLSStartAt(e.ctx, id, -1, 50)
			if err != nil {
				t.Fatal(err)
			}
			if start <= 25 || start > 50 {
				t.Fatalf("asked for 50, began at %.3f", start)
			}
			se := e.svc.sessions[sid]
			<-se.done
			if r := e.svc.HLSReached(sid); r < 119 || r > 121 {
				t.Errorf("reached %.1f of 120 seconds", r)
			}
			pl := get(t, func(w http.ResponseWriter, r *http.Request) { e.svc.HLSServe(w, r, sid, "index.m3u8") }, "/", nil).Body.String()
			// The gaps and the segments add up to the whole file.
			var gaps, total float64
			gap := false
			for _, l := range strings.Split(pl, "\n") {
				if l == "#EXT-X-GAP" {
					gap = true
				} else if v, ok := strings.CutPrefix(l, "#EXTINF:"); ok {
					d, _ := strconv.ParseFloat(strings.TrimSuffix(v, ","), 64)
					total += d
					if gap {
						gaps += d
					}
					if d > 10 {
						t.Errorf("an entry of %.1f seconds is over the target", d)
					}
				} else if strings.HasSuffix(l, ".m4s") {
					gap = false
				}
			}
			if gaps < start-0.01 || gaps > start+0.01 || total < 119 || total > 121 {
				t.Errorf("gaps %.3f, start %.3f, total %.3f\n%s", gaps, start, total, pl)
			}
			if strings.Index(pl, "#EXT-X-MAP") > strings.Index(pl, "#EXT-X-GAP") || !strings.Contains(pl, "#EXT-X-ENDLIST") || !strings.Contains(pl, "#EXT-X-VERSION:8") {
				t.Errorf("playlist:\n%s", pl)
			}
			// The segments carry the file's own times: hls.js reads nothing else.
			seg, _ := os.ReadFile(filepath.Join(e.svc.CacheDir, sid, "seg00000.m4s"))
			if i := strings.Index(string(seg), "tfdt"); i < 0 || binary.BigEndian.Uint64(seg[i+8:]) == 0 {
				t.Error("the first segment says it begins at zero")
			}
			// What it covers is shared; what it does not needs another session.
			if again, _, _ := e.svc.HLSStartAt(e.ctx, id, -1, 80); again != sid {
				t.Error("a later place started a second session")
			}
			if other, s0, err := e.svc.HLSStartAt(e.ctx, id, -1, 0); other == sid || s0 != 0 || err != nil {
				t.Errorf("from the beginning: %q %f %v", other, s0, err)
			}
			if other, s1, err := e.svc.HLSStartAt(e.ctx, id, -1, 10); err != nil || other == sid || s1 > 10 {
				t.Errorf("an earlier place: %q %f %v", other, s1, err)
			}
			// Past the end still gives something to play.
			if _, s2, err := e.svc.HLSStartAt(e.ctx, id, -1, 5000); err != nil || s2 > 111 {
				t.Errorf("past the end: %f %v", s2, err)
			}
		})
	}
}

// addRemote is addFile for a file on remote storage, which is read slowly.
func (e *env) addRemote(t *testing.T, src string) int64 {
	t.Helper()
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	mem := storage.NewMemory()
	if err := mem.Put(e.ctx, "film.mkv", bytes.NewReader(data), int64(len(data))); err != nil {
		t.Fatal(err)
	}
	res, err := e.db.ExecContext(e.ctx, `INSERT INTO storage_backends (name, kind, enabled, created_at) VALUES ('Bucket', 's3', 1, 1)`)
	if err != nil {
		t.Fatal(err)
	}
	backend, _ := res.LastInsertId()
	e.store.Override(backend, mem)
	return e.addFile(t, backend, "film.mkv", int64(len(data)))
}

// The throttle used for remote files must count from where playback starts.
// ffmpeg 8.0 can instead wait for as long as the skipped part would play.
func TestThrottleFromPartWay(t *testing.T) {
	src := long(t, "film.mkv")
	e := newEnv(t)
	id := e.addRemote(t, src)
	began := time.Now()
	sid, start, err := e.svc.HLSStartAt(e.ctx, id, -1, 60)
	if err != nil {
		t.Fatal(err)
	}
	if start <= 50 || start > 60 {
		t.Errorf("asked for 60, began at %.3f", start)
	}
	if e.svc.stalls.Load() {
		t.Error("a throttled start part-way through waited for the part it skipped")
	}
	se := e.svc.sessions[sid]
	if !slices.Contains(se.cmd.Args, "-readrate") {
		t.Errorf("the throttle was lost after %s: %v", time.Since(began), se.cmd.Args)
	}
	// A minute is left. Read four times as fast as it plays, that takes 15
	// seconds; without the throttle, no time at all.
	if se.finished() {
		t.Error("the file was read at full speed")
	}
}

// Should an ffmpeg stall all the same, the film still starts where it was
// asked to, and the next one does not wait to find out again.
func TestThrottleThatStalls(t *testing.T) {
	src := long(t, "film.mkv")
	e := newEnv(t)
	id := e.addRemote(t, src)
	real, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(t.TempDir(), "ffmpeg")
	script := "#!/bin/sh\ncase \"$*\" in *-readrate*) exec sleep 60;; esac\nexec '" + real + "' \"$@\"\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	e.svc.FFmpeg, e.svc.patience = fake, 4*time.Second
	e.svc.Log = slog.New(slog.NewTextHandler(&log, nil))
	if _, start, err := e.svc.HLSStartAt(e.ctx, id, -1, 80); err != nil || start <= 70 || start > 80 {
		t.Fatalf("began at %.3f: %v", start, err)
	}
	if !e.svc.stalls.Load() {
		t.Error("the stall was not remembered")
	}
	began := time.Now()
	if _, start, err := e.svc.HLSStartAt(e.ctx, id, -1, 40); err != nil || start <= 30 || start > 40 {
		t.Fatalf("the second began at %.3f: %v", start, err)
	}
	if d := time.Since(began); d >= e.svc.patience {
		t.Errorf("the second start waited %s", d)
	}
	if n := strings.Count(log.String(), "level=WARN"); n != 1 {
		t.Errorf("%d warnings:\n%s", n, log.String())
	}
}

func TestNeighbours(t *testing.T) {
	e := newEnv(t)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := e.db.ExecContext(e.ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO media_items (id, media_type, title, added_at, updated_at) VALUES (1, 'tv', 'Show', 1, 1)`)
	id := 0
	for s := 0; s <= 2; s++ {
		exec(`INSERT INTO seasons (id, media_item_id, season_number) VALUES (?, 1, ?)`, s+1, s)
		for n := 1; n <= 4; n++ {
			id++
			exec(`INSERT INTO episodes (id, media_item_id, season_id, season_number, episode_number, title) VALUES (?, 1, ?, ?, ?, ?)`, id, s+1, s, n, fmt.Sprintf("S%dE%d", s, n))
		}
	}
	// On disk: S00E02, S01E01 and S01E02 in one file, S01E03, S02E02. S01E04
	// is in the trash.
	exec(`INSERT INTO media_files (id, media_item_id, episode_id, storage_key, trashed_at, created_at) VALUES
		(1, 1, 2, 'sp', NULL, 1), (2, 1, 5, 'double', NULL, 1), (3, 1, 6, 'double', NULL, 1), (4, 1, 7, 'three', NULL, 1), (5, 1, 8, 'gone', 5, 1), (6, 1, 10, 'next', NULL, 1)`)
	for file, want := range map[int64][2]int64{1: {0, 0}, 2: {0, 4}, 3: {0, 4}, 4: {3, 6}, 6: {4, 0}} {
		prev, next, err := e.svc.Neighbours(e.ctx, file)
		if err != nil {
			t.Fatal(err)
		}
		got := [2]int64{}
		if prev != nil {
			got[0] = prev.FileID
		}
		if next != nil {
			got[1] = next.FileID
		}
		if got != want {
			t.Errorf("file %d: %v, want %v", file, got, want)
		}
	}
}
