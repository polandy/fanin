// Package drain is fanind's drain switch: once on, no new work starts and what is in flight runs to its end.
package drain

import (
	"errors"
	"slices"
	"sync"
)

// ErrDraining refuses work that would start while fanind drains for a restart.
var ErrDraining = errors.New("fanind is draining for a restart; retry once it is back")

// ErrStopping refuses to cancel a drain that is part of a stop: the daemon exits once it ends.
var ErrStopping = errors.New("fanind is stopping, not only draining; a stop cannot be canceled")

// State is the drain switch shared by the scheduler, the API and the daemon; a nil State never drains.
type State struct {
	mu        sync.Mutex
	started   chan struct{}
	resumed   chan struct{}
	stopping  chan struct{}
	verifying map[string]int
	idle      chan struct{}
}

// New returns a State that does not drain yet.
func New() *State {
	idle := make(chan struct{})
	close(idle)
	return &State{started: make(chan struct{}), resumed: make(chan struct{}), stopping: make(chan struct{}), verifying: map[string]int{}, idle: idle}
}

// Start switches drain on and reports whether this call did it.
func (s *State) Start() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.startLocked()
}

func (s *State) startLocked() bool {
	select {
	case <-s.started:
		return false
	default:
		close(s.started)
		return true
	}
}

// Cancel switches a drain off and reports whether one was on; a nil State and a State not draining are a no-op.
// A stop cannot be canceled: it answers ErrStopping and the drain stays on.
func (s *State) Cancel() (bool, error) {
	if s == nil {
		return false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-s.stopping:
		return false, ErrStopping
	default:
	}
	select {
	case <-s.started:
	default:
		return false, nil
	}
	s.started = make(chan struct{})
	close(s.resumed)
	s.resumed = make(chan struct{})
	return true, nil
}

// Stop switches drain on and asks the daemon to exit once the drain ends.
func (s *State) Stop() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-s.stopping:
	default:
		close(s.stopping)
	}
	// stopping closes first: a reader that sees started also sees stopping
	s.startLocked()
}

// On reports whether drain is on.
func (s *State) On() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.onLocked()
}

func (s *State) onLocked() bool {
	select {
	case <-s.started:
		return true
	default:
		return false
	}
}

// Started is closed once drain is on and replaced by a fresh channel when it is canceled; nil on a nil State.
func (s *State) Started() <-chan struct{} {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.started
}

// Resumed is closed when the drain it was read in is canceled, and replaced then; nil on a nil State.
func (s *State) Resumed() <-chan struct{} {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.resumed
}

// Stopping is closed once a stop asked the daemon to exit; nil on a nil State.
func (s *State) Stopping() <-chan struct{} {
	if s == nil {
		return nil
	}
	return s.stopping
}

// BeginVerify counts a verify run of run as in flight until end is called; in drain it answers ErrDraining.
func (s *State) BeginVerify(run string) (end func(), err error) {
	if s == nil {
		return func() {}, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.onLocked() {
		return nil, ErrDraining
	}
	if len(s.verifying) == 0 {
		s.idle = make(chan struct{})
	}
	s.verifying[run]++
	var once sync.Once
	return func() { once.Do(func() { s.endVerify(run) }) }, nil
}

func (s *State) endVerify(run string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.verifying[run]--; s.verifying[run] <= 0 {
		delete(s.verifying, run)
	}
	if len(s.verifying) == 0 {
		close(s.idle)
	}
}

// Verifying lists the runs with a verify in flight, sorted; never nil.
func (s *State) Verifying() []string {
	if s == nil {
		return []string{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.verifying))
	for run := range s.verifying {
		out = append(out, run)
	}
	slices.Sort(out)
	return out
}

// VerifyIdle is closed while no verify run is in flight.
func (s *State) VerifyIdle() <-chan struct{} {
	if s == nil {
		c := make(chan struct{})
		close(c)
		return c
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.idle
}
