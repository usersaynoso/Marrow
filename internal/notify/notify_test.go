package notify

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/events"
	"github.com/usersaynoso/marrow/internal/secrets"
)

type hit struct {
	path, ctype, body string
	hdr               http.Header
}

// rewrite sends every request to the test server, keeping the original host
// in a header so hosted services (Telegram, Pushover) can be checked too.
type rewrite struct{ to *url.URL }

func (r rewrite) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set("X-Original-Host", req.URL.Host)
	req.URL.Scheme, req.URL.Host = r.to.Scheme, r.to.Host
	return http.DefaultTransport.RoundTrip(req)
}

type recorder struct {
	mu   sync.Mutex
	hits []hit
}

func (r *recorder) all() []hit {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]hit(nil), r.hits...)
}

func (r *recorder) reset() {
	r.mu.Lock()
	r.hits = nil
	r.mu.Unlock()
}

func setup(t *testing.T, status func(n int) int) (*Service, *recorder) {
	t.Helper()
	rec := &recorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		rec.mu.Lock()
		rec.hits = append(rec.hits, hit{r.URL.Path, r.Header.Get("Content-Type"), string(b), r.Header.Clone()})
		n := len(rec.hits)
		rec.mu.Unlock()
		code := 200
		if status != nil {
			code = status(n)
		}
		w.WriteHeader(code)
		io.WriteString(w, `{"error":"nope"}`)
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	d, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	box := secrets.NewWithKey(make([]byte, 32))
	return &Service{DB: d, Box: box, Hub: events.NewHub(), Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Instance: "nas",
		Client: &http.Client{Transport: rewrite{u}, Timeout: 5 * time.Second}}, rec
}

func TestEveryChannelShape(t *testing.T) {
	s, hits := setup(t, nil)
	n := events.Notification{Kind: "failure", Title: "Download failed", Message: "The Matrix: stalled"}
	cases := []struct {
		kind string
		cfg  map[string]any
		want func(t *testing.T, h hit)
	}{
		{"discord", map[string]any{"webhook_url": "https://discord.com/api/webhooks/1/abc"}, func(t *testing.T, h hit) {
			var b struct {
				Embeds []struct {
					Title, Description string
					Color              int
				}
			}
			json.Unmarshal([]byte(h.body), &b)
			if h.path != "/api/webhooks/1/abc" || len(b.Embeds) != 1 || b.Embeds[0].Title != "Download failed · nas" || b.Embeds[0].Description != "The Matrix: stalled" || b.Embeds[0].Color != 0xE5484D {
				t.Errorf("discord: %+v %s", h, h.body)
			}
		}},
		{"slack", map[string]any{"webhook_url": "https://hooks.slack.com/services/T/B/x"}, func(t *testing.T, h hit) {
			if h.path != "/services/T/B/x" || !strings.Contains(h.body, `"text":"*Download failed · nas*\nThe Matrix: stalled"`) {
				t.Errorf("slack: %s", h.body)
			}
		}},
		{"telegram", map[string]any{"bot_token": "123:ABC", "chat_id": "-100"}, func(t *testing.T, h hit) {
			if h.path != "/bot123:ABC/sendMessage" || h.hdr.Get("X-Original-Host") != "api.telegram.org" || !strings.Contains(h.body, `"chat_id":"-100"`) {
				t.Errorf("telegram: %s %s", h.path, h.body)
			}
		}},
		{"pushover", map[string]any{"app_token": "app", "user_key": "usr"}, func(t *testing.T, h hit) {
			f, _ := url.ParseQuery(h.body)
			if h.hdr.Get("X-Original-Host") != "api.pushover.net" || f.Get("token") != "app" || f.Get("user") != "usr" || f.Get("priority") != "1" || f.Get("message") != "The Matrix: stalled" {
				t.Errorf("pushover: %s", h.body)
			}
		}},
		{"ntfy", map[string]any{"topic": "marrow", "token": "tk_1"}, func(t *testing.T, h hit) {
			if h.hdr.Get("X-Original-Host") != "ntfy.sh" || h.path != "/" || h.hdr.Get("Authorization") != "Bearer tk_1" || !strings.Contains(h.body, `"topic":"marrow"`) || !strings.Contains(h.body, `"priority":4`) {
				t.Errorf("ntfy: %+v", h)
			}
		}},
		{"gotify", map[string]any{"url": "http://gotify.lan/", "app_token": "A1"}, func(t *testing.T, h hit) {
			if h.path != "/message" || h.hdr.Get("X-Gotify-Key") != "A1" || !strings.Contains(h.body, `"priority":8`) {
				t.Errorf("gotify: %+v", h)
			}
		}},
		{"webhook", map[string]any{"url": "http://hook.lan/in", "secret": "s3"}, func(t *testing.T, h hit) {
			mac := hmac.New(sha256.New, []byte("s3"))
			mac.Write([]byte(h.body))
			if h.path != "/in" || h.hdr.Get("X-Marrow-Signature") != "sha256="+hex.EncodeToString(mac.Sum(nil)) || !strings.Contains(h.body, `"event":"failure"`) || !strings.Contains(h.body, `"instance":"nas"`) {
				t.Errorf("webhook: %+v", h)
			}
		}},
	}
	for _, c := range cases {
		hits.reset()
		if err := s.Send(context.Background(), c.kind, c.cfg, n); err != nil {
			t.Errorf("%s: %v", c.kind, err)
			continue
		}
		if len(hits.all()) != 1 {
			t.Errorf("%s: %d requests", c.kind, len(hits.all()))
			continue
		}
		c.want(t, hits.all()[0])
	}
	if len(cases) != len(Kinds) {
		t.Errorf("%d kinds, %d tested", len(Kinds), len(cases))
	}
}

func TestValidate(t *testing.T) {
	bad := map[string]map[string]any{
		"discord":  {"webhook_url": "discord.com/x"},
		"slack":    {},
		"telegram": {"bot_token": "x"},
		"pushover": {"user_key": "x"},
		"ntfy":     {"url": "https://ntfy.sh"},
		"gotify":   {"url": "ftp://x", "app_token": "a"},
		"webhook":  {"url": ""},
		"carrier":  {"pigeon": "yes"},
	}
	for kind, cfg := range bad {
		if err := Validate(kind, cfg); err == nil {
			t.Errorf("%s %v accepted", kind, cfg)
		}
	}
}

func TestRetryAndErrorsHideTheAddress(t *testing.T) {
	// Two server errors, then success.
	s, hits := setup(t, func(n int) int {
		if n < 3 {
			return 502
		}
		return 204
	})
	if testing.Short() {
		t.Skip("waits for retries")
	}
	if err := s.Send(context.Background(), "discord", map[string]any{"webhook_url": "https://discord.com/api/webhooks/1/secret-part"}, events.Notification{Kind: "grab", Title: "x"}); err != nil {
		t.Fatalf("should succeed on the third try: %v", err)
	}
	if len(hits.all()) != 3 {
		t.Errorf("%d attempts", len(hits.all()))
	}
	// A 4xx is final and its message never includes the webhook address.
	s2, hits2 := setup(t, func(int) int { return 404 })
	err := s2.Send(context.Background(), "discord", map[string]any{"webhook_url": "https://discord.com/api/webhooks/1/secret-part"}, events.Notification{Kind: "grab", Title: "x"})
	if err == nil || len(hits2.all()) != 1 || strings.Contains(err.Error(), "secret-part") || !strings.Contains(err.Error(), "404") {
		t.Errorf("4xx: %v after %d attempts", err, len(hits2.all()))
	}
	// Unreachable: still no address in the message.
	s3, _ := setup(t, nil)
	s3.Client = &http.Client{Timeout: time.Second}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	err = s3.Send(ctx, "webhook", map[string]any{"url": "http://127.0.0.1:1/secret-part"}, events.Notification{Kind: "grab", Title: "x"})
	if err == nil || strings.Contains(err.Error(), "secret-part") {
		t.Errorf("unreachable: %v", err)
	}
}

func TestDispatchHonoursSubscriptions(t *testing.T) {
	s, hits := setup(t, nil)
	ctx := context.Background()
	add := func(name, kind string, cfg map[string]any, evs string, enabled int) {
		enc, _ := s.Box.EncryptJSON(cfg)
		if _, err := s.DB.ExecContext(ctx, `INSERT INTO notification_channels (name, kind, config_enc, events_json, enabled) VALUES (?, ?, ?, ?, ?)`, name, kind, enc, evs, enabled); err != nil {
			t.Fatal(err)
		}
	}
	add("grabs", "webhook", map[string]any{"url": "http://a.lan/grabs"}, `["grab"]`, 1)
	add("failures", "webhook", map[string]any{"url": "http://a.lan/failures"}, `["failure","grab"]`, 1)
	add("off", "webhook", map[string]any{"url": "http://a.lan/off"}, `["grab","failure"]`, 0)

	s.Dispatch(ctx, events.Notification{Kind: "failure", Title: "x"})
	if len(hits.all()) != 1 || hits.all()[0].path != "/failures" {
		t.Fatalf("failure went to %+v", hits.all())
	}
	hits.reset()
	s.Dispatch(ctx, events.Notification{Kind: "info", Title: "x"})
	s.Dispatch(ctx, events.Notification{Kind: "import", Title: "x"})
	if len(hits.all()) != 0 {
		t.Errorf("unsubscribed kinds were sent: %+v", hits.all())
	}

	// Through the hub, in order.
	rctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go s.Run(rctx)
	time.Sleep(50 * time.Millisecond)
	s.Hub.Notify("grab", "one", "", nil)
	s.Hub.Notify("grab", "two", "", nil)
	deadline := time.Now().Add(3 * time.Second)
	for len(hits.all()) < 4 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if len(hits.all()) != 4 || !strings.Contains(hits.all()[0].body, `"title":"one"`) || !strings.Contains(hits.all()[3].body, `"title":"two"`) {
		t.Errorf("hub delivery: %d hits", len(hits.all()))
	}
}
