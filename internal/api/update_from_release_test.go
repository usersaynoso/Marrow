package api

import (
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/usersaynoso/marrow/internal/app"
	"github.com/usersaynoso/marrow/internal/config"
	"github.com/usersaynoso/marrow/internal/testutil"
)

// The whole of what an update is for: a data folder left by each release, this
// version started on it, and everything still there and working.
func TestEveryReleaseUpdatesAndWorks(t *testing.T) {
	for _, r := range testutil.Releases(t) {
		t.Run(r.Version, func(t *testing.T) {
			dir := r.Build(t)
			a, err := app.New(config.Config{DataDir: dir, DBPath: filepath.Join(dir, "marrow.db"), LogLevel: "error", FFmpegPath: "ffmpeg", FFprobePath: "ffprobe"})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(a.Close)
			s := New(a, fstest.MapFS{"index.html": {Data: []byte("<html>spa</html>")}})
			// Still signed in from before the update.
			e := &testEnv{t: t, app: a, srv: s, h: s.Handler(), remote: "192.168.1.4:5000", cookie: "upgrade-session-token"}

			for path, want := range map[string]string{
				"/status":               `"username":"admin"`,
				"/me":                   `"theme_mode":"dark"`,
				"/me/api-keys":          "Seerr",
				"/me/trakt":             "",
				"/users":                "Zoë",
				"/api-keys":             "Seerr",
				"/audit":                "user.create",
				"/library?type=movie":   "The Matrix",
				"/library?type=tv":      "Breaking Bad",
				"/library/options":      "",
				"/library/2":            "Cat's in the Bag...",
				"/library/2/watched":    "",
				"/library/2/downloads":  "",
				"/library/1/neighbours": "",
				"/files/1/subtitles":    "",
				"/watched/continue":     "",
				"/wanted":               "",
				"/wanted/count":         "",
				"/wanted/titles":        "",
				"/calendar?from=2008-01-01&to=2008-02-28": "",
				"/queue":                 "Breaking.Bad.S01E02.1080p.WEB-DL-GRP",
				"/history":               "The.Matrix.1999.1080p.BluRay.x265-GRP",
				"/history/events":        "",
				"/blocklist":             "Breaking.Bad.S01E02.CAM",
				"/trash":                 "old.mkv",
				"/requests":              "Inception",
				"/requests/quota":        "",
				"/presets":               "My own preset",
				"/portal":                "",
				"/portal/settings":       "",
				"/backups":               `"interval_hours":12`,
				"/tunnel":                "marrow.example.com",
				"/tasks":                 "",
				"/updates":               "",
				"/naming":                "",
				"/doctor/summary":        "",
				"/settings/auth":         "10.0.0.0/8",
				"/settings/downloads":    `"stall_minutes":45`,
				"/settings/files":        `"trash_days":21`,
				"/settings/requests":     `"default_quota":5`,
				"/settings/metadata":     "",
				"/settings/subtitles":    `"fr"`,
				"/settings/trakt":        `{"built_in":false,"enabled":true}`,
				"/indexers":              "My indexer",
				"/download-clients":      "qBittorrent",
				"/storage-backends":      "NAS",
				"/root-folders":          "/media/films",
				"/notification-channels": "Phone",
				"/media-servers":         "Jellyfin",
				"/import-lists":          "Watchlist",
				"/exclusions":            "Fight Club",
			} {
				res := e.do("GET", "/api/v1"+path, nil, nil)
				if res.code != 200 {
					t.Errorf("GET %s: %d %s", path, res.code, res.body)
				} else if !strings.Contains(string(res.body), want) {
					t.Errorf("GET %s has no %s: %s", path, want, res.body)
				}
				if strings.Contains(string(res.body), "upgrade-secret") {
					t.Errorf("GET %s gives a secret away", path)
				}
			}

			// Passwords and API keys still work, and sealed values still open.
			e.cookie = ""
			if res := e.do("POST", "/api/v1/auth/login", map[string]any{"username": "child", "password": "a-long-password"}, nil); res.code != 200 {
				t.Errorf("signing in: %d %s", res.code, res.body)
			}
			e.cookie = ""
			if res := e.do("GET", "/api/v1/users", nil, map[string]string{"X-Api-Key": "mrw_upgrade-api-key"}); res.code != 200 {
				t.Errorf("API key: %d %s", res.code, res.body)
			}
			for _, q := range []string{`SELECT config_enc FROM indexers`, `SELECT config_enc FROM download_clients`, `SELECT config_enc FROM notification_channels`, `SELECT token_enc FROM tunnel_config`} {
				var sealed string
				if err := a.DB.QueryRow(q).Scan(&sealed); err != nil {
					t.Fatal(err)
				}
				if plain, err := a.Box.Decrypt(sealed); err != nil || !strings.Contains(plain, "upgrade-secret") {
					t.Errorf("%s: %q %v", q, plain, err)
				}
			}
		})
	}
}
