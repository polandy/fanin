package explore

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/safego"
	"github.com/polandy/fanin/internal/store"
)

// TimerPrefix starts the kind of a project's explore timer row; the rest is the project.
const TimerPrefix = "explore:"

// Retry is the wait after a failed arm or fire before the next try.
const Retry = time.Minute

// Scheduler arms one timer row per project with an explore block on its nightly grid and starts the run when it
// is due (SCENARIOS EX-6, EX-7).
type Scheduler struct {
	Config config.Config
	Store  *store.Store
	Clock  clock.Clock
	// Start runs the project's explore run; it is called on its own goroutine, at most once at a time per project.
	Start func(ctx context.Context, project string)
	// Log is nil for no logging.
	Log *slog.Logger

	mu      sync.Mutex
	running map[string]bool
}

// NextGrid is the first grid point of the daily hour:minute after now, in now's location.
func NextGrid(now time.Time, hour, minute int) time.Time {
	d := time.Date(now.Year(), now.Month(), now.Day(), hour, minute, 0, 0, now.Location())
	if !d.After(now) {
		d = d.AddDate(0, 0, 1)
	}
	return d
}

func (s *Scheduler) next(project string) (time.Time, error) {
	p, ok := s.project(project)
	if !ok || p.Explore == nil {
		return time.Time{}, fmt.Errorf("explore: project %s has no explore block", project)
	}
	h, m, err := p.Explore.TimeOfDay()
	if err != nil {
		return time.Time{}, fmt.Errorf("explore: project %s: %w", project, err)
	}
	return NextGrid(s.Clock.Now(), h, m), nil
}

func (s *Scheduler) project(name string) (config.Project, bool) {
	for _, p := range s.Config.Projects {
		if p.Name == name {
			return p, true
		}
	}
	return config.Project{}, false
}

func (s *Scheduler) explores(project string) bool {
	p, ok := s.project(project)
	return ok && p.Explore != nil
}

// Arm arms the next grid point for each explore project without a timer and disarms the rest.
func (s *Scheduler) Arm(ctx context.Context) error {
	armed, err := s.Store.ArmedTimers(ctx)
	if err != nil {
		return err
	}
	return s.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		have := map[string]bool{}
		for _, tm := range armed {
			project, ok := strings.CutPrefix(tm.Kind, TimerPrefix)
			if !ok {
				continue
			}
			if s.explores(project) && tm.Project == project && !have[project] {
				have[project] = true
				continue
			}
			if err := tx.DisarmTimer(ctx, tm.ID); err != nil {
				return err
			}
		}
		for _, p := range s.Config.Projects {
			name := p.Name
			if p.Explore == nil || have[name] {
				continue
			}
			due, err := s.next(name)
			if err != nil {
				return err
			}
			if _, err := tx.ArmTimer(ctx, store.Timer{Project: name, Kind: TimerPrefix + name, DueAt: due}); err != nil {
				return err
			}
		}
		return nil
	})
}

// Fire starts the run of every due timer and re-arms it at the next grid point after now; missed nights fire once.
func (s *Scheduler) Fire(ctx context.Context) error {
	due, err := s.Store.DueTimers(ctx)
	if err != nil {
		return err
	}
	for _, tm := range due {
		project, ok := strings.CutPrefix(tm.Kind, TimerPrefix)
		if !ok {
			continue
		}
		known := s.explores(project)
		var next time.Time
		if known {
			if next, err = s.next(project); err != nil {
				return err
			}
		}
		if err := s.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			if err := tx.DisarmTimer(ctx, tm.ID); err != nil {
				return err
			}
			if !known {
				return nil
			}
			_, err := tx.ArmTimer(ctx, store.Timer{Project: project, Kind: tm.Kind, DueAt: next})
			return err
		}); err != nil {
			return fmt.Errorf("explore: rearm %s: %w", project, err)
		}
		if known {
			s.start(ctx, project)
		}
	}
	return nil
}

// start runs Start for project unless its previous run still goes.
func (s *Scheduler) start(ctx context.Context, project string) {
	s.mu.Lock()
	if s.running == nil {
		s.running = map[string]bool{}
	}
	if s.running[project] {
		s.mu.Unlock()
		s.log().InfoContext(ctx, "explore: previous run still going; night skipped", "project", project)
		return
	}
	s.running[project] = true
	s.mu.Unlock()
	safego.Go(ctx, s.log(), func(c context.Context) {
		defer func() {
			s.mu.Lock()
			delete(s.running, project)
			s.mu.Unlock()
		}()
		s.Start(c, project)
	})
}

// Run arms, then fires due timers until ctx ends; a failure is logged and retried.
func (s *Scheduler) Run(ctx context.Context) {
	armed := false
	for {
		var err error
		if !armed {
			err = s.Arm(ctx)
			armed = err == nil
		}
		if err == nil {
			err = s.Fire(ctx)
		}
		wait := Retry
		if err == nil {
			wait, err = s.untilNext(ctx)
		}
		if err != nil {
			s.log().ErrorContext(ctx, "explore: scheduler failed; retrying", "err", err, "retry", Retry)
			wait = Retry
		}
		select {
		case <-ctx.Done():
			return
		case <-s.Clock.After(wait):
		}
	}
}

func (s *Scheduler) untilNext(ctx context.Context) (time.Duration, error) {
	armed, err := s.Store.ArmedTimers(ctx)
	if err != nil {
		return 0, err
	}
	for _, tm := range armed {
		if strings.HasPrefix(tm.Kind, TimerPrefix) {
			return max(tm.DueAt.Sub(s.Clock.Now()), 0), nil
		}
	}
	return Retry, nil
}

func (s *Scheduler) log() *slog.Logger {
	if s.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return s.Log
}
