package explore

import (
	"context"
	"fmt"
	"sync"
)

// HostLocks holds the one explore lock per host; it is no worker slot (SCENARIOS EX-9).
type HostLocks struct {
	mu    sync.Mutex
	hosts map[string]chan struct{}
}

func (l *HostLocks) slot(host string) chan struct{} {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.hosts == nil {
		l.hosts = map[string]chan struct{}{}
	}
	if l.hosts[host] == nil {
		l.hosts[host] = make(chan struct{}, 1)
	}
	return l.hosts[host]
}

// Acquire waits for the lock of host and returns its release; a ended ctx is an error.
func (l *HostLocks) Acquire(ctx context.Context, host string) (release func(), err error) {
	s := l.slot(host)
	select {
	case s <- struct{}{}:
		return func() { <-s }, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("explore: waiting for the explore lock of host %s: %w", host, context.Cause(ctx))
	}
}
