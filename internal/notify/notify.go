// Package notify sends Marrow's events to the places people actually look:
// Discord, Telegram, Slack, Pushover, ntfy, Gotify, or any webhook.
package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/events"
	"github.com/usersaynoso/marrow/internal/netguard"
	"github.com/usersaynoso/marrow/internal/secrets"
)

// Kinds are the supported channel types.
var Kinds = []string{"discord", "telegram", "slack", "pushover", "ntfy", "gotify", "webhook"}

// Event describes something a channel can subscribe to.
type Event struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// Events are the kinds of notification a channel can ask for. "info" events
// stay in the browser and are never sent anywhere.
var Events = []Event{
	{"grab", "A release is grabbed"},
	{"import", "A download is imported"},
	{"upgrade", "A file is replaced by a better one"},
	{"failure", "A download or indexer fails"},
	{"request", "Someone asks for a title"},
	{"request_available", "A requested title is ready"},
	{"tunnel_down", "The remote access tunnel goes down"},
	{"health", "A health check starts failing"},
	{"backup", "A backup fails"},
}

// DefaultEvents is what a new channel listens for.
var DefaultEvents = []string{"grab", "upgrade", "failure", "tunnel_down"}

// Channel is one configured destination.
type Channel struct {
	ID     int64
	Name   string
	Kind   string
	Config map[string]any
	Events []string
}

// Service delivers notifications.
type Service struct {
	DB  *db.DB
	Box *secrets.Box
	Log *slog.Logger
	Hub *events.Hub
	// Client overrides the HTTP client, for tests.
	Client *http.Client
	// Instance names this server in messages, e.g. its hostname.
	Instance string
}

func str(cfg map[string]any, k string) string {
	v, _ := cfg[k].(string)
	return strings.TrimSpace(v)
}

func httpURL(v string) bool {
	u, err := url.Parse(v)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// Validate checks a channel's settings without contacting anything.
func Validate(kind string, cfg map[string]any) error {
	need := func(k, label string) error {
		if str(cfg, k) == "" {
			return fmt.Errorf("%s is required", label)
		}
		return nil
	}
	needURL := func(k, label string) error {
		if !httpURL(str(cfg, k)) {
			return fmt.Errorf("%s must be a full http or https address", label)
		}
		return nil
	}
	switch kind {
	case "discord", "slack":
		return needURL("webhook_url", "the webhook address")
	case "telegram":
		return errors.Join(need("bot_token", "the bot token"), need("chat_id", "the chat ID"))
	case "pushover":
		return errors.Join(need("app_token", "the application token"), need("user_key", "the user key"))
	case "ntfy":
		if u := str(cfg, "url"); u != "" && !httpURL(u) {
			return errors.New("the server address must be a full http or https address")
		}
		return need("topic", "the topic")
	case "gotify":
		return errors.Join(needURL("url", "the server address"), need("app_token", "the application token"))
	case "webhook":
		return needURL("url", "the address")
	}
	return fmt.Errorf("the channel type must be one of: %s", strings.Join(Kinds, ", "))
}

// client picks the outbound policy: hosted services must be on the public
// internet; self-hosted ones may be on the LAN.
func (s *Service) client(kind string) *http.Client {
	if s.Client != nil {
		return s.Client
	}
	switch kind {
	case "ntfy", "gotify", "webhook":
		return netguard.Default(netguard.LAN)
	}
	return netguard.Default(netguard.Public)
}

// priority maps a notification kind to "is this bad news".
func urgent(kind string) bool {
	return kind == "failure" || kind == "tunnel_down" || kind == "health" || kind == "backup"
}

type request struct {
	method, url string
	header      map[string]string
	body        []byte
}

// build turns a notification into the HTTP request a channel wants.
func (s *Service) build(kind string, cfg map[string]any, n events.Notification) (request, error) {
	title := n.Title
	if s.Instance != "" {
		title = n.Title + " · " + s.Instance
	}
	js := func(v any) []byte { b, _ := json.Marshal(v); return b }
	jsonHdr := map[string]string{"Content-Type": "application/json"}
	switch kind {
	case "discord":
		colour := 0x58A8FF
		if urgent(n.Kind) {
			colour = 0xE5484D
		} else if n.Kind == "import" || n.Kind == "upgrade" || n.Kind == "request_available" {
			colour = 0x30A46C
		}
		return request{"POST", str(cfg, "webhook_url"), jsonHdr, js(map[string]any{
			"username": "Marrow",
			"embeds":   []map[string]any{{"title": cut(title, 250), "description": cut(n.Message, 3500), "color": colour}},
		})}, nil
	case "slack":
		return request{"POST", str(cfg, "webhook_url"), jsonHdr, js(map[string]any{"text": "*" + title + "*\n" + n.Message})}, nil
	case "telegram":
		return request{"POST", "https://api.telegram.org/bot" + url.PathEscape(str(cfg, "bot_token")) + "/sendMessage", jsonHdr, js(map[string]any{
			"chat_id": str(cfg, "chat_id"), "text": title + "\n" + cut(n.Message, 3800), "disable_web_page_preview": true,
		})}, nil
	case "pushover":
		form := url.Values{"token": {str(cfg, "app_token")}, "user": {str(cfg, "user_key")}, "title": {cut(title, 250)}, "message": {cut(firstOf(n.Message, n.Title), 1000)}}
		if urgent(n.Kind) {
			form.Set("priority", "1")
		}
		return request{"POST", "https://api.pushover.net/1/messages.json", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(form.Encode())}, nil
	case "ntfy":
		base := firstOf(strings.TrimRight(str(cfg, "url"), "/"), "https://ntfy.sh")
		hdr := map[string]string{"Content-Type": "application/json"}
		if t := str(cfg, "token"); t != "" {
			hdr["Authorization"] = "Bearer " + t
		}
		prio := 3
		if urgent(n.Kind) {
			prio = 4
		}
		// Publishing as JSON to the server root keeps non-ASCII titles intact.
		return request{"POST", base + "/", hdr, js(map[string]any{"topic": str(cfg, "topic"), "title": title, "message": firstOf(n.Message, n.Title), "priority": prio, "tags": []string{n.Kind}})}, nil
	case "gotify":
		prio := 4
		if urgent(n.Kind) {
			prio = 8
		}
		hdr := map[string]string{"Content-Type": "application/json", "X-Gotify-Key": str(cfg, "app_token")}
		return request{"POST", strings.TrimRight(str(cfg, "url"), "/") + "/message", hdr, js(map[string]any{"title": title, "message": firstOf(n.Message, n.Title), "priority": prio})}, nil
	case "webhook":
		body := js(map[string]any{"event": n.Kind, "title": n.Title, "message": n.Message, "fields": n.Fields, "instance": s.Instance, "time": time.Now().UTC().Format(time.RFC3339)})
		hdr := map[string]string{"Content-Type": "application/json", "User-Agent": "Marrow"}
		if secret := str(cfg, "secret"); secret != "" {
			mac := hmac.New(sha256.New, []byte(secret))
			mac.Write(body)
			hdr["X-Marrow-Signature"] = "sha256=" + hex.EncodeToString(mac.Sum(nil))
		}
		return request{"POST", str(cfg, "url"), hdr, body}, nil
	}
	return request{}, fmt.Errorf("unknown channel type %q", kind)
}

func cut(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

func firstOf(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// Send delivers one notification to one channel.
func (s *Service) Send(ctx context.Context, kind string, cfg map[string]any, n events.Notification) error {
	if err := Validate(kind, cfg); err != nil {
		return err
	}
	rq, err := s.build(kind, cfg, n)
	if err != nil {
		return err
	}
	var last error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(attempt) * 2 * time.Second):
			}
		}
		retry, err := s.do(ctx, kind, rq)
		if err == nil {
			return nil
		}
		last = err
		if !retry {
			break
		}
	}
	return last
}

func (s *Service) do(ctx context.Context, kind string, rq request) (retry bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, rq.method, rq.url, bytes.NewReader(rq.body))
	if err != nil {
		return false, errors.New("the address is not valid")
	}
	for k, v := range rq.header {
		req.Header.Set(k, v)
	}
	resp, err := s.client(kind).Do(req)
	if err != nil {
		if errors.Is(err, netguard.ErrBlocked) {
			return false, errors.New("that address is not allowed: hosted services must be reached over the public internet")
		}
		// Never echo the URL: for most channels it is the credential.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return true, fmt.Errorf("could not reach the service: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return false, nil
	}
	msg := strings.TrimSpace(string(body))
	if len(msg) > 200 {
		msg = msg[:200]
	}
	err = fmt.Errorf("the service answered %d: %s", resp.StatusCode, firstOf(msg, http.StatusText(resp.StatusCode)))
	return resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500, err
}

// Test sends a sample message.
func (s *Service) Test(ctx context.Context, kind string, cfg map[string]any) error {
	return s.Send(ctx, kind, cfg, events.Notification{Kind: "test", Title: "Marrow can reach you here", Message: "This is a test message. Real ones will look like this."})
}

// Channels returns the enabled channels.
func (s *Service) Channels(ctx context.Context) ([]Channel, error) {
	rows, err := s.DB.Rows(ctx, `SELECT id, name, kind, config_enc, events_json FROM notification_channels WHERE enabled = 1 ORDER BY id`)
	if err != nil {
		return nil, err
	}
	out := make([]Channel, 0, len(rows))
	for _, r := range rows {
		c := Channel{Config: map[string]any{}}
		c.ID, _ = r["id"].(int64)
		c.Name, _ = r["name"].(string)
		c.Kind, _ = r["kind"].(string)
		if enc, _ := r["config_enc"].(string); enc != "" {
			if err := s.Box.DecryptJSON(enc, &c.Config); err != nil {
				s.Log.Warn("notification channel settings could not be read", "channel", c.Name, "err", err)
				continue
			}
		}
		ev, _ := r["events_json"].(string)
		_ = json.Unmarshal([]byte(ev), &c.Events)
		out = append(out, c)
	}
	return out, nil
}

// Dispatch sends a notification to every channel subscribed to its kind.
func (s *Service) Dispatch(ctx context.Context, n events.Notification) {
	if n.Kind == "info" || n.Kind == "" {
		return
	}
	channels, err := s.Channels(ctx)
	if err != nil {
		s.Log.Warn("notification channels could not be loaded", "err", err)
		return
	}
	for _, c := range channels {
		if !slices.Contains(c.Events, n.Kind) {
			continue
		}
		if err := s.Send(ctx, c.Kind, c.Config, n); err != nil {
			s.Log.Warn("notification not delivered", "channel", c.Name, "kind", n.Kind, "err", err)
		}
	}
}

// Run delivers hub notifications until ctx ends.
func (s *Service) Run(ctx context.Context) {
	ch, cancel := s.Hub.Subscribe(256)
	defer cancel()
	// One worker keeps messages in order and a slow service from piling up
	// goroutines; the buffer absorbs bursts.
	queue := make(chan events.Notification, 256)
	go func() {
		for n := range queue {
			s.Dispatch(ctx, n)
		}
	}()
	defer close(queue)
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if ev.Topic != events.TopicNotification {
				continue
			}
			n, ok := ev.Data.(events.Notification)
			if !ok {
				continue
			}
			select {
			case queue <- n:
			default:
				s.Log.Warn("notification dropped: too many waiting", "kind", n.Kind)
			}
		}
	}
}
