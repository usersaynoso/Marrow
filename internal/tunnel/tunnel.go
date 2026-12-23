// Package tunnel gives Marrow remote access through Cloudflare Tunnel. It
// runs and watches cloudflared, or keeps an eye on one the user runs
// themselves.
//
// Traffic from the tunnel reaches Marrow from 127.0.0.1 carrying Cloudflare's
// forwarding headers. The auth layer never treats such a request as local, so
// LAN trust and first-run setup stay closed to the internet.
package tunnel

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/events"
	"github.com/usersaynoso/marrow/internal/logx"
	"github.com/usersaynoso/marrow/internal/netguard"
	"github.com/usersaynoso/marrow/internal/secrets"
)

// Modes a tunnel can be in.
const (
	ModeOff      = "off"
	ModeToken    = "token"    // a named tunnel from the Cloudflare dashboard, run by Marrow
	ModeQuick    = "quick"    // a throwaway trycloudflare.com address, run by Marrow
	ModeExternal = "external" // cloudflared runs elsewhere; Marrow only watches
)

// Config is the saved tunnel configuration.
type Config struct {
	Mode       string `json:"mode"`
	Token      string `json:"token,omitempty"`
	HasToken   bool   `json:"has_token"`
	BinaryPath string `json:"binary_path"`
	Hostname   string `json:"hostname"`
}

// Status is the tunnel's live state.
type Status struct {
	Mode        string `json:"mode"`
	State       string `json:"state"` // off, starting, connected, down, error
	URL         string `json:"url"`
	Connections int    `json:"connections"`
	Error       string `json:"error"`
	Since       int64  `json:"since"`
	Binary      string `json:"binary"`
	Version     string `json:"version"`
	Restarts    int    `json:"restarts"`
}

// Service supervises the tunnel.
type Service struct {
	DB  *db.DB
	Box *secrets.Box
	Log *slog.Logger
	Hub *events.Hub
	// Local is the address cloudflared should forward to, e.g.
	// http://127.0.0.1:7373.
	Local string
	// Find overrides binary discovery, for tests.
	Find func(configured string) (string, error)
	// HTTP checks an external tunnel's hostname.
	HTTP *http.Client
	// Backoff is the first restart delay (doubling to five minutes).
	Backoff time.Duration

	mu      sync.Mutex
	status  Status
	cancel  context.CancelFunc
	done    chan struct{}
	root    context.Context
	alerted bool
}

// Load reads the saved configuration. The token is returned only when
// withToken is set.
func (s *Service) Load(ctx context.Context, withToken bool) (Config, error) {
	var c Config
	var enc string
	err := s.DB.QueryRowContext(ctx, `SELECT mode, token_enc, binary_path, hostname FROM tunnel_config WHERE id = 1`).Scan(&c.Mode, &enc, &c.BinaryPath, &c.Hostname)
	if err != nil {
		return c, err
	}
	c.HasToken = enc != ""
	if withToken && enc != "" {
		var t struct {
			Token string `json:"token"`
		}
		if err := s.Box.DecryptJSON(enc, &t); err != nil {
			return c, errors.New("the saved tunnel token cannot be read with this master key")
		}
		c.Token = t.Token
	}
	return c, nil
}

var reHost = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$`)

// cleanHost accepts "media.example.com" or a pasted https:// address.
func cleanHost(v string) (string, error) {
	v = strings.ToLower(strings.TrimSpace(v))
	v = strings.TrimPrefix(strings.TrimPrefix(v, "https://"), "http://")
	v = strings.TrimRight(strings.SplitN(v, "/", 2)[0], ".")
	if v == "" {
		return "", nil
	}
	if !reHost.MatchString(v) || !strings.Contains(v, ".") {
		return "", errors.New("the public hostname should look like media.example.com")
	}
	return v, nil
}

// Save validates and stores the configuration, then applies it. A blank
// token keeps the saved one.
func (s *Service) Save(ctx context.Context, c Config) error {
	switch c.Mode {
	case ModeOff, ModeToken, ModeQuick, ModeExternal:
	default:
		return errors.New("the tunnel mode must be off, token, quick or external")
	}
	host, err := cleanHost(c.Hostname)
	if err != nil {
		return err
	}
	c.Hostname = host
	c.BinaryPath = strings.TrimSpace(c.BinaryPath)
	cur, err := s.Load(ctx, false)
	if err != nil {
		return err
	}
	token := strings.TrimSpace(c.Token)
	if c.Mode == ModeToken && token == "" && !cur.HasToken {
		return errors.New("paste the tunnel token from the Cloudflare dashboard")
	}
	if c.Mode == ModeExternal && host == "" {
		return errors.New("enter the public hostname your tunnel serves, so Marrow can check it")
	}
	if token != "" {
		// The dashboard shows a whole command; take just the token from it.
		f := strings.Fields(token)
		token = f[len(f)-1]
		if len(token) < 40 || strings.ContainsAny(token, `"'`) {
			return errors.New("that does not look like a tunnel token")
		}
		logx.RegisterSecret(token)
		enc, err := s.Box.EncryptJSON(map[string]string{"token": token})
		if err != nil {
			return err
		}
		if _, err := s.DB.ExecContext(ctx, `UPDATE tunnel_config SET token_enc = ? WHERE id = 1`, enc); err != nil {
			return err
		}
	}
	if _, err := s.DB.ExecContext(ctx, `UPDATE tunnel_config SET mode = ?, binary_path = ?, hostname = ?, updated_at = ? WHERE id = 1`, c.Mode, c.BinaryPath, c.Hostname, db.Now()); err != nil {
		return err
	}
	s.Apply()
	return nil
}

// ForgetToken deletes the saved token and turns a token tunnel off.
func (s *Service) ForgetToken(ctx context.Context) error {
	if _, err := s.DB.ExecContext(ctx, `UPDATE tunnel_config SET token_enc = '', mode = CASE WHEN mode = 'token' THEN 'off' ELSE mode END, updated_at = ? WHERE id = 1`, db.Now()); err != nil {
		return err
	}
	s.Apply()
	return nil
}

// FindBinary locates cloudflared: the configured path, then PATH, then the
// usual install locations.
func FindBinary(configured string) (string, error) {
	if configured != "" {
		if fi, err := os.Stat(configured); err != nil || fi.IsDir() {
			return "", fmt.Errorf("cloudflared was not found at %s", configured)
		}
		return configured, nil
	}
	if p, err := exec.LookPath("cloudflared"); err == nil {
		return p, nil
	}
	candidates := []string{"/usr/local/bin/cloudflared", "/usr/bin/cloudflared", "/opt/homebrew/bin/cloudflared", "/opt/cloudflared/cloudflared"}
	if runtime.GOOS == "windows" {
		candidates = []string{filepath.Join(os.Getenv("ProgramFiles"), "cloudflared", "cloudflared.exe"), filepath.Join(os.Getenv("ProgramFiles(x86)"), "cloudflared", "cloudflared.exe")}
	}
	for _, c := range candidates {
		if fi, err := os.Stat(c); err == nil && !fi.IsDir() {
			return c, nil
		}
	}
	return "", errors.New("cloudflared is not installed. The Docker image includes it; on bare metal install it from Cloudflare, or set its path")
}

func (s *Service) find(configured string) (string, error) {
	if s.Find != nil {
		return s.Find(configured)
	}
	return FindBinary(configured)
}

// Check finds cloudflared and asks for its version.
func (s *Service) Check(ctx context.Context) (path, version string, err error) {
	c, err := s.Load(ctx, false)
	if err != nil {
		return "", "", err
	}
	path, err = s.find(c.BinaryPath)
	if err != nil {
		return "", "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "--version").CombinedOutput()
	if err != nil {
		return path, "", fmt.Errorf("%s would not run: %v", path, err)
	}
	version = strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
	// cloudflared prints "cloudflared version 2026.8.2 (built ...)": keep the number.
	version = strings.TrimSpace(strings.TrimPrefix(version, "cloudflared version"))
	return path, version, nil
}

// Status returns the live state.
func (s *Service) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

func (s *Service) set(fn func(st *Status)) {
	s.mu.Lock()
	before := s.status
	fn(&s.status)
	if s.status.State != before.State {
		s.status.Since = time.Now().Unix()
	}
	after := s.status
	s.mu.Unlock()
	if after != before && s.Hub != nil {
		s.Hub.Publish(events.TopicTunnel, after)
	}
}

// Start begins supervising with the saved configuration. ctx bounds the
// tunnel's whole life.
func (s *Service) Start(ctx context.Context) {
	s.mu.Lock()
	s.root = ctx
	s.mu.Unlock()
	s.Apply()
}

// Stop ends the running tunnel and waits for cloudflared to exit.
func (s *Service) Stop() {
	s.mu.Lock()
	cancel, done := s.cancel, s.done
	s.cancel, s.done = nil, nil
	s.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
}

// Apply restarts supervision with whatever is saved now.
func (s *Service) Apply() {
	s.mu.Lock()
	root := s.root
	s.mu.Unlock()
	if root == nil {
		return // not started: marrowctl, or tests of Save alone
	}
	s.Stop()
	c, err := s.Load(root, true)
	if err != nil {
		s.set(func(st *Status) { *st = Status{Mode: ModeOff, State: "error", Error: err.Error()} })
		return
	}
	s.mu.Lock()
	s.alerted = false
	s.mu.Unlock()
	if c.Mode == ModeOff {
		s.set(func(st *Status) { *st = Status{Mode: ModeOff, State: "off"} })
		return
	}
	ctx, cancel := context.WithCancel(root)
	done := make(chan struct{})
	s.mu.Lock()
	s.cancel, s.done = cancel, done
	s.mu.Unlock()
	url := ""
	if c.Hostname != "" {
		url = "https://" + c.Hostname
	}
	s.set(func(st *Status) { *st = Status{Mode: c.Mode, State: "starting", URL: url} })
	go func() {
		defer close(done)
		if c.Mode == ModeExternal {
			s.watch(ctx, c)
		} else {
			s.supervise(ctx, c)
		}
		s.set(func(st *Status) {
			if ctx.Err() != nil {
				st.State, st.Connections = "off", 0
			}
		})
	}()
}

// down records a failure and, once it has lasted, tells the user.
func (s *Service) down(msg string) {
	s.set(func(st *Status) { st.State, st.Error, st.Connections = "down", msg, 0 })
	s.mu.Lock()
	since := s.status.Since
	notify := !s.alerted && time.Since(time.Unix(since, 0)) >= 90*time.Second
	if notify {
		s.alerted = true
	}
	s.mu.Unlock()
	if notify && s.Hub != nil {
		s.Hub.Notify("tunnel_down", "Remote access is down", msg, nil)
	}
}

func (s *Service) up() {
	s.mu.Lock()
	was := s.alerted
	s.alerted = false
	s.mu.Unlock()
	if was && s.Hub != nil {
		s.Hub.Notify("info", "Remote access is back", "", nil)
	}
}

var (
	reQuickURL    = regexp.MustCompile(`https://[a-z0-9-]+\.trycloudflare\.com`)
	reRegistered  = regexp.MustCompile(`Registered tunnel connection`)
	reUnregister  = regexp.MustCompile(`Unregistered tunnel connection|Connection terminated|Lost connection`)
	reFatal       = regexp.MustCompile(`(?i)(Unauthorized: Invalid tunnel secret|Provided Tunnel token is not valid|failed to parse tunnel token|tunnel credentials|Tunnel not found)`)
	reLogNoise    = regexp.MustCompile(`^\S+\s+(INF|WRN|ERR|DBG|FTL)\s+`)
	reTokenInLine = regexp.MustCompile(`eyJ[A-Za-z0-9_\-=]{20,}`)
)

// supervise runs cloudflared and restarts it when it exits.
func (s *Service) supervise(ctx context.Context, c Config) {
	delay := s.Backoff
	if delay <= 0 {
		delay = 3 * time.Second
	}
	first := delay
	for ctx.Err() == nil {
		bin, err := s.find(c.BinaryPath)
		if err != nil {
			s.set(func(st *Status) { st.State, st.Error = "error", err.Error() })
			// Not installed is not going to fix itself quickly.
			if !sleep(ctx, time.Minute) {
				return
			}
			continue
		}
		started := time.Now()
		fatal, err := s.run(ctx, bin, c)
		if ctx.Err() != nil {
			return
		}
		msg := "cloudflared stopped"
		if err != nil {
			msg = "cloudflared stopped: " + err.Error()
		}
		if fatal != "" {
			// A rejected token will be rejected again: say so and wait for
			// the settings to change.
			s.set(func(st *Status) { st.State, st.Error, st.Connections = "error", fatal, 0 })
			s.mu.Lock()
			notify := !s.alerted
			s.alerted = true
			s.mu.Unlock()
			if notify && s.Hub != nil {
				s.Hub.Notify("tunnel_down", "Remote access is down", fatal, nil)
			}
			<-ctx.Done()
			return
		}
		s.down(msg)
		s.Log.Warn("cloudflared exited; restarting", "after", time.Since(started).Round(time.Second), "err", err)
		if time.Since(started) > 2*time.Minute {
			delay = first
		}
		if !sleep(ctx, delay) {
			return
		}
		delay = min(delay*2, 5*time.Minute)
		s.set(func(st *Status) { st.Restarts++; st.State = "starting" })
	}
}

func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// run executes cloudflared once, following its log.
func (s *Service) run(ctx context.Context, bin string, c Config) (fatal string, err error) {
	args := []string{"tunnel", "--no-autoupdate"}
	env := os.Environ()
	if c.Mode == ModeQuick {
		args = append(args, "--url", s.Local)
	} else {
		// The token goes in the environment, never on the command line,
		// where any local user could read it from the process list.
		args = append(args, "run")
		env = append(env, "TUNNEL_TOKEN="+c.Token)
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = env
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 10 * time.Second
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return "", err
	}
	cmd.Stdout = io.Discard
	if err := cmd.Start(); err != nil {
		return "", err
	}
	s.set(func(st *Status) { st.Binary = bin })
	sc := bufio.NewScanner(stderr)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	lastErr := ""
	for sc.Scan() {
		line := reTokenInLine.ReplaceAllString(sc.Text(), "[token]")
		switch {
		case reFatal.MatchString(line):
			fatal = "Cloudflare rejected the tunnel token. Copy it again from the Cloudflare dashboard."
		case reRegistered.MatchString(line):
			s.set(func(st *Status) { st.State, st.Error = "connected", ""; st.Connections++ })
			s.up()
		case reUnregister.MatchString(line):
			s.set(func(st *Status) {
				if st.Connections > 0 {
					st.Connections--
				}
				if st.Connections == 0 && st.State == "connected" {
					st.State = "starting"
				}
			})
		}
		if c.Mode == ModeQuick {
			if u := reQuickURL.FindString(line); u != "" {
				s.set(func(st *Status) { st.URL = u })
			}
		}
		if strings.Contains(line, " ERR ") || strings.Contains(line, " FTL ") {
			lastErr = strings.TrimSpace(reLogNoise.ReplaceAllString(line, ""))
			s.Log.Debug("cloudflared", "line", lastErr)
		}
	}
	err = cmd.Wait()
	if err != nil && lastErr != "" {
		err = errors.New(lastErr)
	}
	return fatal, err
}

// watch checks that an externally run tunnel still reaches this Marrow.
func (s *Service) watch(ctx context.Context, c Config) {
	client := s.HTTP
	if client == nil {
		client = netguard.Client(netguard.Public, 15*time.Second)
	}
	every := s.Backoff
	if every <= 0 {
		every = time.Minute
	}
	for {
		err := probe(ctx, client, "https://"+c.Hostname+"/healthz")
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			s.set(func(st *Status) { st.State, st.Error, st.Connections = "connected", "", 1 })
			s.up()
		} else {
			s.down(err.Error())
		}
		if !sleep(ctx, every) {
			return
		}
	}
}

// probe asks the public address for Marrow's own health endpoint.
func probe(ctx context.Context, client *http.Client, url string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("the public address does not answer: %v", errors.Unwrap(err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "marrow") {
		return fmt.Errorf("the public address answered %d, but not as Marrow. Check the tunnel points at this server", resp.StatusCode)
	}
	return nil
}
