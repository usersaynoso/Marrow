package download

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// ---------------------------------------------------------------- rTorrent

type rtorrent struct{ base }

func (r *rtorrent) Protocol() string { return "torrent" }

// xmlrpcEncode writes a methodCall. Params may be string, int, int64 or
// []byte (sent as base64).
func xmlrpcEncode(method string, params ...any) []byte {
	var b bytes.Buffer
	b.WriteString(`<?xml version="1.0"?><methodCall><methodName>` + method + `</methodName><params>`)
	for _, p := range params {
		b.WriteString("<param><value>")
		switch v := p.(type) {
		case string:
			b.WriteString("<string>")
			_ = xml.EscapeText(&b, []byte(v))
			b.WriteString("</string>")
		case int:
			fmt.Fprintf(&b, "<i8>%d</i8>", v)
		case int64:
			fmt.Fprintf(&b, "<i8>%d</i8>", v)
		case []byte:
			b.WriteString("<base64>" + base64.StdEncoding.EncodeToString(v) + "</base64>")
		}
		b.WriteString("</value></param>")
	}
	b.WriteString("</params></methodCall>")
	return b.Bytes()
}

// xmlrpcDecode reads a methodResponse into strings, int64s, []any and
// map[string]any. A fault becomes an error.
func xmlrpcDecode(body []byte) (any, error) {
	dec := xml.NewDecoder(bytes.NewReader(body))
	var readValue func() (any, error)
	readValue = func() (any, error) {
		// Positioned just after <value>.
		var text strings.Builder
		for {
			tok, err := dec.Token()
			if err != nil {
				return nil, err
			}
			switch t := tok.(type) {
			case xml.CharData:
				text.Write(t)
			case xml.EndElement: // </value> with bare text: a string
				return text.String(), nil
			case xml.StartElement:
				var v any
				switch t.Name.Local {
				case "array":
					list := []any{}
					for {
						tok, err := dec.Token()
						if err != nil {
							return nil, err
						}
						if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "value" {
							item, err := readValue()
							if err != nil {
								return nil, err
							}
							list = append(list, item)
						}
						if ee, ok := tok.(xml.EndElement); ok && ee.Name.Local == "array" {
							break
						}
					}
					v = list
				case "struct":
					m := map[string]any{}
					name := ""
					for {
						tok, err := dec.Token()
						if err != nil {
							return nil, err
						}
						if se, ok := tok.(xml.StartElement); ok {
							switch se.Name.Local {
							case "name":
								var s string
								if err := dec.DecodeElement(&s, &se); err != nil {
									return nil, err
								}
								name = s
							case "value":
								item, err := readValue()
								if err != nil {
									return nil, err
								}
								m[name] = item
							}
						}
						if ee, ok := tok.(xml.EndElement); ok && ee.Name.Local == "struct" {
							break
						}
					}
					v = m
				default:
					var s string
					if err := dec.DecodeElement(&s, &t); err != nil {
						return nil, err
					}
					switch t.Name.Local {
					case "i4", "i8", "int", "boolean":
						n, _ := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
						v = n
					default:
						v = s
					}
				}
				// Consume through </value>.
				for {
					tok, err := dec.Token()
					if err != nil {
						return nil, err
					}
					if ee, ok := tok.(xml.EndElement); ok && ee.Name.Local == "value" {
						return v, nil
					}
				}
			}
		}
	}
	fault := false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return nil, nil
		}
		if err != nil {
			return nil, errors.New("rTorrent returned something that is not XML-RPC - is the address its RPC mount?")
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch se.Name.Local {
		case "fault":
			fault = true
		case "value":
			v, err := readValue()
			if err != nil {
				return nil, err
			}
			if fault {
				if m, ok := v.(map[string]any); ok {
					return nil, fmt.Errorf("rTorrent reports: %v", m["faultString"])
				}
				return nil, errors.New("rTorrent reported a fault")
			}
			return v, nil
		}
	}
}

func (r *rtorrent) call(ctx context.Context, method string, params ...any) (any, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.url, bytes.NewReader(xmlrpcEncode(method, params...)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "text/xml")
	if u := r.cfg.get("username"); u != "" {
		req.SetBasicAuth(u, r.cfg.get("password"))
	}
	status, body, _, err := r.send(req)
	if err != nil {
		return nil, err
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return nil, ErrAuth
	}
	if status >= 300 {
		return nil, fmt.Errorf("rTorrent answered %d", status)
	}
	return xmlrpcDecode(body)
}

// LeavesData reports that Remove never deletes files itself.
func (r *rtorrent) LeavesData() bool { return true }

func (r *rtorrent) Test(ctx context.Context) error {
	_, err := r.call(ctx, "system.client_version")
	return err
}

func (r *rtorrent) Add(ctx context.Context, a AddRequest) (string, error) {
	hash, err := InfoHash(a.Magnet, a.Data)
	if err != nil {
		return "", err
	}
	cmds := []any{"d.custom1.set=" + a.Category}
	if dir := firstNonEmpty(a.Dir, r.cfg.get("directory")); dir != "" {
		cmds = append(cmds, "d.directory.set="+dir)
	}
	if a.Magnet != "" {
		_, err = r.call(ctx, "load.start", append([]any{"", a.Magnet}, cmds...)...)
	} else {
		_, err = r.call(ctx, "load.raw_start", append([]any{"", a.Data}, cmds...)...)
	}
	return hash, err
}

func (r *rtorrent) Items(ctx context.Context) ([]Item, error) {
	v, err := r.call(ctx, "d.multicall2", "", "main", "d.hash=", "d.name=", "d.size_bytes=", "d.completed_bytes=", "d.down.rate=", "d.complete=", "d.is_active=", "d.custom1=", "d.base_path=", "d.message=", "d.peers_complete=", "d.directory=")
	if err != nil {
		return nil, err
	}
	rows, _ := v.([]any)
	cat := r.cfg.category()
	items := []Item{}
	for _, row := range rows {
		f, _ := row.([]any)
		if len(f) < 12 {
			continue
		}
		str := func(i int) string { s, _ := f[i].(string); return s }
		num := func(i int) int64 {
			switch n := f[i].(type) {
			case int64:
				return n
			case string:
				x, _ := strconv.ParseInt(n, 10, 64)
				return x
			}
			return 0
		}
		if str(7) != cat {
			continue
		}
		it := Item{ID: strings.ToLower(str(0)), Name: str(1), SizeBytes: num(2), SpeedBps: num(4), Seeders: int(num(10)), Category: str(7), OutputPath: str(8), ETASeconds: -1}
		if it.OutputPath == "" {
			it.OutputPath = strings.TrimRight(str(11), "/") + "/" + it.Name
		}
		if it.SizeBytes > 0 {
			it.Progress = float64(num(3)) / float64(it.SizeBytes)
		}
		if it.SpeedBps > 0 {
			it.ETASeconds = (it.SizeBytes - num(3)) / it.SpeedBps
		}
		msg := str(9)
		switch {
		case num(5) == 1:
			it.State, it.Progress = StateCompleted, 1
		case msg != "" && !strings.Contains(strings.ToLower(msg), "tracker") && !strings.Contains(strings.ToLower(msg), "timed out"):
			it.State, it.Error = StateFailed, msg
		case num(6) == 0:
			it.State = StatePaused
		default:
			it.State = StateDownloading
			it.Stalled = it.SpeedBps == 0 && it.Seeders == 0
		}
		items = append(items, it)
	}
	return items, nil
}

func (r *rtorrent) Remove(ctx context.Context, id string, deleteData bool) error {
	// rTorrent cannot delete data over RPC. The caller removes the files
	// through the mapped local path instead (see LeavesData).
	hash := strings.ToUpper(id)
	_, err := r.call(ctx, "d.erase", hash)
	return err
}

// ----------------------------------------------------------------- SABnzbd

type sabnzbd struct{ base }

func (s *sabnzbd) Protocol() string { return "usenet" }

func (s *sabnzbd) api(ctx context.Context, params url.Values, file []byte, filename string, out any) error {
	params.Set("output", "json")
	params.Set("apikey", s.cfg.get("api_key"))
	var req *http.Request
	var err error
	if file != nil {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		for k := range params {
			_ = mw.WriteField(k, params.Get(k))
		}
		fw, _ := mw.CreateFormFile("name", filename)
		_, _ = fw.Write(file)
		_ = mw.Close()
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, s.url+"/api", &buf)
		if err == nil {
			req.Header.Set("Content-Type", mw.FormDataContentType())
		}
	} else {
		req, err = http.NewRequestWithContext(ctx, http.MethodGet, s.url+"/api?"+params.Encode(), nil)
	}
	if err != nil {
		return err
	}
	status, body, _, err := s.send(req)
	if err != nil {
		return err
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return ErrAuth
	}
	if status >= 300 {
		return fmt.Errorf("SABnzbd answered %d", status)
	}
	var fail struct {
		Status *bool  `json:"status"`
		Error  string `json:"error"`
	}
	if json.Unmarshal(body, &fail) != nil {
		return errors.New("SABnzbd returned something unexpected - is the address right?")
	}
	if fail.Status != nil && !*fail.Status {
		if strings.Contains(strings.ToLower(fail.Error), "api key") {
			return ErrAuth
		}
		return fmt.Errorf("SABnzbd reports: %s", fail.Error)
	}
	if out != nil {
		return json.Unmarshal(body, out)
	}
	return nil
}

func (s *sabnzbd) Test(ctx context.Context) error {
	return s.api(ctx, url.Values{"mode": {"queue"}, "limit": {"1"}}, nil, "", nil)
}

func (s *sabnzbd) Add(ctx context.Context, r AddRequest) (string, error) {
	var out struct {
		IDs []string `json:"nzo_ids"`
	}
	p := url.Values{"cat": {r.Category}, "nzbname": {safeName(r.Title)}}
	var err error
	if len(r.Data) > 0 {
		p.Set("mode", "addfile")
		err = s.api(ctx, p, r.Data, safeName(r.Title)+".nzb", &out)
	} else {
		p.Set("mode", "addurl")
		p.Set("name", r.URL)
		err = s.api(ctx, p, nil, "", &out)
	}
	if err != nil {
		return "", err
	}
	if len(out.IDs) == 0 {
		return "", errors.New("SABnzbd accepted the request but queued nothing (a duplicate, perhaps)")
	}
	return out.IDs[0], nil
}

func (s *sabnzbd) Items(ctx context.Context) ([]Item, error) {
	cat := s.cfg.category()
	var q struct {
		Queue struct {
			Slots []struct {
				ID         string `json:"nzo_id"`
				Filename   string `json:"filename"`
				Status     string `json:"status"`
				Percentage string `json:"percentage"`
				MB         string `json:"mb"`
				MBLeft     string `json:"mbleft"`
				TimeLeft   string `json:"timeleft"`
				Cat        string `json:"cat"`
			} `json:"slots"`
			KBPerSec string `json:"kbpersec"`
		} `json:"queue"`
	}
	if err := s.api(ctx, url.Values{"mode": {"queue"}, "cat": {cat}, "limit": {"500"}}, nil, "", &q); err != nil {
		return nil, err
	}
	items := []Item{}
	speed, _ := strconv.ParseFloat(q.Queue.KBPerSec, 64)
	for _, sl := range q.Queue.Slots {
		pct, _ := strconv.ParseFloat(sl.Percentage, 64)
		mb, _ := strconv.ParseFloat(sl.MB, 64)
		it := Item{ID: sl.ID, Name: sl.Filename, Progress: pct / 100, SizeBytes: int64(mb * (1 << 20)), Category: sl.Cat, ETASeconds: parseClock(sl.TimeLeft)}
		switch sl.Status {
		case "Paused":
			it.State = StatePaused
		case "Downloading":
			it.State, it.SpeedBps = StateDownloading, int64(speed*1024)
		default:
			it.State = StateQueued
		}
		items = append(items, it)
	}
	var h struct {
		History struct {
			Slots []struct {
				ID      string `json:"nzo_id"`
				Name    string `json:"name"`
				Status  string `json:"status"`
				Storage string `json:"storage"`
				Fail    string `json:"fail_message"`
				Bytes   int64  `json:"bytes"`
				Cat     string `json:"category"`
			} `json:"slots"`
		} `json:"history"`
	}
	if err := s.api(ctx, url.Values{"mode": {"history"}, "cat": {cat}, "limit": {"200"}}, nil, "", &h); err != nil {
		return nil, err
	}
	for _, sl := range h.History.Slots {
		it := Item{ID: sl.ID, Name: sl.Name, SizeBytes: sl.Bytes, Category: sl.Cat, OutputPath: sl.Storage, ETASeconds: -1}
		switch sl.Status {
		case "Completed":
			it.State, it.Progress = StateCompleted, 1
		case "Failed":
			it.State, it.Error = StateFailed, firstNonEmpty(sl.Fail, "SABnzbd could not complete the download")
		default: // verifying, repairing, extracting, moving
			it.State, it.Progress = StateDownloading, 1
		}
		items = append(items, it)
	}
	return items, nil
}

// parseClock reads "1:02:03" or "2:01:02:03" into seconds.
func parseClock(s string) int64 {
	if s == "" {
		return -1
	}
	var total int64
	for _, part := range strings.Split(s, ":") {
		n, err := strconv.ParseInt(part, 10, 64)
		if err != nil {
			return -1
		}
		total = total*60 + n
	}
	parts := strings.Split(s, ":")
	if len(parts) == 4 { // days:hours:minutes:seconds - redo with a 24 multiplier
		d, _ := strconv.ParseInt(parts[0], 10, 64)
		h, _ := strconv.ParseInt(parts[1], 10, 64)
		m, _ := strconv.ParseInt(parts[2], 10, 64)
		sec, _ := strconv.ParseInt(parts[3], 10, 64)
		return ((d*24+h)*60+m)*60 + sec
	}
	return total
}

func (s *sabnzbd) Remove(ctx context.Context, id string, deleteData bool) error {
	del := "0"
	if deleteData {
		del = "1"
	}
	// The item is in the queue or the history; removing from both is safe.
	err1 := s.api(ctx, url.Values{"mode": {"queue"}, "name": {"delete"}, "value": {id}, "del_files": {del}}, nil, "", nil)
	err2 := s.api(ctx, url.Values{"mode": {"history"}, "name": {"delete"}, "value": {id}, "del_files": {del}}, nil, "", nil)
	if err1 != nil && err2 != nil {
		return err1
	}
	return nil
}

// ------------------------------------------------------------------ NZBGet

type nzbget struct{ base }

func (n *nzbget) Protocol() string { return "usenet" }

// LeavesData reports that Remove does not clear a finished job's folder:
// NZBGet only deletes the folder of a job that failed.
func (n *nzbget) LeavesData() bool { return true }

func (n *nzbget) rpc(ctx context.Context, method string, params []any, out any) error {
	if params == nil {
		params = []any{}
	}
	payload, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method, "params": params, "id": 1})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.url+"/jsonrpc", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.SetBasicAuth(n.cfg.get("username"), n.cfg.get("password"))
	status, body, _, err := n.send(req)
	if err != nil {
		return err
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return ErrAuth
	}
	if status >= 300 {
		return fmt.Errorf("NZBGet answered %d", status)
	}
	var env struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return errors.New("NZBGet returned something unexpected - is the address right?")
	}
	if env.Error != nil {
		return fmt.Errorf("NZBGet reports: %s", env.Error.Message)
	}
	if out != nil {
		return json.Unmarshal(env.Result, out)
	}
	return nil
}

func (n *nzbget) Test(ctx context.Context) error {
	var v string
	return n.rpc(ctx, "version", nil, &v)
}

func (n *nzbget) Add(ctx context.Context, r AddRequest) (string, error) {
	content := r.URL
	if len(r.Data) > 0 {
		content = base64.StdEncoding.EncodeToString(r.Data)
	}
	var id int64
	// append(NZBFilename, Content, Category, Priority, AddToTop, AddPaused,
	//        DupeKey, DupeScore, DupeMode, PPParameters)
	err := n.rpc(ctx, "append", []any{safeName(r.Title) + ".nzb", content, r.Category, 0, false, false, "", 0, "SCORE", []any{}}, &id)
	if err != nil {
		return "", err
	}
	if id <= 0 {
		return "", errors.New("NZBGet refused the NZB")
	}
	return strconv.FormatInt(id, 10), nil
}

func (n *nzbget) Items(ctx context.Context) ([]Item, error) {
	cat := n.cfg.category()
	var groups []struct {
		ID        int64  `json:"NZBID"`
		Name      string `json:"NZBName"`
		Status    string `json:"Status"`
		SizeMB    int64  `json:"FileSizeMB"`
		RemainMB  int64  `json:"RemainingSizeMB"`
		Category  string `json:"Category"`
		DestDir   string `json:"DestDir"`
		DLRateKBs int64  `json:"DownloadRate"`
	}
	if err := n.rpc(ctx, "listgroups", []any{0}, &groups); err != nil {
		return nil, err
	}
	items := []Item{}
	for _, g := range groups {
		if !strings.EqualFold(g.Category, cat) {
			continue
		}
		it := Item{ID: strconv.FormatInt(g.ID, 10), Name: g.Name, SizeBytes: g.SizeMB << 20, Category: g.Category, ETASeconds: -1}
		if g.SizeMB > 0 {
			it.Progress = float64(g.SizeMB-g.RemainMB) / float64(g.SizeMB)
		}
		switch {
		case g.Status == "PAUSED":
			it.State = StatePaused
		case g.Status == "QUEUED" || g.Status == "FETCHING":
			it.State = StateQueued
		default: // DOWNLOADING and every post-processing stage
			it.State = StateDownloading
		}
		items = append(items, it)
	}
	var history []struct {
		ID       int64  `json:"NZBID"`
		Name     string `json:"Name"`
		Status   string `json:"Status"`
		DestDir  string `json:"DestDir"`
		FinalDir string `json:"FinalDir"`
		SizeMB   int64  `json:"FileSizeMB"`
		Category string `json:"Category"`
	}
	if err := n.rpc(ctx, "history", []any{false}, &history); err != nil {
		return nil, err
	}
	for _, h := range history {
		if !strings.EqualFold(h.Category, cat) {
			continue
		}
		it := Item{ID: strconv.FormatInt(h.ID, 10), Name: h.Name, SizeBytes: h.SizeMB << 20, Category: h.Category, OutputPath: firstNonEmpty(h.FinalDir, h.DestDir), ETASeconds: -1}
		switch {
		case strings.HasPrefix(h.Status, "SUCCESS"):
			it.State, it.Progress = StateCompleted, 1
		case strings.HasPrefix(h.Status, "WARNING"):
			// Health warnings with an unpacked result are still usable.
			it.State, it.Progress = StateCompleted, 1
		default:
			it.State, it.Error = StateFailed, "NZBGet reports: "+h.Status
		}
		items = append(items, it)
	}
	return items, nil
}

func (n *nzbget) Remove(ctx context.Context, id string, deleteData bool) error {
	nid, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return errors.New("not an NZBGet id")
	}
	var done bool
	_ = n.rpc(ctx, "editqueue", []any{"GroupFinalDelete", "", []int64{nid}}, &done)
	cmd := "HistoryDelete"
	if deleteData {
		cmd = "HistoryFinalDelete"
	}
	return n.rpc(ctx, "editqueue", []any{cmd, "", []int64{nid}}, &done)
}

// --------------------------------------------------------------- Blackhole

// blackhole drops release files into a watch folder and looks for finished
// downloads in a completed folder. Any client with a watch folder works.
type blackhole struct {
	watch, completed string
	protocol         string
	// Settle is how long a finished entry must sit unchanged before it
	// counts as complete.
	Settle time.Duration
}

func newBlackhole(c Config) (*blackhole, error) {
	b := &blackhole{watch: c.get("watch_dir"), completed: c.get("completed_dir"), protocol: c.get("protocol"), Settle: time.Minute}
	if b.watch == "" || b.completed == "" {
		return nil, errors.New("a blackhole needs both a watch folder and a completed folder")
	}
	if b.protocol != "usenet" {
		b.protocol = "torrent"
	}
	if s, err := strconv.Atoi(c.get("settle_seconds")); err == nil && s >= 0 {
		b.Settle = time.Duration(s) * time.Second
	}
	return b, nil
}

func (b *blackhole) Protocol() string { return b.protocol }

func (b *blackhole) Test(ctx context.Context) error {
	for _, dir := range []string{b.watch, b.completed} {
		st, err := os.Stat(dir)
		if err != nil || !st.IsDir() {
			return fmt.Errorf("%s is not a folder Marrow can see", dir)
		}
	}
	probe := filepath.Join(b.watch, ".marrow-write-test")
	if err := os.WriteFile(probe, nil, 0o644); err != nil {
		return fmt.Errorf("Marrow cannot write to %s", b.watch)
	}
	return os.Remove(probe)
}

func blackholeKey(name string) string {
	name = strings.ToLower(name)
	var sb strings.Builder
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			sb.WriteRune(r)
		}
	}
	return sb.String()
}

func (b *blackhole) Add(ctx context.Context, r AddRequest) (string, error) {
	name := safeName(r.Title)
	var path string
	var data []byte
	switch {
	case r.Magnet != "":
		path, data = filepath.Join(b.watch, name+".magnet"), []byte(r.Magnet)
	case len(r.Data) > 0 && b.protocol == "usenet":
		path, data = filepath.Join(b.watch, name+".nzb"), r.Data
	case len(r.Data) > 0:
		path, data = filepath.Join(b.watch, name+".torrent"), r.Data
	default:
		return "", errors.New("nothing to write: the release has no file or magnet link")
	}
	tmp := path + ".part"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return "", fmt.Errorf("could not write to the watch folder: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return "", err
	}
	return blackholeKey(name), nil
}

var partialSuffixes = []string{".part", ".!qb", ".crdownload", ".tmp", ".aria2"}

func (b *blackhole) Items(ctx context.Context) ([]Item, error) {
	entries, err := os.ReadDir(b.completed)
	if err != nil {
		return nil, fmt.Errorf("could not read the completed folder: %w", err)
	}
	items := []Item{}
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		full := filepath.Join(b.completed, name)
		newest, size, partial := time.Time{}, int64(0), false
		_ = filepath.WalkDir(full, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return nil
			}
			if info.ModTime().After(newest) {
				newest = info.ModTime()
			}
			if !d.IsDir() {
				size += info.Size()
				for _, suf := range partialSuffixes {
					if strings.HasSuffix(strings.ToLower(p), suf) {
						partial = true
					}
				}
			}
			return nil
		})
		key := name
		if !e.IsDir() {
			key = strings.TrimSuffix(name, filepath.Ext(name))
		}
		it := Item{ID: blackholeKey(key), Name: name, SizeBytes: size, OutputPath: full, ETASeconds: -1}
		if partial || time.Since(newest) < b.Settle {
			it.State, it.Progress = StateDownloading, 0.99
		} else {
			it.State, it.Progress = StateCompleted, 1
		}
		items = append(items, it)
	}
	return items, nil
}

func (b *blackhole) Remove(ctx context.Context, id string, deleteData bool) error {
	// Withdraw the request if the client has not picked it up yet.
	if entries, err := os.ReadDir(b.watch); err == nil {
		for _, e := range entries {
			if blackholeKey(strings.TrimSuffix(e.Name(), filepath.Ext(e.Name()))) == id {
				_ = os.Remove(filepath.Join(b.watch, e.Name()))
			}
		}
	}
	if !deleteData {
		return nil
	}
	entries, err := os.ReadDir(b.completed)
	if err != nil {
		return nil
	}
	for _, e := range entries {
		key := e.Name()
		if !e.IsDir() {
			key = strings.TrimSuffix(key, filepath.Ext(key))
		}
		if blackholeKey(key) == id {
			return os.RemoveAll(filepath.Join(b.completed, e.Name()))
		}
	}
	return nil
}
