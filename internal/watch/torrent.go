package watch

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/usersaynoso/marrow/internal/download"
)

// loadTorrent reads a torrent's state: which file is the video, where it
// is on disk, and which of its bytes have been downloaded and checked.
func (t *Target) loadTorrent(ctx context.Context, st *state, row *Row, cl *Client, c download.TorrentWatcher) error {
	st.tailFirst, st.growing = true, false
	tw, err := c.WatchTorrent(ctx, row.ClientItemID)
	if errors.Is(err, download.ErrGone) {
		// Gone from the client. Only Marrow's own record can say whether
		// it finished first: a cancelled torrent is never called whole.
		if row = t.latest(ctx, row); row.finished() {
			return t.loadFinished(ctx, st, row, cl)
		}
		t.forget(st)
		return errf(404, "%s no longer has that download.", cl.Name)
	}
	if err != nil {
		st.reason = "Marrow could not ask " + cl.Name + ": " + err.Error()
		return nil
	}
	st.client = tw.State
	if len(tw.Files) == 0 {
		st.reason = cl.Name + " is still fetching the torrent's file list."
		return nil
	}
	if st.fileIndex < 0 {
		var cands []candidate
		for _, f := range tw.Files {
			cands = append(cands, candidate{name: f.Name, size: f.Size, n: f.Index})
		}
		chosen, ok := t.choose(st, cands)
		if st.unsure {
			return nil
		}
		if !ok {
			return errf(404, "That download has no video file.")
		}
		st.fileIndex = chosen.n
	}
	files := slices.Clone(tw.Files)
	slices.SortFunc(files, func(a, b download.TorrentFile) int { return a.Index - b.Index })
	var offset int64
	var f *download.TorrentFile
	for i := range files {
		if files[i].Index == st.fileIndex {
			f = &files[i]
			break
		}
		if files[i].Size < 0 {
			return errf(502, "%s reported a file size that makes no sense.", cl.Name)
		}
		offset += files[i].Size
	}
	if f == nil {
		return errf(404, "The chosen file has gone from the torrent.")
	}
	st.name = baseName(f.Name)
	st.size, st.sizeKnown = f.Size, true
	st.progress = f.Progress
	if st.path == "" {
		st.path = t.locateTorrentFile(st, tw, f, len(files), cl)
	}
	if f.Progress >= 1 && st.path == "" && !st.open && row.finished() {
		// Finished, but not where the client says: Marrow may have
		// moved it already. Look where Marrow knows it to be.
		return t.loadFinished(ctx, st, row, cl)
	}
	if f.Progress >= 1 {
		st.complete = true
		st.ranges = []Range{{0, st.size}}
		return nil
	}
	pieceSize, have, err := c.TorrentPieces(ctx, row.ClientItemID)
	if err != nil || pieceSize <= 0 {
		st.ranges = nil
		st.reason = "Marrow could not ask " + cl.Name + " which pieces have arrived."
		return nil
	}
	st.ranges = pieceRanges(offset, f.Size, pieceSize, have)
	return nil
}

// pieceRanges maps a torrent's finished pieces onto one of its files. The
// file starts offset bytes into the torrent; the ranges are counted from
// the start of the file.
func pieceRanges(offset, size, pieceSize int64, have []bool) []Range {
	if size <= 0 || pieceSize <= 0 || offset < 0 {
		return nil
	}
	first, last := offset/pieceSize, (offset+size-1)/pieceSize
	if n := int64(len(have)) - 1; last > n {
		last = n
	}
	var out []Range
	for i := first; i <= last; i++ {
		if !have[i] {
			continue
		}
		a := max(i*pieceSize, offset) - offset
		b := min((i+1)*pieceSize, offset+size) - offset
		if n := len(out); n > 0 && out[n-1].End == a {
			out[n-1].End = b
		} else {
			out = append(out, Range{a, b})
		}
	}
	return out
}

// locateTorrentFile finds the file on disk: under the folder for
// unfinished downloads, then the save folder, then (for a torrent of one
// file) wherever the client says its content is.
func (t *Target) locateTorrentFile(st *state, tw *download.TorrentWatch, f *download.TorrentFile, count int, cl *Client) string {
	var roots []string
	sawFolder, refused := false, false
	firstClientPath := ""
	for _, base := range []string{tw.DownloadPath, tw.SavePath} {
		if base == "" {
			continue
		}
		if firstClientPath == "" {
			firstClientPath = base
		}
		root := local(base, cl)
		if !isDir(root) {
			continue
		}
		sawFolder = true
		roots = append(roots, root)
		// qBittorrent can add ".!qB" to a file until it is finished.
		for _, name := range []string{f.Name, f.Name + ".!qB"} {
			p, err := safeJoin(root, name)
			if errors.Is(err, errOutside) {
				refused = true
				break
			}
			if err == nil && isFile(p) {
				return p
			}
		}
	}
	if cp := local(tw.ContentPath, cl); cp != "" && count == 1 && !refused {
		for _, root := range roots {
			if rel, err := relInside(root, cp); err == nil {
				if p, err := safeJoin(root, rel); err == nil && isFile(p) {
					return p
				}
			}
		}
	}
	switch {
	case refused:
		st.streamable = false
		st.reason = "This torrent names a file outside its own folder, so Marrow will not open it."
	case !sawFolder && firstClientPath != "":
		st.streamable = false
		st.reason = cannotSee(cl.Name, firstClientPath)
	default:
		st.reason = cl.Name + " has not created the file yet."
	}
	return ""
}

func relInside(root, p string) (string, error) {
	root, p = filepath.Clean(root), filepath.Clean(p)
	if !inside(root, p) || p == root {
		return "", os.ErrNotExist
	}
	return strings.TrimLeft(p[len(root):], string(filepath.Separator)), nil
}
