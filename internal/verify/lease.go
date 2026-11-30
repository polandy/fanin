package verify

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/polandy/fanin/internal/clock"
)

// ErrBusy is a host lease another heavy step held for the whole wait.
var ErrBusy = errors.New("verify: host lease busy")

// Leases holds one lease per host, so one heavy verify step runs on a host at a time (SCENARIOS AW-19).
type Leases struct {
	mu    sync.Mutex
	hosts map[string]chan struct{}
}

// NewLeases returns leases with every host free.
func NewLeases() *Leases { return &Leases{hosts: map[string]chan struct{}{}} }

// Take waits up to wait for host's lease and returns its release; past wait it is ErrBusy, a done ctx its error.
func (l *Leases) Take(ctx context.Context, clk clock.Clock, host string, wait time.Duration) (func(), error) {
	slot := l.slot(host)
	release := func() { <-slot }
	select {
	case slot <- struct{}{}:
		return release, nil
	default:
	}
	select {
	case slot <- struct{}{}:
		return release, nil
	case <-clk.After(wait):
		return nil, ErrBusy
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (l *Leases) slot(host string) chan struct{} {
	l.mu.Lock()
	defer l.mu.Unlock()
	ch, ok := l.hosts[host]
	if !ok {
		ch = make(chan struct{}, 1)
		l.hosts[host] = ch
	}
	return ch
}
