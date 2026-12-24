package verify

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
)

const (
	leaseHost = "host-q"
	longWait  = 24 * time.Hour
	shortWait = time.Minute
)

// queue drives Take calls of named runs against one Leases and reports who got the lease, in order.
type queue struct {
	t      *testing.T
	l      *Leases
	clk    *signalClock
	got    chan string
	failed chan error
	mu     sync.Mutex
	rel    map[string]func()
}

func newQueue(t *testing.T) *queue {
	t.Helper()
	return &queue{t: t, l: NewLeases(), clk: &signalClock{Manual: clock.NewManual(time.Time{}), armed: make(chan time.Duration, 8)},
		got: make(chan string, 8), failed: make(chan error, 8), rel: map[string]func(){}}
}

// ask starts a Take of run and returns once it waits in the queue.
func (q *queue) ask(ctx context.Context, run string, wait time.Duration) {
	q.t.Helper()
	go func() {
		release, err := q.l.Take(ctx, q.clk, leaseHost, run, wait)
		if err != nil {
			q.failed <- err
			return
		}
		q.mu.Lock()
		q.rel[run] = release
		q.mu.Unlock()
		q.got <- run
	}()
	<-q.clk.armed
}

// hold takes the free lease for run.
func (q *queue) hold(run string) {
	q.t.Helper()
	release, err := q.l.Take(context.Background(), q.clk, leaseHost, run, longWait)
	if err != nil {
		q.t.Fatalf("Take of the free lease: %v", err)
	}
	q.mu.Lock()
	q.rel[run] = release
	q.mu.Unlock()
}

func (q *queue) release(run string) {
	q.t.Helper()
	q.mu.Lock()
	release := q.rel[run]
	q.mu.Unlock()
	release()
}

// next releases the lease of holder and returns the run that got it.
func (q *queue) next(holder string) string {
	q.t.Helper()
	q.release(holder)
	return <-q.got
}

// busy advances the clock by d and returns the busy answer of the one wait that ends.
func (q *queue) busy(d time.Duration) *BusyError {
	q.t.Helper()
	q.clk.Advance(d)
	err := <-q.failed
	var b *BusyError
	if !errors.As(err, &b) || !errors.Is(err, ErrBusy) {
		q.t.Fatalf("wait ended with %v, want a *BusyError that is ErrBusy", err)
	}
	return b
}

// wantBusy is busy with its place checked.
func (q *queue) wantBusy(d time.Duration, place, waiting int) {
	q.t.Helper()
	if b := q.busy(d); b.Place != place || b.Waiting != waiting {
		q.t.Fatalf("busy = place %d of %d, want %d of %d", b.Place, b.Waiting, place, waiting)
	}
}

// TestLeaseQueue covers SCENARIOS AW-67: the lease goes to the run that asked first, and a run that was answered
// busy keeps its place for KeepPlace without holding up the others.
func TestLeaseQueue(t *testing.T) {
	ctx := context.Background()
	t.Run("AW-67_a_run_answered_busy_keeps_its_place", func(t *testing.T) {
		q := newQueue(t)
		q.hold("h")
		q.ask(ctx, "a", shortWait)
		q.ask(ctx, "b", longWait)
		q.ask(ctx, "c", longWait)
		if b := q.busy(shortWait); b.Place != 1 || b.Waiting != 3 {
			t.Errorf("busy = place %d of %d, want 1 of 3", b.Place, b.Waiting)
		}
		q.ask(ctx, "a", longWait)
		holder := "h"
		for _, want := range []string{"a", "b", "c"} {
			if got := q.next(holder); got != want {
				t.Fatalf("lease went to %q, want %q", got, want)
			}
			holder = want
		}
	})
	t.Run("AW-67_a_run_that_does_not_call_again_holds_up_nobody", func(t *testing.T) {
		q := newQueue(t)
		q.hold("h")
		q.ask(ctx, "a", shortWait)
		q.ask(ctx, "b", longWait)
		q.wantBusy(shortWait, 1, 2)
		if got := q.next("h"); got != "b" {
			t.Errorf("lease went to %q, want b at once", got)
		}
	})
	t.Run("AW-67_a_call_after_the_keep_time_queues_last", func(t *testing.T) {
		q := newQueue(t)
		q.hold("h")
		q.ask(ctx, "a", shortWait)
		q.ask(ctx, "b", longWait)
		q.wantBusy(shortWait, 1, 2)
		q.clk.Advance(KeepPlace)
		q.ask(ctx, "a", longWait)
		if got := q.next("h"); got != "b" {
			t.Fatalf("lease went to %q, want b", got)
		}
		if got := q.next("b"); got != "a" {
			t.Errorf("lease went to %q, want a last", got)
		}
	})
	t.Run("AW-67_a_call_just_inside_the_keep_time_keeps_the_place", func(t *testing.T) {
		q := newQueue(t)
		q.hold("h")
		q.ask(ctx, "a", shortWait)
		q.ask(ctx, "b", longWait)
		q.wantBusy(shortWait, 1, 2)
		q.clk.Advance(KeepPlace - time.Second)
		q.ask(ctx, "a", longWait)
		if got := q.next("h"); got != "a" {
			t.Errorf("lease went to %q, want a", got)
		}
	})
	t.Run("AW-67_a_canceled_wait_leaves_the_queue", func(t *testing.T) {
		q := newQueue(t)
		q.hold("h")
		cctx, cancel := context.WithCancel(ctx)
		q.ask(cctx, "a", longWait)
		q.ask(ctx, "b", longWait)
		cancel()
		if err := <-q.failed; !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled wait = %v, want context.Canceled", err)
		}
		q.ask(ctx, "a", longWait)
		if got := q.next("h"); got != "b" {
			t.Errorf("lease went to %q, want b: the canceled run lost its place", got)
		}
	})
	t.Run("AW-67_two_hosts_do_not_wait_for_each_other", func(t *testing.T) {
		q := newQueue(t)
		q.hold("h")
		release, err := q.l.Take(ctx, q.clk, otherHost, "a", 0)
		if err != nil {
			t.Fatalf("Take on another host: %v", err)
		}
		release()
	})
	t.Run("AW-67_a_held_lease_and_no_wait_is_busy_at_once", func(t *testing.T) {
		q := newQueue(t)
		q.hold("h")
		_, err := q.l.Take(ctx, q.clk, leaseHost, "a", 0)
		var b *BusyError
		if !errors.As(err, &b) || b.Place != 1 {
			t.Errorf("Take = %v, want busy at place 1", err)
		}
	})
}

// TestLeaseHasOneHolder covers SCENARIOS AW-67: under concurrent takes, cancels and releases a host never has two
// holders (run with -race).
func TestLeaseHasOneHolder(t *testing.T) {
	const runs, rounds = 16, 50
	l := NewLeases()
	clk := clock.NewManual(time.Time{})
	var holders, taken atomic.Int32
	var wg sync.WaitGroup
	for i := range runs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range rounds {
				ctx, cancel := context.WithCancel(context.Background())
				if i%4 == 0 {
					cancel()
				}
				release, err := l.Take(ctx, clk, leaseHost, string(rune('a'+i)), longWait)
				cancel()
				if err != nil {
					continue
				}
				if n := holders.Add(1); n != 1 {
					t.Errorf("%d holders of one lease", n)
				}
				taken.Add(1)
				holders.Add(-1)
				release()
			}
		}()
	}
	wg.Wait()
	if taken.Load() < runs/2*rounds {
		t.Errorf("only %d takes got the lease", taken.Load())
	}
	release, err := l.Take(context.Background(), clk, leaseHost, "last", 0)
	if err != nil {
		t.Fatalf("the lease is not free after every release: %v", err)
	}
	release()
}
