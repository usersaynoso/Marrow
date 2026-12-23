package subtitles

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/secrets"
	"github.com/usersaynoso/marrow/internal/settings"
)

const sample = "1\r\n00:00:01,000 --> 00:00:02,500\r\nHello there\r\n\r\n2\r\n00:00:03,000 --> 00:00:04,000\r\n<i>Second</i> line\r\nand more\r\n"

func TestParseShiftRender(t *testing.T) {
	cues, err := Parse([]byte(sample))
	if err != nil || len(cues) != 2 {
		t.Fatalf("%v %d", err, len(cues))
	}
	if cues[0].Start != 1000 || cues[0].End != 2500 || cues[1].Text != "<i>Second</i> line\nand more" {
		t.Errorf("cues wrong: %+v", cues)
	}
	late := Shift(cues, 1500)
	if late[0].Start != 2500 || late[1].End != 5500 {
		t.Errorf("shift later: %+v", late)
	}
	early := Shift(cues, -2600)
	if len(early) != 1 || early[0].Start != 400 {
		t.Errorf("shift earlier should drop the first cue: %+v", early)
	}
	clamp := Shift(cues, -1200)
	if len(clamp) != 2 || clamp[0].Start != 0 || clamp[0].End != 1300 {
		t.Errorf("clamp at zero: %+v", clamp)
	}
	vtt := string(VTT(cues))
	if !strings.HasPrefix(vtt, "WEBVTT\n\n00:00:01.000 --> 00:00:02.500\nHello there\n\n") {
		t.Errorf("vtt: %q", vtt)
	}
	back, err := Parse(SRT(cues))
	if err != nil || len(back) != 2 || back[1].Start != 3000 {
		t.Errorf("srt round trip: %v %+v", err, back)
	}
	if _, err := Parse([]byte("<html>Rate limited</html>")); err == nil {
		t.Error("an HTML page was accepted as a subtitle")
	}
	// Windows-1252 bytes become proper UTF-8.
	if got := ToUTF8([]byte("caf\xe9")); got != "café" {
		t.Errorf("latin-1 decode: %q", got)
	}
	if got := ToUTF8([]byte("\xef\xbb\xbfhi")); got != "hi" {
		t.Errorf("bom: %q", got)
	}
	out, err := Convert([]byte("WEBVTT\n\n00:01.000 --> 00:02.000\nShort stamps\n\n00:00:05.000 --> 00:00:06.000\n{\\an8}Top\n"), 0)
	if err != nil || !strings.Contains(string(out), "00:00:05.000 --> 00:00:06.000\nTop\n") || !strings.Contains(string(out), "00:00:01.000 --> 00:00:02.000\nShort stamps") {
		t.Errorf("vtt in, tags stripped: %v %q", err, out)
	}
}

func TestScoreAndHash(t *testing.T) {
	rel := "Film.2020.1080p.BluRay.x264-GRP"
	hash := Found{HashMatch: true}
	same := Found{ReleaseName: "Film.2020.1080p.BluRay.x264-GRP"}
	source := Found{ReleaseName: "Film.2020.720p.BluRay.x264-OTHER"}
	wrong := Found{ReleaseName: "Film.2020.EXTENDED.1080p.WEB-DL.x264-OTHER"}
	a, b, c, d := Score(&hash, rel, false), Score(&same, rel, false), Score(&source, rel, false), Score(&wrong, rel, false)
	if !(a >= 85 && b > c && c > d && d < 60 && b >= 60) {
		t.Errorf("score order wrong: hash %d, same %d, source %d, wrong %d", a, b, c, d)
	}
	hi := Found{ReleaseName: rel, HearingImpaired: true}
	if Score(&hi, rel, false) >= b || Score(&hi, rel, true) != b {
		t.Error("hearing-impaired preference not applied")
	}
	// Known vector: all-zero 128 KiB file hashes to its size.
	data := make([]byte, 131072)
	h, err := HashFile(bytes.NewReader(data), int64(len(data)))
	if err != nil || h != "0000000000020000" {
		t.Errorf("hash: %s %v", h, err)
	}
	data[0], data[131071] = 1, 1
	h, _ = HashFile(bytes.NewReader(data), int64(len(data)))
	if h != "0100000000020001" {
		t.Errorf("hash with data: %s", h)
	}
	if _, err := HashFile(bytes.NewReader(data[:100]), 100); err == nil {
		t.Error("tiny file hashed")
	}
	for in, want := range map[string]string{"eng": "en", "fre": "fr", "FR": "fr", "pt-BR": "pt", "": "und", "xyz": "und"} {
		if got := NormaliseLanguage(in); got != want {
			t.Errorf("NormaliseLanguage(%q) = %q", in, got)
		}
	}
}

type memFiles struct {
	path     string
	sidecars map[string][]byte
}

func (m *memFiles) Open(context.Context, int64) (string, int64, io.ReaderAt, func(), error) {
	return m.path, 0, nil, func() {}, nil
}
func (m *memFiles) WriteSidecar(_ context.Context, _ int64, suffix string, data []byte) (string, error) {
	m.sidecars["film."+suffix] = data
	return "film." + suffix, nil
}
func (m *memFiles) ReadSidecar(_ context.Context, _ int64, key string) ([]byte, error) {
	return m.sidecars[key], nil
}
func (m *memFiles) DeleteSidecar(_ context.Context, _ int64, key string) error {
	delete(m.sidecars, key)
	return nil
}

func newService(t *testing.T, osURL string, client *http.Client) (*Service, *memFiles, int64) {
	t.Helper()
	d, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	files := &memFiles{sidecars: map[string][]byte{}}
	s := &Service{DB: d, Box: secrets.NewWithKey(make([]byte, 32)), Settings: settings.New(d), Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Files: files, FFmpeg: "ffmpeg", FFprobe: "ffprobe", HTTP: client}
	ctx := context.Background()
	res, err := d.ExecContext(ctx, `INSERT INTO media_items (media_type, tmdb_id, imdb_id, title, year, added_at, updated_at) VALUES ('movie', 603, 'tt0133093', 'The Matrix', 1999, 1, 1)`)
	if err != nil {
		t.Fatal(err)
	}
	item, _ := res.LastInsertId()
	res, err = d.ExecContext(ctx, `INSERT INTO media_files (media_item_id, storage_key, release_title, created_at) VALUES (?, 'film.mkv', 'The.Matrix.1999.1080p.BluRay.x264-GRP', 1)`, item)
	if err != nil {
		t.Fatal(err)
	}
	file, _ := res.LastInsertId()
	if osURL != "" {
		err = s.SaveConfig(ctx, Config{Enabled: true, Languages: []string{"EN", "fr", "en"}, MinScore: 60, Providers: map[string]map[string]string{"opensubtitles": {"api_key": "k", "username": "u", "password": "p", "base_url": osURL}}})
		if err != nil {
			t.Fatal(err)
		}
	}
	return s, files, file
}

func TestOpenSubtitlesFetch(t *testing.T) {
	var searches []string
	logins := 0
	mux := http.NewServeMux()
	var srv *httptest.Server
	mux.HandleFunc("/login", func(w http.ResponseWriter, r *http.Request) {
		var in map[string]string
		json.NewDecoder(r.Body).Decode(&in)
		if r.Header.Get("Api-Key") != "k" || in["username"] != "u" || in["password"] != "p" {
			w.WriteHeader(401)
			return
		}
		logins++
		w.Write([]byte(`{"token":"tok"}`))
	})
	mux.HandleFunc("/subtitles", func(w http.ResponseWriter, r *http.Request) {
		searches = append(searches, r.URL.RawQuery)
		w.Write([]byte(`{"data":[
{"attributes":{"language":"en","release":"The.Matrix.1999.720p.WEB-DL.x264-NOPE","download_count":5,"files":[{"file_id":1,"file_name":"a.srt"}]}},
{"attributes":{"language":"en","release":"The.Matrix.1999.1080p.BluRay.x264-GRP","download_count":5000,"from_trusted":true,"files":[{"file_id":2,"file_name":"b.srt"}]}},
{"attributes":{"language":"fr","release":"Matrix.FRENCH.DVDRip-XYZ","ai_translated":true,"files":[{"file_id":3,"file_name":"c.srt"}]}},
{"attributes":{"language":"fr","release":"The.Matrix.1999.1080p.BluRay.x264-GRP","foreign_parts_only":true,"files":[{"file_id":4,"file_name":"d.srt"}]}}]}`))
	})
	mux.HandleFunc("/download", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(401)
			return
		}
		var in map[string]any
		json.NewDecoder(r.Body).Decode(&in)
		if in["file_id"].(float64) != 2 {
			w.WriteHeader(500)
			return
		}
		w.Write([]byte(`{"link":"` + srv.URL + `/file/2"}`))
	})
	mux.HandleFunc("/file/2", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(sample)) })
	srv = httptest.NewServer(mux)
	defer srv.Close()

	s, files, file := newService(t, srv.URL, srv.Client())
	ctx := context.Background()
	c := s.Config(ctx)
	if strings.Join(c.Languages, ",") != "en,fr" {
		t.Errorf("languages not normalised: %v", c.Languages)
	}
	var raw string
	s.DB.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = 'subtitles'`).Scan(&raw)
	if strings.Contains(raw, `"p"`) || strings.Contains(raw, `"api_key"`) {
		t.Errorf("provider secrets stored in clear: %s", raw)
	}

	added, err := s.Fetch(ctx, file)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(added, ",") != "en" {
		t.Fatalf("want only English (French is AI-translated or forced), got %v", added)
	}
	if q := searches[0]; !strings.Contains(q, "imdb_id=133093") || !strings.Contains(q, "languages=en%2Cfr") {
		t.Errorf("search query: %s", q)
	}
	if string(files.sidecars["film.en.srt"]) == "" || !strings.Contains(string(files.sidecars["film.en.srt"]), "00:00:01,000 --> 00:00:02,500") {
		t.Errorf("sidecar not written: %v", files.sidecars)
	}
	tracks, _ := s.Tracks(ctx, file)
	if len(tracks) != 1 || tracks[0].Provider != "opensubtitles" || tracks[0].Score < 80 || !tracks[0].Playable {
		t.Fatalf("track: %+v", tracks)
	}
	// Fetching again does nothing for English.
	before := len(searches)
	if added, _ := s.Fetch(ctx, file); len(added) != 0 {
		t.Errorf("fetched twice: %v", added)
	}
	if len(searches) != before+1 || strings.Contains(searches[before], "en") && !strings.Contains(searches[before], "languages=fr") {
		t.Errorf("second search should ask for French only: %v", searches[before:])
	}

	// Offsets apply at render time.
	if err := s.SetOffset(ctx, tracks[0].ID, 2000); err != nil {
		t.Fatal(err)
	}
	vtt, err := s.VTT(ctx, tracks[0].ID)
	if err != nil || !strings.Contains(string(vtt), "00:00:03.000 --> 00:00:04.500\nHello there") {
		t.Errorf("offset vtt: %v %q", err, vtt)
	}
	if err := s.SetOffset(ctx, tracks[0].ID, 9999999); err == nil {
		t.Error("absurd offset accepted")
	}
	if err := s.Delete(ctx, tracks[0].ID); err != nil || len(files.sidecars) != 0 {
		t.Errorf("delete: %v %v", err, files.sidecars)
	}
	if err := s.TestProvider(ctx, "opensubtitles", map[string]string{"api_key": "k", "username": "u", "password": "bad", "base_url": srv.URL}); err == nil {
		t.Error("bad password passed the provider test")
	}
	if err := s.SaveConfig(ctx, Config{Providers: map[string]map[string]string{"madeup": {}}}); err == nil {
		t.Error("unknown provider accepted")
	}
}

func TestEmbeddedExtraction(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	dir := t.TempDir()
	srt := filepath.Join(dir, "in.srt")
	os.WriteFile(srt, []byte(sample), 0o644)
	mkv := filepath.Join(dir, "film.mkv")
	// A two second black video with one English SDH subtitle stream.
	cmd := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "color=c=black:s=64x36:d=5:r=5", "-i", srt, "-map", "0:v", "-map", "1:s", "-c:v", "mpeg4", "-c:s", "srt",
		"-metadata:s:s:0", "language=eng", "-metadata:s:s:0", "title=English SDH", mkv)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("could not build a test video: %v %s", err, out)
	}
	s, files, file := newService(t, "", nil)
	files.path = mkv
	ctx := context.Background()
	n, err := s.ScanEmbedded(ctx, file)
	if err != nil || n != 1 {
		t.Fatalf("scan: %v %d", err, n)
	}
	tracks, _ := s.Tracks(ctx, file)
	if len(tracks) != 1 || tracks[0].Language != "en" || !tracks[0].SDH || tracks[0].Origin != "embedded" || tracks[0].Format != "srt" {
		t.Fatalf("embedded track: %+v", tracks)
	}
	_ = s.SetOffset(ctx, tracks[0].ID, -500)
	vtt, err := s.VTT(ctx, tracks[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(vtt), "WEBVTT") || !strings.Contains(string(vtt), "00:00:00.500 --> 00:00:02.000\nHello there") {
		t.Errorf("extracted vtt: %q", vtt)
	}
	if err := s.Delete(ctx, tracks[0].ID); err == nil {
		t.Error("embedded tracks must not be deletable")
	}
	// Scanning twice does not duplicate rows.
	if n, _ := s.ScanEmbedded(ctx, file); n != 1 {
		t.Errorf("rescan: %d", n)
	}
	if tracks, _ := s.Tracks(ctx, file); len(tracks) != 1 {
		t.Errorf("rescan duplicated tracks: %d", len(tracks))
	}
}
