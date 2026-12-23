// Package logx provides structured logging with secret redaction. Every log
// line, live SSE log event and support bundle passes through Redact.
package logx

import (
	"context"
	"io"
	"log/slog"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/usersaynoso/marrow/internal/events"
)

var (
	mu      sync.RWMutex
	secrets []string // known secret values, longest first

	patterns = []*regexp.Regexp{
		// key=value pairs in URLs and form bodies
		regexp.MustCompile(`(?i)\b(api[_-]?key|apikey|token|passkey|password|passwd|pass|secret|access_token|refresh_token|client_secret|authkey|auth|sid|rsskey|torrent_pass|uid|pk)=([^&\s"']+)`),
		// JSON string fields
		regexp.MustCompile(`(?i)"(api[_-]?key|apikey|token|password|secret|client_secret|access_token|refresh_token|passkey|bot_token|webhook_url)"\s*:\s*"([^"]*)"`),
		// Authorization headers
		regexp.MustCompile(`(?i)\b(authorization|x-api-key|x-plex-token|x-emby-token)(:\s*)(bearer\s+|basic\s+)?(\S+)`),
		// userinfo in URLs
		regexp.MustCompile(`(://[^/\s:@]+):([^@/\s]+)@`),
	}
	// Cloudflare tunnel tokens and other JWT-shaped strings.
	jwtish = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{16,}(?:\.[A-Za-z0-9_-]+){0,2}`)
)

const mask = "[redacted]"

// RegisterSecret adds a literal value that must never appear in output.
// Values shorter than 6 characters are ignored to avoid masking ordinary text.
func RegisterSecret(v string) {
	v = strings.TrimSpace(v)
	if len(v) < 6 {
		return
	}
	mu.Lock()
	defer mu.Unlock()
	for _, s := range secrets {
		if s == v {
			return
		}
	}
	secrets = append(secrets, v)
	sort.Slice(secrets, func(i, j int) bool { return len(secrets[i]) > len(secrets[j]) })
}

// Redact removes registered secrets and secret-shaped substrings from s.
func Redact(s string) string {
	mu.RLock()
	for _, sec := range secrets {
		if strings.Contains(s, sec) {
			s = strings.ReplaceAll(s, sec, mask)
		}
	}
	mu.RUnlock()
	s = patterns[0].ReplaceAllString(s, "$1="+mask)
	s = patterns[1].ReplaceAllString(s, `"$1":"`+mask+`"`)
	s = patterns[2].ReplaceAllString(s, "$1$2$3"+mask)
	s = patterns[3].ReplaceAllString(s, "$1:"+mask+"@")
	s = jwtish.ReplaceAllString(s, mask)
	return s
}

// Entry is a log line as sent to SSE subscribers.
type Entry struct {
	Level   string         `json:"level"`
	Message string         `json:"message"`
	Attrs   map[string]any `json:"attrs,omitempty"`
}

type handler struct {
	inner slog.Handler
	hub   *events.Hub
	attrs []slog.Attr
	group string
}

func (h *handler) Enabled(ctx context.Context, l slog.Level) bool { return h.inner.Enabled(ctx, l) }

func redactValue(v slog.Value) slog.Value {
	switch v.Kind() {
	case slog.KindString:
		return slog.StringValue(Redact(v.String()))
	case slog.KindAny:
		if e, ok := v.Any().(error); ok && e != nil {
			return slog.StringValue(Redact(e.Error()))
		}
		if s, ok := v.Any().(interface{ String() string }); ok {
			return slog.StringValue(Redact(s.String()))
		}
	case slog.KindGroup:
		as := v.Group()
		out := make([]slog.Attr, len(as))
		for i, a := range as {
			out[i] = slog.Attr{Key: a.Key, Value: redactValue(a.Value)}
		}
		return slog.GroupValue(out...)
	}
	return v
}

func (h *handler) Handle(ctx context.Context, r slog.Record) error {
	nr := slog.NewRecord(r.Time, r.Level, Redact(r.Message), r.PC)
	attrs := map[string]any{}
	add := func(a slog.Attr) {
		a.Value = redactValue(a.Value.Resolve())
		nr.AddAttrs(a)
		attrs[a.Key] = a.Value.Any()
	}
	for _, a := range h.attrs {
		attrs[a.Key] = a.Value.Any()
	}
	r.Attrs(func(a slog.Attr) bool { add(a); return true })
	if h.hub != nil {
		h.hub.Publish(events.TopicLog, Entry{Level: r.Level.String(), Message: nr.Message, Attrs: attrs})
	}
	return h.inner.Handle(ctx, nr)
}

func (h *handler) WithAttrs(as []slog.Attr) slog.Handler {
	red := make([]slog.Attr, len(as))
	for i, a := range as {
		red[i] = slog.Attr{Key: a.Key, Value: redactValue(a.Value.Resolve())}
	}
	return &handler{inner: h.inner.WithAttrs(red), hub: h.hub, attrs: append(append([]slog.Attr{}, h.attrs...), red...), group: h.group}
}

func (h *handler) WithGroup(name string) slog.Handler {
	return &handler{inner: h.inner.WithGroup(name), hub: h.hub, attrs: h.attrs, group: name}
}

// New builds a redacting JSON logger that also streams to the hub.
func New(w io.Writer, level string, hub *events.Hub) *slog.Logger {
	var lv slog.Level
	switch strings.ToLower(level) {
	case "debug":
		lv = slog.LevelDebug
	case "warn":
		lv = slog.LevelWarn
	case "error":
		lv = slog.LevelError
	}
	return slog.New(&handler{inner: slog.NewJSONHandler(w, &slog.HandlerOptions{Level: lv}), hub: hub})
}
