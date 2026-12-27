package verify

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/polandy/fanin/internal/clock"
)

// ErrBusy is a host lease other heavy steps held for the whole wait.
var ErrBusy = errors.New("verify: host lease busy")

// KeepPlace is how long a run that was answered busy keeps its place in the host's queue (SCENARIOS AW-67).
const KeepPlace = 10 * time.Minute

// BusyError is a wait that ended without the lease; it matches ErrBusy. The run keeps Place of Waiting for KeepPlace.
type BusyError struct {
	Place, Waiting int
}

// Error names the place in the queue.
func (e *BusyError) Error() string {
	return fmt.Sprintf("%v: place %d of %d in the queue", ErrBusy, e.Place, e.Waiting)
}

// Is matches ErrBusy.
func (e *BusyError) Is(target error) bool { return target == ErrBusy }

// waiter is one run's place in a host's queue.
type waiter struct {
	owner   string
	ready   chan struct{} // closed when the lease is granted
	granted bool
	absent  bool      // answered busy and not back yet
	left    time.Time // when it was answered busy
}

// hostQueue is a host's lease and the runs waiting for it, the first to ask first.
type hostQueue struct {
	held    bool
	waiters []*waiter
}

// Leases holds one lease per host, so one heavy verify step runs on a host at a time, and gives it to the runs
// in the order they first asked (SCENARIOS AW-19, AW-67).
type Leases struct {
	mu    sync.Mutex
	hosts map[string]*hostQueue
}

// NewLeases returns leases with every host free.
func NewLeases() *Leases { return &Leases{hosts: map[string]*hostQueue{}} }

// Take waits up to wait for host's lease in the queue place of owner and returns its release. Past wait it is a
// *BusyError and owner keeps its place for KeepPlace without holding up the runs behind it; a done ctx is its
// error and gives the place up.
func (l *Leases) Take(ctx context.Context, clk clock.Clock, host, owner string, wait time.Duration) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	l.mu.Lock()
	h, ok := l.hosts[host]
	if !ok {
		h = &hostQueue{}
		l.hosts[host] = h
	}
	w := h.enter(clk.Now(), owner)
	h.grant()
	got := w.granted
	l.mu.Unlock()
	if got {
		return l.release(h), nil
	}
	left := false
	if wait > 0 {
		select {
		case <-w.ready:
			return l.release(h), nil
		case <-clk.After(wait):
		case <-ctx.Done():
			left = true
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	switch {
	case w.granted && left:
		h.held = false
		h.grant()
		return nil, ctx.Err()
	case w.granted:
		return l.release(h), nil
	case left:
		h.waiters = slices.DeleteFunc(h.waiters, func(o *waiter) bool { return o == w })
		return nil, ctx.Err()
	}
	w.absent, w.left = true, clk.Now()
	return nil, &BusyError{Place: slices.Index(h.waiters, w) + 1, Waiting: len(h.waiters)}
}

// release returns the function that frees h's lease once and hands it to the next waiting run.
func (l *Leases) release(h *hostQueue) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			l.mu.Lock()
			defer l.mu.Unlock()
			h.held = false
			h.grant()
		})
	}
}

// enter returns owner's place: the one it kept when it was answered busy less than KeepPlace ago, else a new last.
func (h *hostQueue) enter(now time.Time, owner string) *waiter {
	h.waiters = slices.DeleteFunc(h.waiters, func(w *waiter) bool {
		return w.absent && !now.Before(w.left.Add(KeepPlace))
	})
	for _, w := range h.waiters {
		if w.absent && w.owner == owner {
			w.absent = false
			return w
		}
	}
	w := &waiter{owner: owner, ready: make(chan struct{})}
	h.waiters = append(h.waiters, w)
	return w
}

// grant gives a free lease to the first run that waits now; a run that was answered busy is passed over.
func (h *hostQueue) grant() {
	if h.held {
		return
	}
	for i, w := range h.waiters {
		if w.absent {
			continue
		}
		h.held, w.granted = true, true
		close(w.ready)
		h.waiters = slices.Delete(h.waiters, i, i+1)
		return
	}
}

// kept lists the owners that keep a place after a busy answer, sorted.
func (l *Leases) kept() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for _, h := range l.hosts {
		for _, w := range h.waiters {
			if w.absent && !slices.Contains(out, w.owner) {
				out = append(out, w.owner)
			}
		}
	}
	slices.Sort(out)
	return out
}

// leave gives up the places owner kept after a busy answer on every host (SCENARIOS VF-64).
func (l *Leases) leave(owner string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, h := range l.hosts {
		h.waiters = slices.DeleteFunc(h.waiters, func(w *waiter) bool { return w.absent && w.owner == owner })
	}
}
