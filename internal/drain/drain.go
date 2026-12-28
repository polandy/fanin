// Package drain is fanind's drain switch: once on, no new work starts and what is in flight runs to its end. A drain
// that finds verify runs in flight first holds new ones only, until the last of them ended.
package drain

import (
	"errors"
	"log/slog"
	"slices"
	"sync"
)

// Stage is how far a drain is.
type Stage string

const (
	// StageNone is a State that does not drain.
	StageNone Stage = ""
	// StageVerifyHold refuses new verify runs only and waits for those in flight.
	StageVerifyHold Stage = "verify_hold"
	// StageDraining is the full drain.
	StageDraining Stage = "draining"
)

const (
	// HoldLog is logged with the count of verify runs in flight when a drain begins with the hold.
	HoldLog = "drain: holding new verify runs"
	// HoldEndedLog is logged when the last verify run ended and the hold became the full drain.
	HoldEndedLog = "drain: verify runs ended, draining"
)

// ErrDraining refuses work that would start while fanind drains for a restart.
var ErrDraining = errors.New("fanind is draining for a restart; retry once it is back")

// ErrStopping refuses to cancel a drain that is part of a stop: the daemon exits once it ends.
var ErrStopping = errors.New("fanind is stopping, not only draining; a stop cannot be canceled")

// State is the drain switch shared by the scheduler, the API and the daemon; a nil State never drains.
type State struct {
	log       *slog.Logger
	mu        sync.Mutex
	hold      bool
	started   chan struct{}
	changed   chan struct{}
	stopping  chan struct{}
	verifying map[string]int
	idle      chan struct{}
	// held closes when the hold begins: no verify step starts; a cancel replaces a closed one.
	held chan struct{}
}

// New returns a State that does not drain yet.
func New() *State {
	idle := make(chan struct{})
	close(idle)
	return &State{log: slog.New(slog.DiscardHandler), started: make(chan struct{}), changed: make(chan struct{}),
		stopping: make(chan struct{}), verifying: map[string]int{}, idle: idle,
		held: make(chan struct{})}
}

// WithLog makes s log its verify hold to log and returns s; call it before s is shared.
func (s *State) WithLog(log *slog.Logger) *State {
	if s != nil && log != nil {
		s.log = log
	}
	return s
}

// Start begins a drain and reports whether this call did it: the verify hold with a verify run in flight, else the
// full drain.
func (s *State) Start() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hold {
		return false
	}
	if len(s.verifying) == 0 || s.onLocked() {
		return s.startLocked()
	}
	s.hold = true
	close(s.held)
	s.changedLocked()
	s.log.Info(HoldLog, "count", len(s.verifying))
	return true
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

func (s *State) changedLocked() {
	close(s.changed)
	s.changed = make(chan struct{})
}

// Cancel ends either stage of a drain and reports whether one was on; a nil State and a State not draining are a no-op.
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
	if isClosed(s.held) {
		s.held = make(chan struct{})
	}
	if s.hold {
		s.hold = false
		s.changedLocked()
		return true, nil
	}
	select {
	case <-s.started:
	default:
		return false, nil
	}
	s.started = make(chan struct{})
	s.changedLocked()
	return true, nil
}

// Stop switches the full drain on, also from the verify hold, and asks the daemon to exit once the drain ends.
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
	s.hold = false
	// stopping closes first: a reader that sees started also sees stopping
	s.startLocked()
}

// Draining reports whether a drain is on in either stage.
func (s *State) Draining() bool {
	stage, _ := s.Status()
	return stage != StageNone
}

// Status is the stage of the drain and the runs with a verify in flight, sorted and never nil, read at one moment.
func (s *State) Status() (stage Stage, verifying []string) {
	if s == nil {
		return StageNone, []string{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.hold:
		stage = StageVerifyHold
	case s.onLocked():
		stage = StageDraining
	}
	verifying = make([]string, 0, len(s.verifying))
	for run := range s.verifying {
		verifying = append(verifying, run)
	}
	slices.Sort(verifying)
	return stage, verifying
}

// On reports whether the full drain is on; it is false in the verify hold.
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

// Started is closed once the full drain is on and replaced by a fresh channel when it is canceled; nil on a nil State.
func (s *State) Started() <-chan struct{} {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.started
}

// Changed is closed when the verify hold begins or either stage is canceled, and replaced then; Started tells the full
// drain. It is nil on a nil State.
func (s *State) Changed() <-chan struct{} {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.changed
}

// Stopping is closed once a stop asked the daemon to exit; nil on a nil State.
func (s *State) Stopping() <-chan struct{} {
	if s == nil {
		return nil
	}
	return s.stopping
}

// BeginVerify counts a verify run of run as in flight until end is called; in either stage of a drain it
// answers ErrDraining.
func (s *State) BeginVerify(run string) (end func(), err error) {
	if s == nil {
		return func() {}, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hold || s.onLocked() {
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
	if len(s.verifying) > 0 {
		return
	}
	close(s.idle)
	if s.hold {
		s.hold = false
		s.startLocked()
		s.log.Info(HoldEndedLog)
	}
}

// Verifying lists the runs with a verify in flight, sorted; never nil.
func (s *State) Verifying() []string {
	_, runs := s.Status()
	return runs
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

// Held is closed once the verify hold begins and stays closed into the full drain; a cancel replaces it. A verify
// tier reads it right after BeginVerify: once it is closed, no further step of the tier starts and a wait for the host
// lease ends (SCENARIOS RP-53). Nil on a nil State.
func (s *State) Held() <-chan struct{} {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.held
}

// isClosed reports whether c is closed.
func isClosed(c chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}
