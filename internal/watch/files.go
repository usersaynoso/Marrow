package watch

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/usersaynoso/marrow/internal/download"
)

// Range is a run of bytes that is on disk: [Start, End).
type Range struct{ Start, End int64 }

const (
	chunkSize   = 256 << 10
	maxResponse = 8 << 20
	// Kept back inside each edge of a run in a part-written file: the
	// filesystem counts a whole block as data once any of it is written.
	edgeTrim  = 1 << 20
	maxRanges = 64
	// A hole map is only trusted on a filesystem whose blocks are this
	// small: a missing article is several times bigger, so it must leave
	// a hole.
	maxHoleBlock = 128 << 10
	rarReadMax   = 64 << 10
)

func mergeRanges(in []Range) []Range {
	var rs []Range
	for _, r := range in {
		if r.End > r.Start {
			rs = append(rs, r)
		}
	}
	slices.SortFunc(rs, func(a, b Range) int {
		if a.Start != b.Start {
			if a.Start < b.Start {
				return -1
			}
			return 1
		}
		return 0
	})
	var out []Range
	for _, r := range rs {
		if n := len(out); n > 0 && r.Start <= out[n-1].End {
			out[n-1].End = max(out[n-1].End, r.End)
		} else {
			out = append(out, r)
		}
	}
	return out
}

// availableFrom is the end of the run holding offset, or -1 when that byte
// is not on disk.
func (st *state) availableFrom(offset int64) int64 {
	for _, r := range st.ranges {
		if r.Start <= offset && offset < r.End {
			return r.End
		}
	}
	return -1
}

// contiguous is how many bytes are here from the start without a gap.
func (st *state) contiguous() int64 {
	if len(st.ranges) > 0 && st.ranges[0].Start == 0 {
		return st.ranges[0].End
	}
	return 0
}

// waitingForIndex: an MP4 with its index at the end cannot start until
// that end is here.
func (st *state) waitingForIndex() bool {
	return st.moovAt >= 0 && !st.complete && st.availableFrom(st.moovAt) < st.size
}

// ---- choosing the video

var (
	videoExts = map[string]bool{".mkv": true, ".mp4": true, ".m4v": true, ".avi": true, ".ts": true, ".m2ts": true,
		".mov": true, ".webm": true, ".wmv": true, ".mpg": true, ".mpeg": true}
	skipWords   = regexp.MustCompile(`(?i)(^|[\W_])(sample|trailer|featurette)([\W_]|$)`)
	notVideoExt = regexp.MustCompile(`(?i)\.(par2|rar|r\d\d|nfo|sfv|nzb|jpg|png|txt)$`)
)

func baseName(name string) string {
	return path.Base(strings.ReplaceAll(name, `\`, "/"))
}

func isVideo(name string) bool {
	b := baseName(name)
	return videoExts[strings.ToLower(path.Ext(b))] && !skipWords.MatchString(b)
}

// severalEpisodes is a file holding more than one: S01E01E02, S01E01-03.
var severalEpisodes = regexp.MustCompile(`(?i)s(\d+)[ ._-]?(e\d+(?:[ ._-]?e\d+|-e?\d{1,2}\b)+)`)
var episodePart = regexp.MustCompile(`(-?)[ ._e-]*(\d+)`)

func amongSeveral(name string, season, episode int) bool {
	m := severalEpisodes.FindStringSubmatch(name)
	if m == nil {
		return false
	}
	if s, _ := strconv.Atoi(m[1]); s != season {
		return false
	}
	prev := episode + 1
	for _, p := range episodePart.FindAllStringSubmatch(strings.ToLower(m[2]), -1) {
		n, _ := strconv.Atoi(p[2])
		if n == episode || (p[1] == "-" && prev < episode && episode < n) {
			return true
		}
		prev = n
	}
	return false
}

// anyEpisode is a name that says which episode it is, whichever that may be.
var anyEpisode = regexp.MustCompile(`(?i)(s\d+[ ._-]?e\d+|(^|\D)\d{1,2}x\d{1,3}(\D|$))`)

func namesEpisode(name string) bool { return anyEpisode.MatchString(baseName(name)) }

func episodeMatch(name string, season, episode int) bool {
	if season < 0 || episode < 0 {
		return false
	}
	s, e := strconv.Itoa(season), strconv.Itoa(episode)
	b := baseName(name)
	for _, p := range []string{`(?i)s0*` + s + `[ ._-]?e0*` + e + `(\D|$)`, `(?i)(^|\D)0*` + s + `x0*` + e + `(\D|$)`} {
		if regexp.MustCompile(p).MatchString(b) {
			return true
		}
	}
	return amongSeveral(b, season, episode)
}

type candidate struct {
	name string
	size int64
	n    int // the caller's own index for it
}

// pick chooses the named episode's file if there is one, else the biggest
// video, leaving out samples and trailers.
func pick(files []candidate, season, episode int) (candidate, bool) {
	var best candidate
	found := false
	for _, f := range files {
		if !isVideo(f.name) {
			continue
		}
		if episodeMatch(f.name, season, episode) {
			return f, true
		}
		if !found || f.size > best.size {
			best, found = f, true
		}
	}
	return best, found
}

// choose picks the video as pick does, but never a different episode from the
// one asked for. When it cannot tell which file is that episode it chooses
// none, and says so in st with the names there are, so that somebody can
// choose for it (see Service.Choose).
func (t *Target) choose(st *state, files []candidate) (candidate, bool) {
	var names []string
	for _, f := range files {
		if isVideo(f.name) {
			names = append(names, baseName(f.name))
		}
	}
	slices.Sort(names)
	if by := t.svc.chosenFile(t.key); by != "" {
		for _, f := range files {
			if isVideo(f.name) && baseName(f.name) == by {
				st.byHand, st.files = true, names
				return f, true
			}
		}
	}
	c, ok := pick(files, t.key.season, t.key.episode)
	if !ok || t.key.season < 0 || t.key.episode < 0 || episodeMatch(c.name, t.key.season, t.key.episode) {
		return c, ok
	}
	// A download for one episode often has a name that says nothing, and
	// its biggest video is the one. It is another matter in a pack, or when
	// the biggest is plainly some other episode.
	if st.pack || (len(names) > 1 && namesEpisode(c.name)) {
		t.cannotTell(st, names)
		return candidate{}, false
	}
	return c, true
}

func (t *Target) cannotTell(st *state, names []string) {
	st.unsure, st.files = true, names
	st.reason = "Marrow could not tell which file in this download is " + t.key.episodeName() + "."
}

func (k key) episodeName() string { return fmt.Sprintf("S%02dE%02d", k.season, k.episode) }

// sniffVideo says what kind of video a file's first bytes make it (".mkv",
// ".mp4", ".avi", ".ts"), for releases whose files have random names.
func sniffVideo(p string) string {
	f, err := openRegular(p)
	if err != nil {
		return ""
	}
	defer f.Close()
	head := make([]byte, 400)
	n, _ := io.ReadFull(f, head)
	head = head[:n]
	has := func(off int, magic string) bool {
		return len(head) >= off+len(magic) && string(head[off:off+len(magic)]) == magic
	}
	switch {
	case has(0, "\x1a\x45\xdf\xa3"):
		return ".mkv"
	case has(4, "ftyp"):
		return ".mp4"
	case has(0, "RIFF"):
		return ".avi"
	case len(head) >= 377 && head[0] == 0x47 && head[188] == 0x47 && head[376] == 0x47:
		return ".ts" // MPEG transport stream: a sync byte every 188 bytes
	}
	return ""
}

// ---- paths

var errOutside = errors.New("that file is outside the download's own folder")

// local turns a path as the download client sees it into one Marrow can
// open, through that client's path mappings.
func local(p string, cl *Client) string {
	if p == "" {
		return ""
	}
	var maps [][2]string
	if cl != nil {
		maps = cl.Mappings
	}
	return filepath.FromSlash(download.MapPath(p, maps))
}

// safeJoin joins a file name that came from a torrent, an NZB or a RAR
// header to the folder it belongs in. Such names cannot be trusted: "..",
// absolute paths and links that lead out of the folder are all refused.
// The path returned has its links resolved.
func safeJoin(root, rel string) (string, error) {
	if root == "" || rel == "" {
		return "", errOutside
	}
	for _, part := range strings.FieldsFunc(rel, func(r rune) bool { return r == '/' || r == '\\' }) {
		if part == ".." {
			return "", errOutside
		}
	}
	rel = filepath.FromSlash(rel)
	if !filepath.IsLocal(rel) {
		return "", errOutside
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(filepath.Join(root, rel))
	if err != nil {
		return "", err
	}
	if !inside(realRoot, real) {
		return "", errOutside
	}
	return real, nil
}

func inside(root, p string) bool {
	root = filepath.Clean(root)
	p = filepath.Clean(p)
	if p == root {
		return true
	}
	if !strings.HasSuffix(root, string(filepath.Separator)) {
		root += string(filepath.Separator)
	}
	return strings.HasPrefix(p, root)
}

// openRegular opens a file for reading, refusing anything that is not a
// plain file, and a link swapped in after the path was checked.
func openRegular(p string) (*os.File, error) {
	before, err := os.Lstat(p)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, errOutside
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	after, err := f.Stat()
	if err != nil || !os.SameFile(before, after) {
		f.Close()
		return nil, errOutside
	}
	return f, nil
}

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

func isFile(p string) bool {
	fi, err := os.Lstat(p)
	return err == nil && fi.Mode().IsRegular()
}

// videosUnder lists the plain files beneath root. Links are not followed.
func videosUnder(root string) []candidate {
	var out []candidate
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if fi, err := d.Info(); err == nil {
			out = append(out, candidate{name: p, size: fi.Size()})
		}
		return nil
	})
	return out
}

// findFinished finds the video in a finished download: the path itself
// when it is a file, otherwise the best video beneath it.
func (t *Target) findFinished(st *state, p string) (file, name string) {
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", ""
	}
	if isFile(real) {
		return real, filepath.Base(real)
	}
	if c, ok := t.choose(st, videosUnder(real)); ok {
		return c.name, filepath.Base(c.name)
	}
	return "", ""
}

// seen reports which of the folders exists as Marrow sees it, to tell "not
// started yet" from "Marrow has not been given that folder".
func cannotSee(clientName, clientPath string) string {
	return "Marrow cannot see " + clientName + "'s download folder " + clientPath +
		". Share that folder with Marrow, or add a path mapping for it under Settings > Download clients. Until then this can only be watched once it has finished."
}

func hasAnyPrefix(s string, prefixes ...string) bool {
	s = strings.ToLower(s)
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}
