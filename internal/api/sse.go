package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/usersaynoso/marrow/internal/auth"
	"github.com/usersaynoso/marrow/internal/events"
)

// topicRole is the least role allowed to subscribe to each topic.
var topicRole = map[string]auth.Role{
	events.TopicQueue:   auth.RoleViewer,
	events.TopicMedia:   auth.RoleViewer,
	events.TopicRequest: auth.RoleViewer,
	events.TopicHealth:  auth.RoleViewer,
	events.TopicWatched: auth.RoleViewer,
	events.TopicTask:    auth.RoleEditor,
	// Grab and failure notices name releases: editors and above.
	events.TopicNotification: auth.RoleEditor,
	events.TopicLog:          auth.RoleAdmin,
	events.TopicTunnel:       auth.RoleAdmin,
}

// getEvents streams hub events as Server-Sent Events. ?topics= narrows the
// stream; topics the caller's role may not see are dropped silently.
func (s *Server) getEvents(w http.ResponseWriter, r *http.Request) error {
	fl, okF := w.(http.Flusher)
	if !okF {
		return errf(http.StatusInternalServerError, "streaming unsupported")
	}
	p := principalOf(r)
	var want []string
	if t := r.URL.Query().Get("topics"); t != "" {
		want = strings.Split(t, ",")
	}
	allowed := func(topic string) bool {
		min, known := topicRole[topic]
		if !known || !p.Role.AtLeast(min) {
			return false
		}
		return len(want) == 0 || slices.Contains(want, topic)
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	send := func(ev events.Event) {
		b, err := json.Marshal(ev.Data)
		if err != nil {
			return
		}
		fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", ev.ID, ev.Topic, b)
	}
	ch, cancel := s.Hub.Subscribe(256)
	defer cancel()
	if allowed(events.TopicLog) {
		for _, ev := range s.Hub.RecentLogs() {
			send(ev)
		}
	}
	fmt.Fprint(w, ": connected\n\n")
	fl.Flush()

	beat := time.NewTicker(20 * time.Second)
	defer beat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return nil
		case <-beat.C:
			fmt.Fprint(w, ": ping\n\n")
			fl.Flush()
		case ev, open := <-ch:
			if !open {
				return nil
			}
			if to, private := ev.Data.(events.Private); private && to.ForUser() != p.UserID {
				continue
			}
			if allowed(ev.Topic) {
				send(ev)
				fl.Flush()
			}
		}
	}
}
