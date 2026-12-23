package download

import "testing"

func TestQbittorrentAddAnswers(t *testing.T) {
	for body, refused := range map[string]bool{
		"Ok.":    false,
		"":       false,
		"Fails.": true,
		`{"added_torrent_ids":["abc"],"failure_count":0,"pending_count":0,"success_count":1}`: false,
		`{"added_torrent_ids":[],"failure_count":0,"pending_count":1,"success_count":0}`:      false,
		`{"added_torrent_ids":[],"failure_count":1,"pending_count":0,"success_count":0}`:      true,
	} {
		if got := qbitRefused([]byte(body)); got != refused {
			t.Errorf("%q: refused=%v, want %v", body, got, refused)
		}
	}
}
