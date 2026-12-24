// Package events is the in-process pub/sub hub behind the SSE endpoint and
// the notification dispatcher.
package events

import (
	"sync"
	"sync/atomic"
	"time"
)

// Topics published on the hub.
const (
	TopicLog          = "log"
	TopicQueue        = "queue"
	TopicMedia        = "media"
	TopicRequest      = "request"
	TopicHealth       = "health"
	TopicTunnel       = "tunnel"
	TopicNotification = "notify" // Data is a Notification
	TopicTask         = "task"
	TopicWatched      = "watched" // Data is Private
)

// Event is one message on the hub.
type Event struct {
	ID    int64  `json:"id"`
	Topic string `json:"topic"`
	Time  int64  `json:"time"`
	Data  any    `json:"data"`
}

// Private is event data meant for one person. It is sent to nobody else.
type Private interface{ ForUser() int64 }

// Notification is the payload for TopicNotification. Kind is one of
// grab, upgrade, failure, tunnel_down, import, request, health.
type Notification struct {
	Kind    string         `json:"kind"`
	Title   string         `json:"title"`
	Message string         `json:"message"`
	Fields  map[string]any `json:"fields,omitempty"`
}

// Hub fans events out to subscribers. Slow subscribers drop events rather
// than block publishers.
type Hub struct {
	mu   sync.RWMutex
	subs map[int64]chan Event
	seq  atomic.Int64
	ring []Event // recent log events for late joiners
}

func NewHub() *Hub { return &Hub{subs: map[int64]chan Event{}} }

const ringSize = 1000

// Publish sends an event to every subscriber.
func (h *Hub) Publish(topic string, data any) {
	ev := Event{ID: h.seq.Add(1), Topic: topic, Time: time.Now().UnixMilli(), Data: data}
	h.mu.Lock()
	if topic == TopicLog {
		h.ring = append(h.ring, ev)
		if len(h.ring) > ringSize {
			h.ring = h.ring[len(h.ring)-ringSize:]
		}
	}
	for _, ch := range h.subs {
		select {
		case ch <- ev:
		default:
		}
	}
	h.mu.Unlock()
}

// Notify publishes a user-facing notification.
func (h *Hub) Notify(kind, title, message string, fields map[string]any) {
	h.Publish(TopicNotification, Notification{Kind: kind, Title: title, Message: message, Fields: fields})
}

// Subscribe returns a channel of events and a cancel function.
func (h *Hub) Subscribe(buffer int) (<-chan Event, func()) {
	ch := make(chan Event, buffer)
	id := h.seq.Add(1)
	h.mu.Lock()
	h.subs[id] = ch
	h.mu.Unlock()
	return ch, func() {
		h.mu.Lock()
		if _, ok := h.subs[id]; ok {
			delete(h.subs, id)
			close(ch)
		}
		h.mu.Unlock()
	}
}

// RecentLogs returns the buffered log events, oldest first.
func (h *Hub) RecentLogs() []Event {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return append([]Event(nil), h.ring...)
}
