package verify

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"

	"github.com/polandy/fanin/internal/model"
)

// ErrRunEnded is a verify tier cancelled because its run ended or its task merged or ended (SCENARIOS VF-64).
var ErrRunEnded = errors.New("verify: canceled, the run ended")

// Log lines of the run-end watch.
const (
	// CanceledLog records a tier cancelled because its run ended, with the reason.
	CanceledLog = "verify: canceled"
	// CannotEndLog is a cancelled step whose processes could not be ended; it keeps the lease until it is over.
	CannotEndLog = "verify: cannot end the step of an ended run"
	// EndUnreadableLog is a run whose end could not be read; its verify goes on.
	EndUnreadableLog = "verify: cannot read whether the run ended; its verify goes on"
)

// EndCheck reports whether run id is over for its verify, with the reason; an unreadable answer is an error.
type EndCheck func(ctx context.Context, id model.RunID) (reason string, ended bool, err error)

// Ends cancels the verify tiers of runs that ended and gives up the lease places they kept (SCENARIOS VF-64).
type Ends struct {
	check   EndCheck
	changed func() <-chan struct{}
	leases  *Leases
	log     *slog.Logger
	wake    chan struct{}

	mu    sync.Mutex
	tiers map[model.RunID]map[*tierEnd]struct{}
}

// NewEnds returns the watch: check reads a run's end, changed is the store's commit signal, leases the verify leases.
func NewEnds(check EndCheck, changed func() <-chan struct{}, leases *Leases, log *slog.Logger) *Ends {
	if log == nil {
		log = slog.Default()
	}
	return &Ends{check: check, changed: changed, leases: leases, log: log, wake: make(chan struct{}, 1),
		tiers: map[model.RunID]map[*tierEnd]struct{}{}}
}

// Watch checks the watched runs after each store commit and each new tier until ctx ends or stop closes.
func (e *Ends) Watch(ctx context.Context, stop <-chan struct{}) {
	for {
		changed := e.changed()
		e.sweep(ctx)
		select {
		case <-ctx.Done():
			return
		case <-stop:
			return
		case <-changed:
		case <-e.wake:
		}
	}
}

// sweep ends the tiers and kept places of every watched run that ended; an unreadable answer ends nothing.
func (e *Ends) sweep(ctx context.Context) {
	for _, id := range e.watched() {
		reason, ended, err := e.check(ctx, id)
		switch {
		case err != nil:
			if ctx.Err() == nil {
				e.log.WarnContext(ctx, EndUnreadableLog, "run_id", string(id), "err", err)
			}
		case ended:
			e.mu.Lock()
			for t := range e.tiers[id] {
				t.end(reason)
			}
			e.mu.Unlock()
			e.leases.leave(string(id))
		}
	}
}

// watched lists the runs with a tier in flight or a kept lease place.
func (e *Ends) watched() []model.RunID {
	e.mu.Lock()
	ids := make([]model.RunID, 0, len(e.tiers))
	for id := range e.tiers {
		ids = append(ids, id)
	}
	e.mu.Unlock()
	for _, owner := range e.leases.kept() {
		if !slices.Contains(ids, model.RunID(owner)) {
			ids = append(ids, model.RunID(owner))
		}
	}
	return ids
}

// begin watches a tier of run id until done is called; nil Ends watches nothing.
func (e *Ends) begin(id model.RunID) (*tierEnd, func()) {
	if e == nil {
		return nil, func() {}
	}
	t := &tierEnd{done: make(chan struct{})}
	e.mu.Lock()
	if e.tiers[id] == nil {
		e.tiers[id] = map[*tierEnd]struct{}{}
	}
	e.tiers[id][t] = struct{}{}
	e.mu.Unlock()
	select {
	case e.wake <- struct{}{}:
	default:
	}
	return t, func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		delete(e.tiers[id], t)
		if len(e.tiers[id]) == 0 {
			delete(e.tiers, id)
		}
	}
}

// tierEnd is closed with its reason when the tier's run ended; a nil one never ends.
type tierEnd struct {
	once   sync.Once
	done   chan struct{}
	reason string
}

func (t *tierEnd) end(reason string) {
	t.once.Do(func() {
		t.reason = reason
		close(t.done)
	})
}

// Done is closed when the run ended; nil, which blocks for ever, for a nil tierEnd.
func (t *tierEnd) Done() <-chan struct{} {
	if t == nil {
		return nil
	}
	return t.done
}

// ended returns the reason once the run ended.
func (t *tierEnd) ended() (string, bool) {
	if t == nil {
		return "", false
	}
	select {
	case <-t.done:
		return t.reason, true
	default:
		return "", false
	}
}

// err is the ErrRunEnded of the ended tier.
func (t *tierEnd) err() error {
	reason, _ := t.ended()
	return fmt.Errorf("%w: %s", ErrRunEnded, reason)
}

// WithEnds returns a service like s whose tiers ends cancels when their run ended (SCENARIOS VF-64).
func (s *Service) WithEnds(ends *Ends) *Service {
	d := s.d
	d.Ends = ends
	return &Service{d: d}
}

// Leases is the service's host leases, which a run-end watch gives places back to.
func (s *Service) Leases() *Leases { return s.d.Leases }

// WatchEnds runs the service's run-end watch until ctx ends or Deps.Stop closes after the drain; without one it
// returns at once.
func (s *Service) WatchEnds(ctx context.Context) {
	if s.d.Ends != nil {
		s.d.Ends.Watch(ctx, s.d.Stop)
	}
}
