package watch

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/usersaynoso/marrow/internal/download"
)

// loadUsenet reads an NZBGet job. The video turns up in one of three ways:
//
//  1. In RAR volumes that DirectUnpack is unpacking as they arrive: the
//     video grows from its start inside an "_unpack" folder.
//  2. In RAR volumes that merely store it: each finished volume holds an
//     exact slice of the video, so its end can be served before unpacking
//     gets there.
//  3. Not in RAR at all: with DirectWrite, NZBGet makes the file at its
//     full size and fills it in, in no particular order.
func (t *Target) loadUsenet(ctx context.Context, st *state, row *Row, cl *Client, c download.UsenetWatcher) error {
	st.tailFirst = false
	job, err := c.WatchUsenet(ctx, row.ClientItemID)
	gone := errors.Is(err, download.ErrGone)
	if err != nil && !gone {
		st.reason = "Marrow could not ask " + cl.Name + ": " + err.Error()
		return nil
	}
	if gone || !job.Queued {
		// Out of the queue. It is whole only if it succeeded: a job that
		// was deleted or failed leaves a file with holes in it.
		row = t.latest(ctx, row)
		ok := row.finished()
		if job != nil {
			st.client = job.Status
			ok = ok || strings.HasPrefix(strings.ToUpper(job.Status), "SUCCESS")
		}
		if !ok {
			t.forget(st)
			return errf(404, "%s no longer has that download.", cl.Name)
		}
		if st.open {
			st.complete, st.growing = true, true
			if job != nil {
				t.checkAgainstFinal(st, local(job.FinalDir, cl))
			}
			return nil
		}
		if job != nil {
			if p, name := t.findFinished(st, local(job.FinalDir, cl)); p != "" {
				st.path, st.name = p, name
				st.complete, st.growing, st.progress = true, true, 1
				return nil
			}
		}
		return t.loadFinished(ctx, st, row, cl)
	}

	st.jobName, st.client = job.Name, job.Status
	if job.Size > 0 {
		st.progress = 1 - float64(job.Left)/float64(job.Size)
	}
	if !st.sizeKnown && job.Size > st.size {
		st.size = job.Size
	}
	st.growing = true
	dest := local(job.DestDir, cl)
	if st.path == "" || st.directWrite {
		t.findDirectWrite(st, job, dest)
	}
	if st.path == "" && !st.unsure {
		t.findUnpack(st, job, dest, local(job.FinalDir, cl), cl)
	}
	st.volumes = nil
	if st.path != "" && !st.directWrite {
		t.mapVolumes(st, job, dest)
	}
	return nil
}

// checkAgainstFinal guards against a file that was abandoned: if unpacking
// failed and NZBGet started again, the file held open is a dead end, and
// the real one in the final folder has a different length.
func (t *Target) checkAgainstFinal(st *state, finalDir string) {
	if finalDir == "" || st.name == "" {
		return
	}
	t.files.RLock()
	f := t.osf
	var have os.FileInfo
	if f != nil {
		have, _ = f.Stat()
	}
	t.files.RUnlock()
	if have == nil {
		return
	}
	for _, c := range videosUnder(finalDir) {
		if filepath.Base(c.name) != st.name || c.size == have.Size() {
			continue
		}
		if fi, err := os.Stat(c.name); err == nil && !os.SameFile(fi, have) {
			t.closeFiles()
			st.open, st.path, st.volumes = false, c.name, nil
		}
		return
	}
}

// findDirectWrite handles a release that is not in RAR volumes: NZBGet
// writes the video straight into "<file id>.out.tmp" in the job's folder,
// and gives it its real name once that file is done.
func (t *Target) findDirectWrite(st *state, job *download.UsenetJob, dest string) {
	if !st.directWrite {
		var cands []candidate
		for i, f := range job.Files {
			cands = append(cands, candidate{name: f.Name, size: f.Size, n: i})
		}
		chosen, ok := t.choose(st, cands)
		name := chosen.name
		if st.unsure {
			// NZBGet's list leaves out the files it has finished.
			if p := t.finishedEpisode(job, dest); p != "" {
				st.path, st.name = p, filepath.Base(p)
				st.complete, st.unsure, st.files, st.reason = true, false, nil, ""
			}
			return
		}
		if !ok && isDir(dest) {
			chosen, name, ok = t.sniffObfuscated(st, job, dest)
		}
		if !ok || !isDir(dest) {
			return
		}
		f := job.Files[chosen.n]
		for _, cand := range []string{strconv.FormatInt(f.ID, 10) + ".out.tmp", f.Name} {
			p, err := safeJoin(dest, cand)
			if err != nil || !isFile(p) {
				continue
			}
			st.path, st.name, st.nzbName = p, baseName(name), f.Name
			st.nzbFileID, st.directWrite = f.ID, true
			break
		}
		if !st.directWrite {
			st.reason = "NZBGet has not started writing the video yet."
			return
		}
	}
	var f *download.UsenetFile
	for i := range job.Files {
		if job.Files[i].ID == st.nzbFileID {
			f = &job.Files[i]
		}
	}
	renamed := false
	if strings.HasSuffix(st.path, ".out.tmp") && !isFile(st.path) {
		if p, err := safeJoin(dest, st.nzbName); err == nil && isFile(p) {
			renamed = true
		}
	}
	if (len(job.Files) > 0 && f == nil) || renamed || (f != nil && f.Remaining <= 0) {
		// NZBGet has finished this file (repair may still be going).
		st.complete, st.reason = true, ""
		return
	}
	if f == nil {
		return // an empty answer: change nothing
	}
	st.nzbSize, st.nzbLeft = f.Size, f.Remaining
	st.nzbDone = f.Size - f.Remaining
	if f.Size > 0 {
		st.progress = float64(st.nzbDone) / float64(f.Size)
	}
	if f.Paused {
		st.reason = "NZBGet has this download paused."
	}
}

// finishedEpisode finds the episode asked for among the files NZBGet has
// already written and named, in a job that is still going.
func (t *Target) finishedEpisode(job *download.UsenetJob, dest string) string {
	entries, err := os.ReadDir(dest)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		coming := slices.ContainsFunc(job.Files, func(f download.UsenetFile) bool { return f.Name == e.Name() })
		if coming || !isVideo(e.Name()) || !episodeMatch(e.Name(), t.key.season, t.key.episode) {
			continue
		}
		if p, err := safeJoin(dest, e.Name()); err == nil && isFile(p) {
			return p
		}
	}
	return ""
}

// sniffObfuscated handles releases whose files have random names and no
// extension: it looks inside the biggest few (not par2 or RAR) for the
// first bytes of a video.
func (t *Target) sniffObfuscated(st *state, job *download.UsenetJob, dest string) (candidate, string, bool) {
	var cands []candidate
	for i, f := range job.Files {
		if !notVideoExt.MatchString(f.Name) {
			cands = append(cands, candidate{name: f.Name, size: f.Size, n: i})
		}
	}
	slices.SortStableFunc(cands, func(a, b candidate) int {
		switch {
		case a.size > b.size:
			return -1
		case a.size < b.size:
			return 1
		}
		return 0
	})
	for _, c := range cands[:min(len(cands), 3)] {
		f := job.Files[c.n]
		for _, cand := range []string{strconv.FormatInt(f.ID, 10) + ".out.tmp", f.Name} {
			p, err := safeJoin(dest, cand)
			if err != nil || !isFile(p) {
				continue
			}
			if ext := sniffVideo(p); ext != "" {
				if st.pack && t.key.season >= 0 {
					t.cannotTell(st, nil) // random names: it could be any of them
					return candidate{}, "", false
				}
				// A name a player can read: the job's, with the kind
				// of video the bytes say it is.
				name := st.jobName
				if name == "" {
					name = baseName(f.Name)
				}
				return c, name + ext, true
			}
		}
	}
	if len(cands) > 0 {
		st.reason = "The download is just starting. It can be watched once its first part has arrived."
	}
	return candidate{}, "", false
}

// findUnpack looks for the video DirectUnpack is writing. Its "_unpack"
// folder is in the job's own folder or, when NZBGet has a separate folder
// for unfinished downloads, in the final one.
func (t *Target) findUnpack(st *state, job *download.UsenetJob, dest, finalDir string, cl *Client) {
	if dest == "" || !isDir(dest) {
		// NZBGet makes a job's folder when it first writes to it. If the
		// folder above is missing too, Marrow has not been given it.
		if dest != "" && !isDir(filepath.Dir(dest)) {
			st.streamable = false
			st.reason = cannotSee(cl.Name, job.DestDir)
			return
		}
		st.reason = "NZBGet has not started writing this download yet."
		return
	}
	var found []candidate
	for _, d := range []string{dest, finalDir} {
		if d == "" || !isDir(d) {
			continue
		}
		if root, err := safeJoin(d, "_unpack"); err == nil && isDir(root) {
			found = append(found, videosUnder(root)...)
		}
	}
	c, ok := t.choose(st, found)
	if st.unsure && slices.ContainsFunc(found, func(f candidate) bool { return namesEpisode(f.name) }) {
		// The files say which episodes they are, and this one is not
		// among them so far.
		st.unsure, st.files = false, nil
		st.reason = "NZBGet has not unpacked " + t.key.episodeName() + " yet."
		return
	}
	if st.unsure {
		return
	}
	if ok {
		st.path, st.name, st.reason = c.name, filepath.Base(c.name), ""
		return
	}
	loose := false
	if entries, err := os.ReadDir(dest); err == nil {
		for _, e := range entries {
			if isVideo(e.Name()) {
				loose = true
			}
		}
	}
	if loose {
		st.streamable = false
		st.reason = "This release is not packed in RAR volumes, so it can only be watched once it has finished."
		return
	}
	st.reason = "NZBGet has not started unpacking yet. It begins once the first part has arrived."
}

// mapVolumes serves the end of the video early. DirectUnpack writes from
// the start, so the end (where an MP4 keeps its index and an MKV its seek
// table) would only appear last. Releases are stored in their volumes, not
// compressed, so each finished volume already holds its slice byte for
// byte. This is only done when every header agrees on one layout;
// otherwise the unpacked file is served alone.
func (t *Target) mapVolumes(st *state, job *download.UsenetJob, dest string) {
	if dest == "" || !isDir(dest) {
		return
	}
	unfinished := map[string]bool{}
	names := map[string]bool{}
	for _, f := range job.Files {
		if f.Remaining > 0 {
			unfinished[f.Name] = true
		}
		names[f.Name] = true
	}
	if entries, err := os.ReadDir(dest); err == nil {
		for _, e := range entries {
			names[e.Name()] = true
		}
	}
	sets := map[string]map[int]string{}
	for n := range names {
		if n != filepath.Base(n) || strings.ContainsAny(n, `/\`) {
			continue // a volume lives in the job's folder itself
		}
		m := download.RARVolume.FindStringSubmatch(n)
		if m == nil {
			continue
		}
		k, err := strconv.Atoi(m[2])
		if err != nil || k < 1 || k > 100000 {
			continue
		}
		set := strings.ToLower(m[1])
		if sets[set] == nil {
			sets[set] = map[int]string{}
		}
		sets[set][k] = n
	}
	type vol struct {
		path string
		h    *rarHead
	}
	setNames := make([]string, 0, len(sets))
	for s := range sets {
		setNames = append(setNames, s)
	}
	slices.Sort(setNames)
	for _, s := range setNames {
		numbers := sets[s]
		last := 0
		for k := range numbers {
			last = max(last, k)
		}
		if last < 2 {
			continue
		}
		heads := map[int]vol{}
		mismatch := false
		for k, n := range numbers {
			if unfinished[n] {
				continue
			}
			p, err := safeJoin(dest, n)
			if err != nil || !isFile(p) {
				continue
			}
			if h := t.rarHeadOf(p); h != nil {
				heads[k] = vol{p, h}
				mismatch = mismatch || h.name != st.name
			}
		}
		if len(heads) == 0 || mismatch {
			continue // some other file's volumes
		}
		first, ok := heads[1]
		if !ok {
			return
		}
		total := first.h.unpacked
		var middle int64 = -1
		for k, v := range heads {
			if !v.h.stored || v.h.unpacked != total {
				return
			}
			if k > 1 && k < last {
				if middle >= 0 && middle != v.h.size {
					return
				}
				middle = v.h.size
			}
		}
		if total <= 0 || first.h.size <= 0 || first.h.size > total {
			return
		}
		starts := map[int]int64{}
		if v, ok := heads[last]; ok {
			tail := v.h.size
			if middle >= 0 && first.h.size+int64(last-2)*middle+tail != total {
				return
			}
			if tail > total {
				return
			}
			starts[last] = total - tail
		}
		if middle > 0 {
			rest := total - first.h.size - int64(last-2)*middle
			if rest > 0 && rest <= middle {
				for k := range heads {
					if k > 1 && k < last {
						starts[k] = first.h.size + int64(k-2)*middle
					}
				}
			}
		}
		var vols []volume
		for k, start := range starts {
			v := heads[k]
			if start < 0 || start+v.h.size > total {
				return
			}
			vols = append(vols, volume{start: start, end: start + v.h.size, path: v.path, offset: v.h.offset})
		}
		slices.SortFunc(vols, func(a, b volume) int {
			switch {
			case a.start < b.start:
				return -1
			case a.start > b.start:
				return 1
			}
			return 0
		})
		for i := 1; i < len(vols); i++ {
			if vols[i].start < vols[i-1].end {
				return // slices that overlap do not describe one file
			}
		}
		st.size, st.sizeKnown = total, true
		st.volumes = vols
		return
	}
}

func (v volume) String() string { return fmt.Sprintf("%d-%d %s+%d", v.start, v.end, v.path, v.offset) }
