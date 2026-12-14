package explore

import (
	"context"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

func newSched(t *testing.T, started chan<- string) (*Scheduler, *clock.Manual) {
	t.Helper()
	clk := clock.NewManual(t0)
	cfg := config.Config{Projects: []config.Project{
		{Name: proj, Explore: &config.Explore{Schedule: "0 2 * * *"}},
		{Name: "plain"},
	}}
	return &Scheduler{Config: cfg, Store: storetest.Open(t, clk), Clock: clk,
		Start: func(_ context.Context, p string) { started <- p }}, clk
}

func timersOf(t *testing.T, s *Scheduler) []store.Timer {
	t.Helper()
	ts, err := s.Store.ArmedTimers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return ts
}

// TestSchedulerNightlyGridEX6 covers arming at the grid point and firing once the injected clock reaches it (see SCENARIOS EX-6).
func TestSchedulerNightlyGridEX6(t *testing.T) {
	started := make(chan string, 4)
	s, clk := newSched(t, started)
	ctx := context.Background()
	if err := s.Arm(ctx); err != nil {
		t.Fatal(err)
	}
	ts := timersOf(t, s)
	want := time.Date(2026, 12, 14, 2, 0, 0, 0, time.UTC)
	if len(ts) != 1 || ts[0].Kind != TimerPrefix+proj || !ts[0].DueAt.Equal(want) {
		t.Fatalf("timers = %+v, want one %s%s due %s", ts, TimerPrefix, proj, want)
	}
	if err := s.Fire(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case p := <-started:
		t.Fatalf("fired %s before the grid point", p)
	default:
	}
	clk.Advance(time.Hour)
	if err := s.Fire(ctx); err != nil {
		t.Fatal(err)
	}
	if p := <-started; p != proj {
		t.Fatalf("started %q, want %q", p, proj)
	}
	if ts := timersOf(t, s); len(ts) != 1 || !ts[0].DueAt.Equal(want.AddDate(0, 0, 1)) {
		t.Fatalf("timers after fire = %+v, want re-armed for the next night", ts)
	}
}

// TestSchedulerMissedNightsFireOnceEX7 covers a daemon down across three nights: one run, next grid after now (see SCENARIOS EX-7).
func TestSchedulerMissedNightsFireOnceEX7(t *testing.T) {
	started := make(chan string, 4)
	s, clk := newSched(t, started)
	ctx := context.Background()
	if err := s.Arm(ctx); err != nil {
		t.Fatal(err)
	}
	clk.Advance(3*24*time.Hour + 4*time.Hour)
	if err := s.Fire(ctx); err != nil {
		t.Fatal(err)
	}
	<-started
	if err := s.Fire(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case p := <-started:
		t.Fatalf("a second run started for %s", p)
	default:
	}
	want := time.Date(2026, 12, 18, 2, 0, 0, 0, time.UTC)
	if ts := timersOf(t, s); len(ts) != 1 || !ts[0].DueAt.Equal(want) {
		t.Fatalf("timers = %+v, want one due %s", ts, want)
	}
}

// TestSchedulerDisarmsRemovedProjectEX6 covers a project that lost its explore block: its timer goes (see SCENARIOS EX-6).
func TestSchedulerDisarmsRemovedProjectEX6(t *testing.T) {
	s, _ := newSched(t, make(chan string, 1))
	ctx := context.Background()
	if err := s.Arm(ctx); err != nil {
		t.Fatal(err)
	}
	s.Config.Projects[0].Explore = nil
	if err := s.Arm(ctx); err != nil {
		t.Fatal(err)
	}
	if ts := timersOf(t, s); len(ts) != 0 {
		t.Fatalf("timers = %+v, want none", ts)
	}
}

// TestSchedulerRunLoopEX6 covers Run: it arms, waits on the clock and starts the run when the clock advances (see SCENARIOS EX-6).
func TestSchedulerRunLoopEX6(t *testing.T) {
	started := make(chan string, 1)
	s, clk := newSched(t, started)
	waits := make(chan time.Duration, 4)
	s.Clock = waitClock{Manual: clk, waits: waits}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	if d := <-waits; d != time.Hour {
		t.Fatalf("first wait = %s, want 1h", d)
	}
	clk.Advance(time.Hour)
	if p := <-started; p != proj {
		t.Fatalf("started %q", p)
	}
	<-waits
	cancel()
	<-done
}

type waitClock struct {
	*clock.Manual
	waits chan time.Duration
}

func (w waitClock) After(d time.Duration) <-chan time.Time {
	ch := w.Manual.After(d)
	w.waits <- d
	return ch
}

// TestNextGrid covers the grid on both sides of the time of day.
func TestNextGrid(t *testing.T) {
	now := time.Date(2026, 12, 14, 2, 0, 0, 0, time.UTC)
	if got := NextGrid(now, 2, 0); !got.Equal(now.AddDate(0, 0, 1)) {
		t.Fatalf("at the grid point: %s, want tomorrow", got)
	}
	if got := NextGrid(now.Add(-time.Minute), 2, 0); !got.Equal(now) {
		t.Fatalf("before the grid point: %s, want today", got)
	}
}
