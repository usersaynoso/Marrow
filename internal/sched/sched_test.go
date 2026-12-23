package sched

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"
)

func TestCron(t *testing.T) {
	at := func(s string) time.Time {
		v, err := time.Parse("2006-01-02 15:04", s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	cases := []struct{ expr, from, want string }{
		{"*/15 * * * *", "2026-03-01 10:07", "2026-03-01 10:15"},
		{"0 3 * * *", "2026-03-01 10:07", "2026-03-02 03:00"},
		{"0 3 * * *", "2026-03-01 02:59", "2026-03-01 03:00"},
		{"30 4 1 * *", "2026-03-01 10:07", "2026-04-01 04:30"},
		{"0 0 * * 0", "2026-03-04 00:00", "2026-03-08 00:00"}, // a Wednesday to the next Sunday
		{"0 0 * * 7", "2026-03-04 00:00", "2026-03-08 00:00"}, // 7 is Sunday too
		{"0 9-17/4 * * 1-5", "2026-03-06 13:00", "2026-03-06 17:00"},
		{"0 9-17/4 * * 1-5", "2026-03-06 17:00", "2026-03-09 09:00"}, // Friday evening to Monday
		{"5,35 * * 2 *", "2026-03-01 00:00", "2027-02-01 00:05"},
		{"0 0 13 * 5", "2026-03-01 00:00", "2026-03-06 00:00"}, // either day field matches
	}
	for _, c := range cases {
		cr, err := ParseCron(c.expr)
		if err != nil {
			t.Fatalf("%s: %v", c.expr, err)
		}
		if got := cr.Next(at(c.from)); !got.Equal(at(c.want)) {
			t.Errorf("%s after %s = %s, want %s", c.expr, c.from, got.Format("2006-01-02 15:04"), c.want)
		}
	}
	for _, bad := range []string{"", "* * * *", "60 * * * *", "* 24 * * *", "*/0 * * * *", "a * * * *", "5-1 * * * *"} {
		if _, err := ParseCron(bad); err == nil {
			t.Errorf("%q should not parse", bad)
		}
	}
}

func TestJitterAndBackoff(t *testing.T) {
	for i := 0; i < 500; i++ {
		d := Jittered(time.Minute, 0.2)
		if d < 48*time.Second || d > 72*time.Second {
			t.Fatalf("jitter out of range: %s", d)
		}
	}
	if Jittered(time.Minute, 0) != time.Minute {
		t.Fatal("zero jitter changed the interval")
	}
	want := []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 10 * time.Minute, 10 * time.Minute}
	for f, w := range want {
		if got := Backoff(time.Minute, f, 10*time.Minute); got != w {
			t.Errorf("backoff after %d failures = %s, want %s", f, got, w)
		}
	}
}

func TestSchedulerRunsTriggersAndBacksOff(t *testing.T) {
	s := New(slog.New(slog.NewTextHandler(io.Discard, nil)))
	var runs, fails atomic.Int32
	s.Add(Job{Name: "ok", Every: time.Hour, StartDelay: time.Millisecond, Run: func(context.Context) error { runs.Add(1); return nil }})
	s.Add(Job{Name: "bad", Every: 5 * time.Millisecond, StartDelay: time.Millisecond, MaxBackoff: 20 * time.Millisecond, Run: func(context.Context) error { fails.Add(1); return errors.New("boom") }})
	s.Add(Job{Name: "panics", Every: time.Hour, StartDelay: time.Millisecond, Run: func(context.Context) error { panic("oh no") }})
	ctx, cancel := context.WithCancel(context.Background())
	s.Start(ctx)
	time.Sleep(60 * time.Millisecond)
	if runs.Load() != 1 {
		t.Fatalf("hourly job ran %d times", runs.Load())
	}
	if err := s.Trigger("ok"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	if runs.Load() != 2 {
		t.Fatalf("trigger did not run the job: %d", runs.Load())
	}
	if s.Trigger("nope") == nil {
		t.Fatal("unknown task triggered")
	}
	// 90 ms at a 5 ms interval would be ~18 runs without backoff.
	if n := fails.Load(); n < 2 || n > 9 {
		t.Fatalf("failing job ran %d times; backoff not applied", n)
	}
	for _, st := range s.Statuses() {
		switch st.Name {
		case "bad":
			if st.Failures == 0 || st.LastErr != "boom" {
				t.Errorf("bad status: %+v", st)
			}
		case "panics":
			if st.Failures != 1 {
				t.Errorf("panic not recorded: %+v", st)
			}
		}
	}
	cancel()
	done := make(chan struct{})
	go func() { s.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("scheduler did not stop")
	}
}
