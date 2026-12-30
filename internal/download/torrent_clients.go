package download

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"sync"
)

// ------------------------------------------------------------ qBittorrent

type qbittorrent struct {
	base
	mu       sync.Mutex
	loggedIn bool
}

func (q *qbittorrent) Protocol() string { return "torrent" }

func (q *qbittorrent) login(ctx context.Context) error {
	form := url.Values{"username": {q.cfg.get("username")}, "password": {q.cfg.get("password")}}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, q.url+"/api/v2/auth/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Referer", q.url)
	status, body, _, err := q.send(req)
	if err != nil {
		return err
	}
	if status == http.StatusForbidden {
		return errors.New("qBittorrent has temporarily banned this address after too many failed logins")
	}
	// Older versions answer 200 "Ok." or 200 "Fails."; newer ones answer 204
	// with no body, and 401 for a wrong password.
	if status != http.StatusNoContent && (status != http.StatusOK || !strings.HasPrefix(strings.TrimSpace(string(body)), "Ok")) {
		return ErrAuth
	}
	q.mu.Lock()
	q.loggedIn = true
	q.mu.Unlock()
	return nil
}

// call runs an API request, logging in first and again if the session died.
func (q *qbittorrent) call(ctx context.Context, build func() (*http.Request, error)) ([]byte, error) {
	for attempt := 0; attempt < 2; attempt++ {
		q.mu.Lock()
		in := q.loggedIn
		q.mu.Unlock()
		if !in {
			if err := q.login(ctx); err != nil {
				return nil, err
			}
		}
		req, err := build()
		if err != nil {
			return nil, err
		}
		req.Header.Set("Referer", q.url)
		status, body, _, err := q.send(req)
		if err != nil {
			return nil, err
		}
		if status == http.StatusForbidden || status == http.StatusUnauthorized {
			q.mu.Lock()
			q.loggedIn = false
			q.mu.Unlock()
			continue
		}
		if status >= 300 {
			return nil, fmt.Errorf("qBittorrent answered %d: %s", status, strings.TrimSpace(string(body[:min(len(body), 200)])))
		}
		return body, nil
	}
	return nil, ErrAuth
}

func (q *qbittorrent) Test(ctx context.Context) error {
	q.mu.Lock()
	q.loggedIn = false
	q.mu.Unlock()
	_, err := q.call(ctx, func() (*http.Request, error) {
		return http.NewRequestWithContext(ctx, http.MethodGet, q.url+"/api/v2/app/version", nil)
	})
	return err
}

func (q *qbittorrent) Add(ctx context.Context, r AddRequest) (string, error) {
	hash, err := InfoHash(r.Magnet, r.Data)
	if err != nil {
		return "", err
	}
	body, err := q.call(ctx, func() (*http.Request, error) {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		if r.Magnet != "" {
			_ = mw.WriteField("urls", r.Magnet)
		} else {
			fw, _ := mw.CreateFormFile("torrents", safeName(r.Title)+".torrent")
			_, _ = fw.Write(r.Data)
		}
		_ = mw.WriteField("category", r.Category)
		if dir := firstNonEmpty(r.Dir, q.cfg.get("directory")); dir != "" {
			_ = mw.WriteField("savepath", dir)
		}
		_ = mw.Close()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, q.url+"/api/v2/torrents/add", &buf)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", mw.FormDataContentType())
		return req, nil
	})
	if err != nil {
		return "", err
	}
	if qbitRefused(body) {
		return "", errors.New("qBittorrent refused the torrent (it may already be there, or the file is invalid)")
	}
	return hash, nil
}

// qbitRefused reads the answer to an add. Older versions say "Ok." or
// "Fails."; 5.2 and later send counts, whose field names mention failure even
// when the torrent was added.
func qbitRefused(body []byte) bool {
	var counts struct {
		Success *int `json:"success_count"`
		Pending int  `json:"pending_count"`
		Failure int  `json:"failure_count"`
	}
	if json.Unmarshal(body, &counts) == nil && counts.Success != nil {
		return counts.Failure > 0 && *counts.Success+counts.Pending == 0
	}
	return strings.Contains(strings.ToLower(string(body)), "fail")
}

func (q *qbittorrent) Items(ctx context.Context) ([]Item, error) {
	body, err := q.call(ctx, func() (*http.Request, error) {
		return http.NewRequestWithContext(ctx, http.MethodGet, q.url+"/api/v2/torrents/info?category="+url.QueryEscape(q.cfg.category()), nil)
	})
	if err != nil {
		return nil, err
	}
	var raw []struct {
		Hash        string  `json:"hash"`
		HashV1      string  `json:"infohash_v1"`
		HashV2      string  `json:"infohash_v2"`
		Name        string  `json:"name"`
		State       string  `json:"state"`
		Progress    float64 `json:"progress"`
		Size        int64   `json:"size"`
		DLSpeed     int64   `json:"dlspeed"`
		ETA         int64   `json:"eta"`
		NumSeeds    int     `json:"num_seeds"`
		ContentPath string  `json:"content_path"`
		SavePath    string  `json:"save_path"`
		Category    string  `json:"category"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, errors.New("qBittorrent returned something unexpected - is the address its Web UI?")
	}
	out := make([]Item, 0, len(raw))
	for _, t := range raw {
		it := Item{ID: strings.ToLower(t.Hash), Name: t.Name, Progress: t.Progress, SizeBytes: t.Size, SpeedBps: t.DLSpeed, ETASeconds: t.ETA, Seeders: t.NumSeeds, Category: t.Category, OutputPath: t.ContentPath}
		for _, h := range []string{t.HashV1, t.HashV2} {
			if h = strings.ToLower(h); h != "" && h != it.ID {
				it.Aliases = append(it.Aliases, h)
			}
		}
		if it.OutputPath == "" && t.SavePath != "" {
			it.OutputPath = strings.TrimRight(t.SavePath, `/\`) + "/" + t.Name
		}
		if t.ETA >= 8640000 {
			it.ETASeconds = -1
		}
		switch t.State {
		case "error", "missingFiles", "unknown":
			it.State, it.Error = StateFailed, "qBittorrent reports: "+t.State
		case "uploading", "stalledUP", "queuedUP", "forcedUP", "checkingUP", "pausedUP", "stoppedUP":
			it.State, it.Progress = StateCompleted, 1
		case "pausedDL", "stoppedDL":
			it.State = StatePaused
		case "queuedDL", "checkingDL", "checkingResumeData", "allocating", "moving":
			it.State = StateQueued
		case "stalledDL", "metaDL", "forcedMetaDL":
			it.State, it.Stalled = StateDownloading, true
		default:
			it.State = StateDownloading
		}
		out = append(out, it)
	}
	return out, nil
}

func (q *qbittorrent) Remove(ctx context.Context, id string, deleteData bool) error {
	_, err := q.call(ctx, func() (*http.Request, error) {
		form := url.Values{"hashes": {id}, "deleteFiles": {fmt.Sprint(deleteData)}}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, q.url+"/api/v2/torrents/delete", strings.NewReader(form.Encode()))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return req, nil
	})
	return err
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// ----------------------------------------------------------- Transmission

type transmission struct {
	base
	mu      sync.Mutex
	session string
}

func (t *transmission) Protocol() string { return "torrent" }

func (t *transmission) endpoint() string {
	if strings.HasSuffix(t.url, "/rpc") {
		return t.url
	}
	return t.url + "/transmission/rpc"
}

func (t *transmission) rpc(ctx context.Context, method string, args any, out any) error {
	payload, _ := json.Marshal(map[string]any{"method": method, "arguments": args})
	for attempt := 0; attempt < 2; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.endpoint(), bytes.NewReader(payload))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		t.mu.Lock()
		req.Header.Set("X-Transmission-Session-Id", t.session)
		t.mu.Unlock()
		if u := t.cfg.get("username"); u != "" || t.cfg.get("password") != "" {
			req.SetBasicAuth(u, t.cfg.get("password"))
		}
		status, body, hdr, err := t.send(req)
		if err != nil {
			return err
		}
		switch {
		case status == http.StatusConflict:
			t.mu.Lock()
			t.session = hdr.Get("X-Transmission-Session-Id")
			t.mu.Unlock()
			continue
		case status == http.StatusUnauthorized || status == http.StatusForbidden:
			return ErrAuth
		case status >= 300:
			return fmt.Errorf("Transmission answered %d", status)
		}
		var env struct {
			Result    string          `json:"result"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(body, &env); err != nil {
			return errors.New("Transmission returned something unexpected - is the address its RPC endpoint?")
		}
		if env.Result != "success" {
			return fmt.Errorf("Transmission reports: %s", env.Result)
		}
		if out != nil {
			return json.Unmarshal(env.Arguments, out)
		}
		return nil
	}
	return errors.New("Transmission kept rejecting the session id")
}

func (t *transmission) Test(ctx context.Context) error {
	return t.rpc(ctx, "session-get", map[string]any{"fields": []string{"version"}}, nil)
}

func (t *transmission) Add(ctx context.Context, r AddRequest) (string, error) {
	args := map[string]any{"labels": []string{r.Category}}
	if r.Magnet != "" {
		args["filename"] = r.Magnet
	} else {
		args["metainfo"] = base64.StdEncoding.EncodeToString(r.Data)
	}
	if dir := firstNonEmpty(r.Dir, t.cfg.get("directory")); dir != "" {
		args["download-dir"] = dir
	}
	var out struct {
		Added *struct {
			Hash string `json:"hashString"`
		} `json:"torrent-added"`
		Dup *struct {
			Hash string `json:"hashString"`
		} `json:"torrent-duplicate"`
	}
	if err := t.rpc(ctx, "torrent-add", args, &out); err != nil {
		return "", err
	}
	switch {
	case out.Added != nil:
		return strings.ToLower(out.Added.Hash), nil
	case out.Dup != nil:
		return strings.ToLower(out.Dup.Hash), nil
	}
	return InfoHash(r.Magnet, r.Data)
}

func (t *transmission) Items(ctx context.Context) ([]Item, error) {
	var out struct {
		Torrents []struct {
			Hash        string   `json:"hashString"`
			Name        string   `json:"name"`
			Status      int      `json:"status"`
			PercentDone float64  `json:"percentDone"`
			TotalSize   int64    `json:"totalSize"`
			Rate        int64    `json:"rateDownload"`
			ETA         int64    `json:"eta"`
			Seeders     int      `json:"peersSendingToUs"`
			Dir         string   `json:"downloadDir"`
			Error       int      `json:"error"`
			ErrorString string   `json:"errorString"`
			Labels      []string `json:"labels"`
			IsStalled   bool     `json:"isStalled"`
			Left        int64    `json:"leftUntilDone"`
		} `json:"torrents"`
	}
	fields := []string{"hashString", "name", "status", "percentDone", "totalSize", "rateDownload", "eta", "peersSendingToUs", "downloadDir", "error", "errorString", "labels", "isStalled", "leftUntilDone"}
	if err := t.rpc(ctx, "torrent-get", map[string]any{"fields": fields}, &out); err != nil {
		return nil, err
	}
	cat := t.cfg.category()
	items := []Item{}
	for _, tr := range out.Torrents {
		label := ""
		for _, l := range tr.Labels {
			if strings.EqualFold(l, cat) {
				label = l
			}
		}
		// Old Transmission has no labels: report everything and let the
		// caller match by hash.
		if label == "" && len(tr.Labels) > 0 {
			continue
		}
		it := Item{ID: strings.ToLower(tr.Hash), Name: tr.Name, Progress: tr.PercentDone, SizeBytes: tr.TotalSize, SpeedBps: tr.Rate, ETASeconds: tr.ETA, Seeders: tr.Seeders, Category: label, OutputPath: strings.TrimRight(tr.Dir, `/\`) + "/" + tr.Name}
		done := tr.Left == 0 && tr.TotalSize > 0
		switch {
		case tr.Error >= 3: // local error; 1 and 2 are tracker warnings
			it.State, it.Error = StateFailed, tr.ErrorString
		case done:
			it.State, it.Progress = StateCompleted, 1
		case tr.Status == 0:
			it.State = StatePaused
		case tr.Status == 4:
			it.State, it.Stalled = StateDownloading, tr.IsStalled
		default:
			it.State = StateQueued
		}
		items = append(items, it)
	}
	return items, nil
}

func (t *transmission) Remove(ctx context.Context, id string, deleteData bool) error {
	return t.rpc(ctx, "torrent-remove", map[string]any{"ids": []string{id}, "delete-local-data": deleteData}, nil)
}

// ----------------------------------------------------------------- Deluge

type deluge struct {
	base
	mu       sync.Mutex
	loggedIn bool
	seq      int
}

func (d *deluge) Protocol() string { return "torrent" }

func (d *deluge) raw(ctx context.Context, method string, params []any, out any) error {
	d.mu.Lock()
	d.seq++
	id := d.seq
	d.mu.Unlock()
	if params == nil {
		params = []any{}
	}
	payload, _ := json.Marshal(map[string]any{"method": method, "params": params, "id": id})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.url+"/json", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	status, body, _, err := d.send(req)
	if err != nil {
		return err
	}
	if status >= 300 {
		return fmt.Errorf("Deluge answered %d", status)
	}
	var env struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Message string `json:"message"`
			Code    int    `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return errors.New("Deluge returned something unexpected - is the address its Web UI?")
	}
	if env.Error != nil {
		if env.Error.Code == 1 { // not authenticated
			return errSession
		}
		return fmt.Errorf("Deluge reports: %s", env.Error.Message)
	}
	if out != nil {
		return json.Unmarshal(env.Result, out)
	}
	return nil
}

var errSession = errors.New("session expired")

func (d *deluge) login(ctx context.Context) error {
	var okLogin bool
	if err := d.raw(ctx, "auth.login", []any{d.cfg.get("password")}, &okLogin); err != nil {
		return err
	}
	if !okLogin {
		return ErrAuth
	}
	var connected bool
	if err := d.raw(ctx, "web.connected", nil, &connected); err != nil {
		return err
	}
	if !connected {
		var hosts [][]any
		if err := d.raw(ctx, "web.get_hosts", nil, &hosts); err != nil {
			return err
		}
		if len(hosts) == 0 || len(hosts[0]) == 0 {
			return errors.New("the Deluge Web UI has no daemon to connect to - add one in its Connection Manager")
		}
		if err := d.raw(ctx, "web.connect", []any{hosts[0][0]}, nil); err != nil {
			return err
		}
	}
	d.mu.Lock()
	d.loggedIn = true
	d.mu.Unlock()
	return nil
}

func (d *deluge) call(ctx context.Context, method string, params []any, out any) error {
	for attempt := 0; attempt < 2; attempt++ {
		d.mu.Lock()
		in := d.loggedIn
		d.mu.Unlock()
		if !in {
			if err := d.login(ctx); err != nil {
				return err
			}
		}
		err := d.raw(ctx, method, params, out)
		if errors.Is(err, errSession) {
			d.mu.Lock()
			d.loggedIn = false
			d.mu.Unlock()
			continue
		}
		return err
	}
	return ErrAuth
}

func (d *deluge) Test(ctx context.Context) error {
	d.mu.Lock()
	d.loggedIn = false
	d.mu.Unlock()
	var v string
	return d.call(ctx, "daemon.info", nil, &v)
}

func (d *deluge) Add(ctx context.Context, r AddRequest) (string, error) {
	opts := map[string]any{}
	if dir := firstNonEmpty(r.Dir, d.cfg.get("directory")); dir != "" {
		opts["download_location"] = dir
	}
	var hash *string
	var err error
	if r.Magnet != "" {
		err = d.call(ctx, "core.add_torrent_magnet", []any{r.Magnet, opts}, &hash)
	} else {
		err = d.call(ctx, "core.add_torrent_file", []any{safeName(r.Title) + ".torrent", base64.StdEncoding.EncodeToString(r.Data), opts}, &hash)
	}
	if err != nil && !strings.Contains(err.Error(), "already") {
		return "", err
	}
	id := ""
	if hash != nil {
		id = strings.ToLower(*hash)
	}
	if id == "" { // already present: Deluge returns null
		if id, err = InfoHash(r.Magnet, r.Data); err != nil {
			return "", err
		}
	}
	// The Label plugin is optional: labelling is best effort.
	if r.Category != "" {
		_ = d.call(ctx, "label.add", []any{strings.ToLower(r.Category)}, nil)
		_ = d.call(ctx, "label.set_torrent", []any{id, strings.ToLower(r.Category)}, nil)
	}
	return id, nil
}

func (d *deluge) Items(ctx context.Context) ([]Item, error) {
	keys := []string{"name", "state", "progress", "total_size", "download_payload_rate", "eta", "num_seeds", "save_path", "message", "label", "is_finished"}
	var raw map[string]struct {
		Name       string  `json:"name"`
		State      string  `json:"state"`
		Progress   float64 `json:"progress"`
		TotalSize  int64   `json:"total_size"`
		Rate       float64 `json:"download_payload_rate"`
		ETA        float64 `json:"eta"`
		NumSeeds   int     `json:"num_seeds"`
		SavePath   string  `json:"save_path"`
		Message    string  `json:"message"`
		Label      *string `json:"label"`
		IsFinished bool    `json:"is_finished"`
	}
	if err := d.call(ctx, "core.get_torrents_status", []any{map[string]any{}, keys}, &raw); err != nil {
		return nil, err
	}
	cat := strings.ToLower(d.cfg.category())
	items := []Item{}
	for hash, t := range raw {
		if t.Label != nil && *t.Label != cat {
			continue
		}
		it := Item{ID: strings.ToLower(hash), Name: t.Name, Progress: t.Progress / 100, SizeBytes: t.TotalSize, SpeedBps: int64(t.Rate), ETASeconds: int64(t.ETA), Seeders: t.NumSeeds, OutputPath: strings.TrimRight(t.SavePath, `/\`) + "/" + t.Name}
		if t.Label != nil {
			it.Category = *t.Label
		}
		switch {
		case t.State == "Error":
			it.State, it.Error = StateFailed, t.Message
		case t.IsFinished || t.State == "Seeding":
			it.State, it.Progress = StateCompleted, 1
		case t.State == "Paused":
			it.State = StatePaused
		case t.State == "Downloading":
			it.State = StateDownloading
			it.Stalled = t.Rate == 0 && t.NumSeeds == 0
		default:
			it.State = StateQueued
		}
		items = append(items, it)
	}
	return items, nil
}

func (d *deluge) Remove(ctx context.Context, id string, deleteData bool) error {
	return d.call(ctx, "core.remove_torrent", []any{id, deleteData}, nil)
}
