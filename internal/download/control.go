package download

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Controller is a client that can hold a download, let it go again, and
// change where it stands in the client's queue. Every client but a watch
// folder is one.
type Controller interface {
	Pause(ctx context.Context, id string) error
	Resume(ctx context.Context, id string) error
	// Move sends a download to the front of the client's queue (top) or to
	// the back.
	Move(ctx context.Context, id string, top bool) error
}

// ------------------------------------------------------------ qBittorrent

func (q *qbittorrent) torrents(ctx context.Context, action, id string) error {
	_, err := q.call(ctx, func() (*http.Request, error) {
		form := url.Values{"hashes": {id}}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, q.url+"/api/v2/torrents/"+action, strings.NewReader(form.Encode()))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return req, nil
	})
	return err
}

// either tries the name qBittorrent 5 uses, then the one version 4 uses.
func (q *qbittorrent) either(ctx context.Context, now, before, id string) error {
	err := q.torrents(ctx, now, id)
	if err != nil && strings.Contains(err.Error(), "answered 404") {
		return q.torrents(ctx, before, id)
	}
	return err
}

func (q *qbittorrent) Pause(ctx context.Context, id string) error {
	return q.either(ctx, "stop", "pause", id)
}

func (q *qbittorrent) Resume(ctx context.Context, id string) error {
	return q.either(ctx, "start", "resume", id)
}

func (q *qbittorrent) Move(ctx context.Context, id string, top bool) error {
	action := "bottomPrio"
	if top {
		action = "topPrio"
	}
	err := q.torrents(ctx, action, id)
	if err != nil && strings.Contains(err.Error(), "answered 409") {
		return errors.New("qBittorrent has torrent queueing switched off, so there is no order to change. Switch it on in qBittorrent under Options, BitTorrent, Torrent Queueing")
	}
	return err
}

// ----------------------------------------------------------- Transmission

func (t *transmission) ids(ctx context.Context, method, id string) error {
	return t.rpc(ctx, method, map[string]any{"ids": []string{id}}, nil)
}

func (t *transmission) Pause(ctx context.Context, id string) error {
	return t.ids(ctx, "torrent-stop", id)
}

func (t *transmission) Resume(ctx context.Context, id string) error {
	return t.ids(ctx, "torrent-start", id)
}

func (t *transmission) Move(ctx context.Context, id string, top bool) error {
	if top {
		return t.ids(ctx, "queue-move-top", id)
	}
	return t.ids(ctx, "queue-move-bottom", id)
}

// ----------------------------------------------------------------- Deluge

func (d *deluge) Pause(ctx context.Context, id string) error {
	return d.call(ctx, "core.pause_torrent", []any{[]string{id}}, nil)
}

func (d *deluge) Resume(ctx context.Context, id string) error {
	return d.call(ctx, "core.resume_torrent", []any{[]string{id}}, nil)
}

func (d *deluge) Move(ctx context.Context, id string, top bool) error {
	if top {
		return d.call(ctx, "core.queue_top", []any{[]string{id}}, nil)
	}
	return d.call(ctx, "core.queue_bottom", []any{[]string{id}}, nil)
}

// --------------------------------------------------------------- rTorrent

func (r *rtorrent) Pause(ctx context.Context, id string) error {
	_, err := r.call(ctx, "d.stop", strings.ToUpper(id))
	return err
}

func (r *rtorrent) Resume(ctx context.Context, id string) error {
	_, err := r.call(ctx, "d.start", strings.ToUpper(id))
	return err
}

// Move sets rTorrent's own priority: it has no queue to reorder.
func (r *rtorrent) Move(ctx context.Context, id string, top bool) error {
	hash, level := strings.ToUpper(id), 1
	if top {
		level = 3
	}
	if _, err := r.call(ctx, "d.priority.set", hash, level); err != nil {
		return err
	}
	_, err := r.call(ctx, "d.update_priorities", hash)
	return err
}

// ----------------------------------------------------------------- SABnzbd

func (s *sabnzbd) queue(ctx context.Context, name, id, value2 string) error {
	p := url.Values{"mode": {"queue"}, "name": {name}, "value": {id}}
	if value2 != "" {
		p.Set("value2", value2)
	}
	return s.api(ctx, p, nil, "", nil)
}

func (s *sabnzbd) Pause(ctx context.Context, id string) error {
	return s.queue(ctx, "pause", id, "")
}

func (s *sabnzbd) Resume(ctx context.Context, id string) error {
	return s.queue(ctx, "resume", id, "")
}

// Move uses SABnzbd's priorities, which is how it orders its queue: high
// goes ahead of everything normal, low behind it.
func (s *sabnzbd) Move(ctx context.Context, id string, top bool) error {
	if top {
		return s.queue(ctx, "priority", id, "1")
	}
	return s.queue(ctx, "priority", id, "-1")
}

// ------------------------------------------------------------------ NZBGet

func (n *nzbget) edit(ctx context.Context, command, id string) error {
	nid, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return errors.New("not an NZBGet id")
	}
	var done bool
	if err := n.rpc(ctx, "editqueue", []any{command, "", []int64{nid}}, &done); err != nil {
		return err
	}
	if !done {
		return fmt.Errorf("NZBGet would not do that: the download may already have finished")
	}
	return nil
}

func (n *nzbget) Pause(ctx context.Context, id string) error {
	return n.edit(ctx, "GroupPause", id)
}

func (n *nzbget) Resume(ctx context.Context, id string) error {
	return n.edit(ctx, "GroupResume", id)
}

func (n *nzbget) Move(ctx context.Context, id string, top bool) error {
	if top {
		return n.edit(ctx, "GroupMoveTop", id)
	}
	return n.edit(ctx, "GroupMoveBottom", id)
}
