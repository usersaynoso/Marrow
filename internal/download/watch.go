package download

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Watching a download while it is still arriving needs more from a client
// than adding and removing: which parts are here, where the file is, and a
// way to ask for the start (and the end) first. qBittorrent and NZBGet can
// say; the other clients cannot, so they implement neither interface.

// ErrGone means the client no longer has the download.
var ErrGone = errors.New("the download client no longer has that download")

// TorrentFile is one file of a torrent, in the torrent's own order.
type TorrentFile struct {
	Index    int
	Name     string // relative to the torrent's save folder, slash-separated
	Size     int64
	Progress float64 // 0 to 1
}

// TorrentWatch is what a torrent client knows about one torrent.
type TorrentWatch struct {
	State        string
	Sequential   bool
	FirstLast    bool
	DownloadPath string // where unfinished files are kept, when that differs
	SavePath     string
	ContentPath  string
	Files        []TorrentFile
}

// TorrentWatcher is a torrent client that can say which pieces it has.
type TorrentWatcher interface {
	WatchTorrent(ctx context.Context, id string) (*TorrentWatch, error)
	// TorrentPieces returns the piece size and, for each piece, whether it
	// has been downloaded and checked.
	TorrentPieces(ctx context.Context, id string) (size int64, have []bool, err error)
	// PrepareTorrent asks for the torrent in playing order, with one file
	// (fileIndex, or -1 for none) ahead of the others. Calling it again
	// changes nothing.
	PrepareTorrent(ctx context.Context, id string, fileIndex int) error
}

// UsenetFile is one file of a job that is still downloading.
type UsenetFile struct {
	ID        int64
	Name      string
	Size      int64
	Remaining int64
	Paused    bool
}

// UsenetJob is what a usenet client knows about one job.
type UsenetJob struct {
	ID       int64
	Name     string
	Status   string
	Queued   bool // still in the queue; false once it has moved to the history
	DestDir  string
	FinalDir string // where the job ends up; DirectUnpack may write here early
	Size     int64
	Left     int64
	Files    []UsenetFile // only while queued
}

// UsenetWatcher is a usenet client whose unfinished files can be found.
type UsenetWatcher interface {
	WatchUsenet(ctx context.Context, id string) (*UsenetJob, error)
	// PrepareUsenet moves the job to the front, and the last part of the
	// video ahead of the rest. Calling it again changes nothing.
	PrepareUsenet(ctx context.Context, id string) error
}

// ------------------------------------------------------------ qBittorrent

func (q *qbittorrent) getJSON(ctx context.Context, pathAndQuery string, out any) error {
	body, err := q.call(ctx, func() (*http.Request, error) {
		return http.NewRequestWithContext(ctx, http.MethodGet, q.url+"/api/v2/"+pathAndQuery, nil)
	})
	if err != nil {
		if strings.Contains(err.Error(), "answered 404") {
			return ErrGone
		}
		return err
	}
	if err := json.Unmarshal(body, out); err != nil {
		return errors.New("qBittorrent returned something unexpected")
	}
	return nil
}

func (q *qbittorrent) form(ctx context.Context, action string, form url.Values) error {
	_, err := q.call(ctx, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, q.url+"/api/v2/torrents/"+action, strings.NewReader(form.Encode()))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return req, nil
	})
	return err
}

type qbitInfo struct {
	Hash         string `json:"hash"`
	State        string `json:"state"`
	SeqDL        bool   `json:"seq_dl"`
	FirstLast    bool   `json:"f_l_piece_prio"`
	DownloadPath string `json:"download_path"`
	SavePath     string `json:"save_path"`
	ContentPath  string `json:"content_path"`
}

func (q *qbittorrent) info(ctx context.Context, id string) (*qbitInfo, error) {
	id = strings.ToLower(strings.TrimSpace(id))
	if id == "" {
		// With no hash qBittorrent lists every torrent it has.
		return nil, ErrGone
	}
	var list []qbitInfo
	if err := q.getJSON(ctx, "torrents/info?hashes="+url.QueryEscape(id), &list); err != nil {
		return nil, err
	}
	for i := range list {
		// Only ever the torrent that was asked for.
		if list[i].Hash == "" || strings.EqualFold(list[i].Hash, id) {
			return &list[i], nil
		}
	}
	return nil, ErrGone
}

func (q *qbittorrent) WatchTorrent(ctx context.Context, id string) (*TorrentWatch, error) {
	in, err := q.info(ctx, id)
	if err != nil {
		return nil, err
	}
	out := &TorrentWatch{State: in.State, Sequential: in.SeqDL, FirstLast: in.FirstLast, DownloadPath: in.DownloadPath, SavePath: in.SavePath, ContentPath: in.ContentPath}
	var files []struct {
		Index    *int    `json:"index"`
		Name     string  `json:"name"`
		Size     int64   `json:"size"`
		Progress float64 `json:"progress"`
	}
	if err := q.getJSON(ctx, "torrents/files?hash="+url.QueryEscape(strings.ToLower(id)), &files); err != nil {
		return nil, err
	}
	for i, f := range files {
		// Old versions leave the index out: the list is in torrent order.
		idx := i
		if f.Index != nil {
			idx = *f.Index
		}
		out.Files = append(out.Files, TorrentFile{Index: idx, Name: f.Name, Size: f.Size, Progress: f.Progress})
	}
	return out, nil
}

func (q *qbittorrent) TorrentPieces(ctx context.Context, id string) (int64, []bool, error) {
	h := url.QueryEscape(strings.ToLower(id))
	var props struct {
		PieceSize int64 `json:"piece_size"`
	}
	if err := q.getJSON(ctx, "torrents/properties?hash="+h, &props); err != nil {
		return 0, nil, err
	}
	var states []int
	if err := q.getJSON(ctx, "torrents/pieceStates?hash="+h, &states); err != nil {
		return 0, nil, err
	}
	have := make([]bool, len(states))
	for i, s := range states {
		have[i] = s == 2 // 0 not downloaded, 1 downloading now, 2 downloaded
	}
	return props.PieceSize, have, nil
}

// PrepareTorrent switches on sequential download and first-and-last-piece
// priority. Both are toggles in qBittorrent's API, so each is only sent
// when it is off: sent twice, it would switch itself off again.
func (q *qbittorrent) PrepareTorrent(ctx context.Context, id string, fileIndex int) error {
	in, err := q.info(ctx, id)
	if err != nil {
		return err
	}
	h := strings.ToLower(id)
	if !in.SeqDL {
		if err := q.form(ctx, "toggleSequentialDownload", url.Values{"hashes": {h}}); err != nil {
			return err
		}
	}
	if !in.FirstLast {
		if err := q.form(ctx, "toggleFirstLastPiecePrio", url.Values{"hashes": {h}}); err != nil {
			return err
		}
	}
	if fileIndex >= 0 {
		return q.form(ctx, "filePrio", url.Values{"hash": {h}, "id": {strconv.Itoa(fileIndex)}, "priority": {"7"}})
	}
	return nil
}

// ------------------------------------------------------------------ NZBGet

// RARVolume matches one volume of a multi-part RAR set: name.part03.rar.
var RARVolume = regexp.MustCompile(`(?i)^(.*)\.part(\d+)\.rar$`)

type nzbGroup struct {
	NZBID    int64  `json:"NZBID"`
	NZBName  string `json:"NZBName"`
	Category string `json:"Category"`
	Status   string `json:"Status"`
	DestDir  string `json:"DestDir"`
	FinalDir string `json:"FinalDir"`
	SizeMB   int64  `json:"FileSizeMB"`
	LeftMB   int64  `json:"RemainingSizeMB"`
}

type nzbFile struct {
	ID          int64  `json:"ID"`
	Filename    string `json:"Filename"`
	SizeLo      int64  `json:"FileSizeLo"`
	SizeHi      int64  `json:"FileSizeHi"`
	RemainingLo int64  `json:"RemainingSizeLo"`
	RemainingHi int64  `json:"RemainingSizeHi"`
	Paused      bool   `json:"Paused"`
}

var nzbConfigs sync.Map // *nzbget -> nzbConfig

type nzbConfig struct {
	at     time.Time
	values map[string]string
}

// config is NZBGet's settings, asked for at most every five minutes.
func (n *nzbget) config(ctx context.Context) map[string]string {
	if c, ok := nzbConfigs.Load(n); ok && time.Since(c.(nzbConfig).at) < 5*time.Minute {
		return c.(nzbConfig).values
	}
	var raw []struct {
		Name  string `json:"Name"`
		Value string `json:"Value"`
	}
	if err := n.rpc(ctx, "config", nil, &raw); err != nil || len(raw) == 0 {
		return nil
	}
	values := make(map[string]string, len(raw))
	for _, kv := range raw {
		values[kv.Name] = kv.Value
	}
	nzbConfigs.Store(n, nzbConfig{at: time.Now(), values: values})
	return values
}

var nzbCategoryName = regexp.MustCompile(`^Category(\d+)\.Name$`)

// finalDir is where NZBGet will put a job when it is done. With InterDir
// set, DirectUnpack writes its "_unpack" folder here, not beside the parts.
func (n *nzbget) finalDir(ctx context.Context, g nzbGroup) string {
	if g.FinalDir != "" {
		return g.FinalDir
	}
	c := n.config(ctx)
	dest := c["DestDir"]
	if g.Category != "" {
		own := ""
		for k, v := range c {
			if m := nzbCategoryName.FindStringSubmatch(k); m != nil && strings.EqualFold(v, g.Category) {
				own = c["Category"+m[1]+".DestDir"]
			}
		}
		append_ := c["AppendCategoryDir"]
		switch {
		case own != "":
			dest = own
		case append_ == "" || strings.EqualFold(append_, "yes"):
			dest = path.Join(dest, g.Category)
		}
	}
	if dest == "" || g.NZBName == "" {
		return ""
	}
	return path.Join(dest, g.NZBName)
}

func (n *nzbget) WatchUsenet(ctx context.Context, id string) (*UsenetJob, error) {
	nid, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return nil, errors.New("not an NZBGet id")
	}
	var groups []nzbGroup
	if err := n.rpc(ctx, "listgroups", []any{0}, &groups); err != nil {
		return nil, err
	}
	for _, g := range groups {
		if g.NZBID != nid {
			continue
		}
		job := &UsenetJob{ID: nid, Name: g.NZBName, Status: g.Status, Queued: true, DestDir: g.DestDir, FinalDir: n.finalDir(ctx, g), Size: g.SizeMB << 20, Left: g.LeftMB << 20}
		var files []nzbFile
		if err := n.rpc(ctx, "listfiles", []any{0, 0, nid}, &files); err != nil {
			return nil, err
		}
		for _, f := range files {
			job.Files = append(job.Files, UsenetFile{ID: f.ID, Name: f.Filename, Size: f.SizeLo + f.SizeHi<<32, Remaining: f.RemainingLo + f.RemainingHi<<32, Paused: f.Paused})
		}
		return job, nil
	}
	var history []nzbGroup
	if err := n.rpc(ctx, "history", []any{false}, &history); err != nil {
		return nil, err
	}
	for _, g := range history {
		if g.NZBID == nid {
			final := g.FinalDir
			if final == "" {
				final = g.DestDir
			}
			return &UsenetJob{ID: nid, Name: g.NZBName, Status: g.Status, DestDir: g.DestDir, FinalDir: final, Size: g.SizeMB << 20}, nil
		}
	}
	return nil, ErrGone
}

// PrepareUsenet moves the job to the top of the queue and its last RAR
// volume to the top of its files: that volume holds the end of the video,
// where an MP4 keeps its index and an MKV its seek table.
func (n *nzbget) PrepareUsenet(ctx context.Context, id string) error {
	job, err := n.WatchUsenet(ctx, id)
	if err != nil {
		return err
	}
	if !job.Queued {
		return nil
	}
	var done bool
	if err := n.rpc(ctx, "editqueue", []any{"GroupMoveTop", "", []int64{job.ID}}, &done); err != nil {
		return err
	}
	last, lastID := -1, int64(0)
	for _, f := range job.Files {
		if m := RARVolume.FindStringSubmatch(f.Name); m != nil {
			if k, err := strconv.Atoi(m[2]); err == nil && k > last {
				last, lastID = k, f.ID
			}
		}
	}
	if last >= 0 {
		return n.rpc(ctx, "editqueue", []any{"FileMoveTop", "", []int64{lastID}}, &done)
	}
	return nil
}

// ---------------------------------------------------- where unfinished files go

// UnfinishedFolder is a client that can say where it keeps downloads that
// are still arriving. Watching one needs Marrow to be able to read it.
type UnfinishedFolder interface {
	// UnfinishedDir is the folder as the client sees it, or "" when the
	// client cannot say.
	UnfinishedDir(ctx context.Context) (string, error)
}

func (q *qbittorrent) UnfinishedDir(ctx context.Context) (string, error) {
	var p struct {
		SavePath    string `json:"save_path"`
		TempEnabled bool   `json:"temp_path_enabled"`
		TempPath    string `json:"temp_path"`
	}
	body, err := q.call(ctx, func() (*http.Request, error) {
		return http.NewRequestWithContext(ctx, http.MethodGet, q.url+"/api/v2/app/preferences", nil)
	})
	if err != nil {
		return "", err
	}
	if err := json.Unmarshal(body, &p); err != nil {
		return "", errors.New("qBittorrent returned something unexpected")
	}
	if p.TempEnabled && p.TempPath != "" {
		return p.TempPath, nil
	}
	return p.SavePath, nil
}

func (n *nzbget) UnfinishedDir(ctx context.Context) (string, error) {
	c := n.config(ctx)
	if c == nil {
		return "", errors.New("NZBGet would not show its settings")
	}
	dir := c["InterDir"]
	if dir == "" {
		dir = c["DestDir"]
	}
	if strings.Contains(dir, "${") {
		return "", nil // still has a placeholder in it: cannot say
	}
	return dir, nil
}
