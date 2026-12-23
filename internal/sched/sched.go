// Package sched runs background jobs on jittered intervals, with exponential
// backoff after failures and an optional five-field cron override.
package sched

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Job is one recurring task.
type Job struct {
	Name   string
	Label  string
	Every  time.Duration
	Jitter float64 // fraction of Every added or removed at random, 0 to 0.5
	// Cron, when it returns a non-empty expression, replaces Every.
	Cron func() string
	// EveryFn, when set, is consulted each cycle so settings changes apply.
	EveryFn    func() time.Duration
	Run        func(ctx context.Context) error
	StartDelay time.Duration
	MaxBackoff time.Duration
}

// Status is a job's state for the UI.
type Status struct {
	Name     string `json:"name"`
	Label    string `json:"label"`
	Running  bool   `json:"running"`
	LastRun  int64  `json:"last_run"`
	LastMS   int64  `json:"last_ms"`
	NextRun  int64  `json:"next_run"`
	Failures int    `json:"failures"`
	LastErr  string `json:"last_error"`
	Schedule string `json:"schedule"`
}

type entry struct {
	job     Job
	status  Status
	trigger chan struct{}
}

type Scheduler struct {
	Log  *slog.Logger
	mu   sync.Mutex
	jobs map[string]*entry
	ctx  context.Context
	wg   sync.WaitGroup
}

func New(log *slog.Logger) *Scheduler { return &Scheduler{Log: log, jobs: map[string]*entry{}} }

// Add registers a job. Jobs added after Start begin at once.
func (s *Scheduler) Add(j Job) {
	if j.MaxBackoff == 0 {
		j.MaxBackoff = 6 * time.Hour
	}
	if j.Label == "" {
		j.Label = j.Name
	}
	e := &entry{job: j, status: Status{Name: j.Name, Label: j.Label}, trigger: make(chan struct{}, 1)}
	s.mu.Lock()
	s.jobs[j.Name] = e
	ctx := s.ctx
	s.mu.Unlock()
	if ctx != nil {
		s.wg.Add(1)
		go s.loop(ctx, e)
	}
}

// Start launches every registered job.
func (s *Scheduler) Start(ctx context.Context) {
	s.mu.Lock()
	s.ctx = ctx
	entries := make([]*entry, 0, len(s.jobs))
	for _, e := range s.jobs {
		entries = append(entries, e)
	}
	s.mu.Unlock()
	for _, e := range entries {
		s.wg.Add(1)
		go s.loop(ctx, e)
	}
}

// Wait blocks until every job loop has exited (after ctx is cancelled).
func (s *Scheduler) Wait() { s.wg.Wait() }

// Trigger runs a job now, unless it is already running.
func (s *Scheduler) Trigger(name string) error {
	s.mu.Lock()
	e := s.jobs[name]
	s.mu.Unlock()
	if e == nil {
		return fmt.Errorf("no such task %q", name)
	}
	select {
	case e.trigger <- struct{}{}:
	default:
	}
	return nil
}

// Statuses lists every job, by name.
func (s *Scheduler) Statuses() []Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Status, 0, len(s.jobs))
	for _, e := range s.jobs {
		out = append(out, e.status)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Label < out[j].Label })
	return out
}

// Jittered spreads d by up to ±frac.
func Jittered(d time.Duration, frac float64) time.Duration {
	if frac <= 0 || d <= 0 {
		return d
	}
	if frac > 0.5 {
		frac = 0.5
	}
	return time.Duration(float64(d) * (1 + frac*(2*rand.Float64()-1)))
}

// Backoff doubles the base delay for each consecutive failure, capped.
func Backoff(base time.Duration, failures int, limit time.Duration) time.Duration {
	if failures <= 0 {
		return base
	}
	d := base
	for i := 0; i < failures && d < limit; i++ {
		d *= 2
	}
	if d > limit {
		d = limit
	}
	return d
}

func (s *Scheduler) next(e *entry, failures int) (time.Duration, string) {
	j := e.job
	if j.Cron != nil {
		if expr := strings.TrimSpace(j.Cron()); expr != "" {
			if c, err := ParseCron(expr); err == nil {
				now := time.Now()
				return c.Next(now).Sub(now), "cron " + expr
			}
			s.Log.Warn("ignoring invalid cron override", "task", j.Name, "cron", expr)
		}
	}
	every := j.Every
	if j.EveryFn != nil {
		if d := j.EveryFn(); d > 0 {
			every = d
		}
	}
	if every <= 0 {
		every = time.Hour
	}
	label := "every " + every.String()
	if failures > 0 {
		return Jittered(Backoff(every, failures, max(j.MaxBackoff, every)), j.Jitter), label + " (backing off)"
	}
	return Jittered(every, j.Jitter), label
}

func (s *Scheduler) loop(ctx context.Context, e *entry) {
	defer s.wg.Done()
	delay := e.job.StartDelay
	if delay == 0 {
		delay = Jittered(10*time.Second, 0.5)
	}
	_, label := s.next(e, 0)
	for {
		s.mu.Lock()
		e.status.NextRun = time.Now().Add(delay).Unix()
		e.status.Schedule = label
		s.mu.Unlock()
		t := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		case <-e.trigger:
			t.Stop()
		}
		s.mu.Lock()
		e.status.Running = true
		s.mu.Unlock()
		start := time.Now()
		err := safely(ctx, e.job.Run)
		s.mu.Lock()
		e.status.Running = false
		e.status.LastRun = start.Unix()
		e.status.LastMS = time.Since(start).Milliseconds()
		if err != nil && !errors.Is(err, context.Canceled) {
			e.status.Failures++
			e.status.LastErr = err.Error()
			s.Log.Warn("task failed", "task", e.job.Name, "failures", e.status.Failures, "err", err)
		} else {
			e.status.Failures = 0
			e.status.LastErr = ""
		}
		failures := e.status.Failures
		s.mu.Unlock()
		delay, label = s.next(e, failures)
	}
}

func safely(ctx context.Context, fn func(context.Context) error) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("panic: %v", v)
		}
	}()
	return fn(ctx)
}

// ---- cron

// Cron is a parsed five-field expression: minute hour day-of-month month
// day-of-week. Lists, ranges, steps and * are supported.
type Cron struct {
	min, hour, dom, mon, dow uint64
	domStar, dowStar         bool
}

func parseField(f string, lo, hi int) (uint64, error) {
	var bits uint64
	for _, part := range strings.Split(f, ",") {
		step := 1
		if i := strings.IndexByte(part, '/'); i >= 0 {
			n, err := strconv.Atoi(part[i+1:])
			if err != nil || n < 1 {
				return 0, fmt.Errorf("bad step in %q", part)
			}
			step, part = n, part[:i]
		}
		a, b := lo, hi
		switch {
		case part == "*":
		case strings.Contains(part, "-"):
			xs := strings.SplitN(part, "-", 2)
			var e1, e2 error
			a, e1 = strconv.Atoi(xs[0])
			b, e2 = strconv.Atoi(xs[1])
			if e1 != nil || e2 != nil {
				return 0, fmt.Errorf("bad range %q", part)
			}
		default:
			n, err := strconv.Atoi(part)
			if err != nil {
				return 0, fmt.Errorf("bad value %q", part)
			}
			a, b = n, n
			if step > 1 {
				b = hi
			}
		}
		if a < lo || b > hi || a > b {
			return 0, fmt.Errorf("%q is out of range %d-%d", part, lo, hi)
		}
		for v := a; v <= b; v += step {
			bits |= 1 << uint(v)
		}
	}
	return bits, nil
}

// ParseCron parses a five-field cron expression.
func ParseCron(expr string) (*Cron, error) {
	f := strings.Fields(expr)
	if len(f) != 5 {
		return nil, errors.New("a cron expression has five fields: minute hour day month weekday")
	}
	c := &Cron{domStar: f[2] == "*", dowStar: f[4] == "*"}
	var err error
	if c.min, err = parseField(f[0], 0, 59); err != nil {
		return nil, err
	}
	if c.hour, err = parseField(f[1], 0, 23); err != nil {
		return nil, err
	}
	if c.dom, err = parseField(f[2], 1, 31); err != nil {
		return nil, err
	}
	if c.mon, err = parseField(f[3], 1, 12); err != nil {
		return nil, err
	}
	if c.dow, err = parseField(strings.ReplaceAll(f[4], "7", "0"), 0, 6); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *Cron) dayMatches(t time.Time) bool {
	dom := c.dom&(1<<uint(t.Day())) != 0
	dow := c.dow&(1<<uint(t.Weekday())) != 0
	// Standard cron: when both day fields are restricted, either may match.
	if !c.domStar && !c.dowStar {
		return dom || dow
	}
	return dom && dow
}

// Next returns the first matching minute strictly after t.
func (c *Cron) Next(t time.Time) time.Time {
	t = t.Truncate(time.Minute).Add(time.Minute)
	for i := 0; i < 366*24*60*5; i++ {
		switch {
		case c.mon&(1<<uint(t.Month())) == 0:
			t = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, t.Location())
		case !c.dayMatches(t):
			t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, t.Location())
		case c.hour&(1<<uint(t.Hour())) == 0:
			t = t.Truncate(time.Hour).Add(time.Hour)
		case c.min&(1<<uint(t.Minute())) == 0:
			t = t.Add(time.Minute)
		default:
			return t
		}
	}
	return t.Add(24 * time.Hour) // unsatisfiable expression (e.g. 31 February)
}
