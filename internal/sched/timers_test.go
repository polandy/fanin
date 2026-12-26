package sched

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/metrics"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// fakeTimerHost is the part of the scheduler a Timers test calls; any other host call panics on the nil embedded
// interface.
type fakeTimerHost struct {
	timerHost
	projects []config.Project
	payErr   error
	fireErr  error
	fired    []string
	heldErr  []error
	pausedP  map[string]bool
	gated    []string
}

func (f *fakeTimerHost) logFor(string, model.TaskID, model.RunID) *slog.Logger {
	return slog.New(slog.DiscardHandler)
}

func (f *fakeTimerHost) payBudgets(context.Context) error { return f.payErr }

func (f *fakeTimerHost) project(name string) (config.Project, bool) {
	for _, p := range f.projects {
		if p.Name == name {
			return p, true
		}
	}
	return config.Project{}, false
}

func (f *fakeTimerHost) errHeld(string) bool { return false }

func (f *fakeTimerHost) firerOf(string) func(context.Context, config.Project, store.Timer) error {
	return func(_ context.Context, _ config.Project, t store.Timer) error {
		f.fired = append(f.fired, string(t.TaskID))
		return f.fireErr
	}
}

func (f *fakeTimerHost) holdProject(_ context.Context, _ string, _ *slog.Logger, err error) {
	f.heldErr = append(f.heldErr, err)
}

func (f *fakeTimerHost) quotaUntil() (time.Time, bool) { return time.Time{}, false }
func (f *fakeTimerHost) quotaPlanned(string) bool      { return false }
func (f *fakeTimerHost) projectList() []config.Project { return f.projects }
func (f *fakeTimerHost) paused(project string) bool    { return f.pausedP[project] }
func (f *fakeTimerHost) watchGated(_ context.Context, p config.Project) error {
	f.gated = append(f.gated, p.Name)
	return nil
}

func newUnitTimers(t *testing.T, d Deps) (*Timers, *fakeTimerHost) {
	t.Helper()
	host := &fakeTimerHost{projects: []config.Project{{Name: projAlpha}}, pausedP: map[string]bool{}}
	tm := newTimers(&d, host)
	return &tm, host
}

// armAt arms a timer of kind for task in st, due at due, and returns it.
func armAt(t *testing.T, st *store.Store, task model.TaskID, kind string, due time.Time) store.Timer {
	t.Helper()
	tm := store.Timer{Project: projAlpha, TaskID: task, Kind: kind, DueAt: due}
	if err := st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
		id, err := tx.ArmTimer(ctx, tm)
		tm.ID = id
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return tm
}

// see SCENARIOS WD-1, WD-8
func TestTimersFire(t *testing.T) {
	t.Run("WD-38_a_cyclic_chain_does_not_keep_a_due_timer_from_firing", func(t *testing.T) {
		st := openStore(t)
		armAt(t, st, "a1", TimerStall, epoch)
		tm, host := newUnitTimers(t, Deps{Store: st})
		host.payErr = fmt.Errorf("c1: %w", model.ErrSupersedeCycle)
		if err := tm.fireTimers(t.Context()); !errors.Is(err, model.ErrSupersedeCycle) {
			t.Errorf("fireTimers = %v, want %v", err, model.ErrSupersedeCycle)
		}
		if len(host.fired) != 1 {
			t.Errorf("fired %v, want a1", host.fired)
		}
	})

	t.Run("WD-1_every_due_timer_fires_and_a_failed_one_holds_only_its_project", func(t *testing.T) {
		st := openStore(t)
		armAt(t, st, "a1", TimerStall, epoch)
		armAt(t, st, "b1", TimerTimeout, epoch)
		armAt(t, st, "c1", TimerStall, epoch.Add(time.Hour))
		tm, host := newUnitTimers(t, Deps{Store: st})
		host.fireErr = errUnitStore
		if err := tm.fireTimers(t.Context()); err != nil {
			t.Fatal(err)
		}
		if len(host.fired) != 2 || len(host.heldErr) != 2 || !errors.Is(host.heldErr[0], errUnitStore) {
			t.Errorf("fired %v, held %v; want the two due timers fired and each failure held", host.fired, host.heldErr)
		}
	})
	t.Run("WD-8_a_timer_of_a_project_not_driven_here_is_left_alone", func(t *testing.T) {
		st := openStore(t)
		armAt(t, st, "a1", TimerStall, epoch)
		tm, host := newUnitTimers(t, Deps{Store: st})
		host.projects = nil
		if err := tm.fireTimers(t.Context()); err != nil || len(host.fired) != 0 {
			t.Errorf("fireTimers = %v with %v fired, want nil and none", err, host.fired)
		}
	})
	t.Run("WD-8_an_unreadable_store_is_an_error_never_a_fire", func(t *testing.T) {
		tm, host := newUnitTimers(t, Deps{Store: closedStore(t, clock.NewManual(epoch))})
		if err := tm.fireTimers(t.Context()); err == nil || len(host.fired) != 0 {
			t.Errorf("fireTimers on a closed store = %v with %v fired, want an error and none", err, host.fired)
		}
	})
	t.Run("WD-8_a_failed_budget_pass_fires_nothing", func(t *testing.T) {
		st := openStore(t)
		armAt(t, st, "a1", TimerStall, epoch)
		tm, host := newUnitTimers(t, Deps{Store: st})
		host.payErr = errUnitStore
		if err := tm.fireTimers(t.Context()); !errors.Is(err, errUnitStore) || len(host.fired) != 0 {
			t.Errorf("fireTimers = %v with %v fired, want %v and none", err, host.fired, errUnitStore)
		}
	})
}

// see SCENARIOS WD-8
func TestTimersRearm(t *testing.T) {
	t.Run("WD-8_a_rearm_moves_the_timer_to_its_new_due_time", func(t *testing.T) {
		st := openStore(t)
		old := armAt(t, st, "a1", TimerStall, epoch)
		tm, _ := newUnitTimers(t, Deps{Store: st})
		due := epoch.Add(time.Hour)
		if err := tm.rearm(t.Context(), old, due, nil); err != nil {
			t.Fatal(err)
		}
		timers, err := tm.taskTimers(t.Context(), "a1")
		if err != nil {
			t.Fatal(err)
		}
		if len(timers) != 1 || !timers[0].DueAt.Equal(due) {
			t.Errorf("timers after rearm = %+v, want one due at %v", timers, due)
		}
	})
	t.Run("WD-8_a_timer_an_earlier_one_disarmed_is_left_alone", func(t *testing.T) {
		st := openStore(t)
		tm, _ := newUnitTimers(t, Deps{Store: st})
		ran := false
		err := tm.rearm(t.Context(), store.Timer{ID: "missing-timer", Project: projAlpha, TaskID: "a1", Kind: TimerStall},
			epoch.Add(time.Hour), func(context.Context, *store.Tx) error {
				ran = true
				return nil
			})
		if err != nil || ran {
			t.Errorf("rearm of a gone timer = %v, extra ran %v; want nil and nothing written", err, ran)
		}
	})
	t.Run("WD-8_a_failed_extra_write_keeps_the_old_timer", func(t *testing.T) {
		st := openStore(t)
		old := armAt(t, st, "a1", TimerStall, epoch)
		tm, _ := newUnitTimers(t, Deps{Store: st})
		err := tm.rearm(t.Context(), old, time.Time{}, func(context.Context, *store.Tx) error { return errUnitStore })
		if !errors.Is(err, errUnitStore) {
			t.Fatalf("rearm = %v, want %v", err, errUnitStore)
		}
		if timers, err := tm.taskTimers(t.Context(), "a1"); err != nil || len(timers) != 1 {
			t.Errorf("timers after a failed rearm = %+v, %v; want the old one kept", timers, err)
		}
	})
	t.Run("WD-8_the_hold_and_queue_timers_are_not_the_task_s", func(t *testing.T) {
		st := openStore(t)
		armAt(t, st, "a1", TimerCIHold, epoch)
		armAt(t, st, "a1", TimerAutoResume, epoch)
		tm, _ := newUnitTimers(t, Deps{Store: st})
		if timers, err := tm.taskTimers(t.Context(), "a1"); err != nil || len(timers) != 0 {
			t.Errorf("taskTimers = %+v, %v; want none of the hold's or the queue's", timers, err)
		}
	})
	t.Run("WD-8_unreadable_timers_are_an_error", func(t *testing.T) {
		tm, _ := newUnitTimers(t, Deps{Store: closedStore(t, clock.NewManual(epoch))})
		if _, err := tm.taskTimers(t.Context(), "a1"); err == nil {
			t.Error("taskTimers on a closed store = nil, want an error")
		}
	})
}

// see SCENARIOS WD-13
func TestTimersWatchStalls(t *testing.T) {
	t.Run("WD-13_a_paused_project_is_no_stall", func(t *testing.T) {
		stats := &metrics.Loop{}
		tm, host := newUnitTimers(t, Deps{Stats: stats})
		host.projects[0].LoopStallAfter = config.Duration(time.Minute)
		host.pausedP[projAlpha] = true
		tm.stalled[projAlpha] = true
		tm.stallWake = epoch
		if err := tm.watchStalls(t.Context()); err != nil {
			t.Fatal(err)
		}
		if tm.stalled[projAlpha] || stats.Stalled() != 0 || !tm.stallWake.IsZero() || len(host.gated) != 0 {
			t.Errorf("stalled %v (%d counted), wake %v, gated %v; want the project cleared and nothing watched",
				tm.stalled, stats.Stalled(), tm.stallWake, host.gated)
		}
	})
	t.Run("WD-13_the_next_stall_wake_is_the_earliest_due", func(t *testing.T) {
		tm, _ := newUnitTimers(t, Deps{})
		tm.wakeStallBy(epoch.Add(time.Hour))
		tm.wakeStallBy(epoch)
		tm.wakeStallBy(epoch.Add(2 * time.Hour))
		if !tm.stallWake.Equal(epoch) {
			t.Errorf("stall wake = %v, want %v", tm.stallWake, epoch)
		}
	})
}

// see SCENARIOS AW-40
func TestTimersRunaway(t *testing.T) {
	t.Run("AW-40_a_task_without_runs_is_no_runaway", func(t *testing.T) {
		tm, _ := newUnitTimers(t, Deps{Store: openStore(t)})
		if lead, ok, err := tm.runaway(t.Context(), "a1"); err != nil || ok || lead != "" {
			t.Errorf("runaway = %q, %v, %v; want none", lead, ok, err)
		}
	})
	t.Run("AW-40_unreadable_runs_are_an_error_never_a_runaway", func(t *testing.T) {
		tm, _ := newUnitTimers(t, Deps{Store: closedStore(t, clock.NewManual(epoch))})
		if _, ok, err := tm.runaway(t.Context(), "a1"); err == nil || ok {
			t.Errorf("runaway on a closed store = %v, %v; want an error", ok, err)
		}
	})
}
