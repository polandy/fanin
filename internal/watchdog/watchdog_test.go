package watchdog_test

import (
	"context"
	"runtime"
	"errors"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/watchdog"
)

var t0 = time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)

type sock struct {
	msgs []string
	err  error
}

func (s *sock) send(addr, msg string) error {
	if s.err != nil {
		return s.err
	}
	s.msgs = append(s.msgs, addr+" "+msg)
	return nil
}

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

// see SCENARIOS WD-12
func TestFeeder(t *testing.T) {
	on := map[string]string{watchdog.EnvSocket: "/run/notify", watchdog.EnvUsec: "180000000"}

	t.Run("WD-12_without_a_service_manager_watchdog_it_is_off_and_sends_nothing", func(t *testing.T) {
		s := &sock{}
		for _, e := range []map[string]string{{}, {watchdog.EnvSocket: "/run/notify"}, {watchdog.EnvUsec: "180000000"}} {
			f, err := watchdog.New(env(e), clock.NewManual(t0), s.send)
			if err != nil || f.Enabled() {
				t.Fatalf("New(%v) = enabled %v, %v; want off", e, f != nil && f.Enabled(), err)
			}
			if err := f.Feed(); err != nil {
				t.Errorf("Feed while off = %v", err)
			}
		}
		if len(s.msgs) != 0 {
			t.Errorf("sent %q while off", s.msgs)
		}
	})

	t.Run("WD-12_feeds_at_most_once_per_quarter_of_the_interval", func(t *testing.T) {
		s, clk := &sock{}, clock.NewManual(t0)
		f, err := watchdog.New(env(on), clk, s.send)
		if err != nil || !f.Enabled() {
			t.Fatalf("New = %v, %v; want enabled", f, err)
		}
		for range 3 {
			if err := f.Feed(); err != nil {
				t.Fatal(err)
			}
		}
		if len(s.msgs) != 1 || s.msgs[0] != "/run/notify WATCHDOG=1" {
			t.Fatalf("sent %q, want one WATCHDOG=1", s.msgs)
		}
		clk.Advance(44 * time.Second)
		if err := f.Feed(); err != nil || len(s.msgs) != 1 {
			t.Fatalf("Feed at 44s = %v, sent %d, want still 1", err, len(s.msgs))
		}
		clk.Advance(time.Second)
		if err := f.Feed(); err != nil || len(s.msgs) != 2 {
			t.Fatalf("Feed at 45s = %v, sent %d, want 2", err, len(s.msgs))
		}
	})

	t.Run("WD-12_a_bad_interval_is_an_error_naming_the_variable", func(t *testing.T) {
		for _, v := range []string{"soon", "0", "-5"} {
			_, err := watchdog.New(env(map[string]string{watchdog.EnvSocket: "/s", watchdog.EnvUsec: v}),
				clock.NewManual(t0), (&sock{}).send)
			if !errors.Is(err, watchdog.ErrInterval) {
				t.Errorf("WATCHDOG_USEC=%q: err = %v, want ErrInterval", v, err)
			}
		}
	})

	t.Run("WD-12_a_failed_send_is_returned_and_retried_at_the_next_feed", func(t *testing.T) {
		s := &sock{err: errors.New("gone")}
		f, err := watchdog.New(env(on), clock.NewManual(t0), s.send)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Feed(); !errors.Is(err, s.err) {
			t.Fatalf("Feed = %v, want the send error", err)
		}
		s.err = nil
		if err := f.Feed(); err != nil || len(s.msgs) != 1 {
			t.Fatalf("Feed after the fix = %v, sent %d, want 1", err, len(s.msgs))
		}
	})
}

// see SCENARIOS WD-12: a daemon without a scheduler loop still feeds, from a ticker.
func TestRun(t *testing.T) {
	sent := make(chan struct{}, 8)
	send := func(string, string) error { sent <- struct{}{}; return nil }
	clk := clock.NewManual(t0)
	f, err := watchdog.New(env(map[string]string{watchdog.EnvSocket: "/s", watchdog.EnvUsec: "180000000"}), clk, send)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); f.Run(ctx, func(error) {}) }()
	<-sent
	for range 2 {
		for clk.Pending() == 0 {
			runtime.Gosched()
		}
		clk.Advance(f.Interval() / 4)
		<-sent
	}
	cancel()
	<-done
}
