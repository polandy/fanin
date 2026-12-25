package sched

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// see SCENARIOS GH-56
func TestForgeOutageUnreadableStore(t *testing.T) {
	parallel(t)
	t.Run("GH-56_an_unreadable_store_is_an_error_never_a_lifted_hold", func(t *testing.T) {
		h := newHarness(t, brokenGateConfig())
		s := &Scheduler{d: Deps{Store: h.st, Clock: h.clk, Outages: &fakeOutages{}, Log: slog.New(slog.DiscardHandler)},
			outageReading: map[model.TaskID]bool{}, busy: map[model.TaskID]turnState{}}
		if err := h.st.Close(); err != nil {
			t.Fatal(err)
		}
		ctx, p := t.Context(), brokenGateConfig().Projects[0]
		run := model.Run{ID: RunID("a1", 1), TaskID: "a1"}
		if err := s.forgeOutage(ctx, p, run, prNumber, gate.Result{Head: headFirst}); err == nil {
			t.Error("forgeOutage on a closed store = nil, want an error")
		}
		if err := s.fireForgeOutage(ctx, p, store.Timer{TaskID: "a1", Kind: TimerForgeOutage}); err == nil {
			t.Error("fireForgeOutage on a closed store = nil, want an error")
		}
		if err := s.outageOver(ctx, p, "a1", headFirst, []int64{7}); err == nil {
			t.Error("outageOver on a closed store = nil, want an error")
		}
		if err := s.regateOutage(ctx, p, "a1"); err == nil {
			t.Error("regateOutage on a closed store = nil, want an error")
		}
		if err := s.outageEvent(ctx, p, "a1", model.OutageDegraded, headFirst, "down"); err == nil {
			t.Error("outageEvent on a closed store = nil, want an error")
		}
		if err := s.liftOrphanOutages(ctx, progress{}); err == nil {
			t.Error("liftOrphanOutages on a closed store = nil, want an error")
		}
	})
}

// outageCalls is a scheduler off the loop on a store with task a1 in state and its outage poll armed; the outage
// hold is set when held.
func outageCalls(t *testing.T, state model.TaskState, held bool) (*harness, *Scheduler, *fakeOutages, store.Timer) {
	t.Helper()
	cfg := brokenGateConfig()
	cfg.Projects[0].Gate.GitHub.StatusInterval = config.Duration(statusEvery)
	h := newHarness(t, cfg)
	h.addTask(ownerTask("a1"))
	if state == model.TaskGating {
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetTaskState(ctx, "a1", model.TaskRunning, "test"); err != nil {
				return err
			}
			if err := tx.SetTaskState(ctx, "a1", model.TaskGating, "test"); err != nil {
				return err
			}
			return tx.SetTaskPR(ctx, "a1", prNumber)
		})
	}
	tm := store.Timer{Project: projAlpha, TaskID: "a1", Kind: TimerForgeOutage, DueAt: h.clk.Now()}
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		var err error
		if tm.ID, err = tx.ArmTimer(ctx, tm); err != nil || !held {
			return err
		}
		_, err = tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldMerge, Reason: OutageHoldReason + "#42"})
		return err
	})
	o := &fakeOutages{statuses: []forge.Health{{Operational: true}}}
	s := wired(&Scheduler{d: Deps{Store: h.st, Clock: h.clk, Outages: o, Log: slog.New(slog.DiscardHandler)},
		projects: cfg.Projects, outageReading: map[model.TaskID]bool{}, busy: map[model.TaskID]turnState{},
		gates: map[model.TaskID]gate.State{}})
	return h, s, o, tm
}

// see SCENARIOS GH-56
func TestForgeOutagePollGuards(t *testing.T) {
	parallel(t)
	p := brokenGateConfig().Projects[0]
	p.Gate.GitHub.StatusInterval = config.Duration(statusEvery)

	t.Run("GH-56_a_poll_of_a_task_that_left_gating_disarms_itself", func(t *testing.T) {
		h, s, o, tm := outageCalls(t, model.TaskQueued, false)
		if err := s.fireForgeOutage(t.Context(), p, tm); err != nil {
			t.Fatal(err)
		}
		if got := h.timers("a1"); len(got) != 0 {
			t.Errorf("timers = %v, want the outage poll disarmed", got)
		}
		if err := s.regateOutage(t.Context(), p, "a1"); err != nil {
			t.Fatal(err)
		}
		if n := o.statusReads(); n != 0 {
			t.Errorf("status reads = %d, want none for a task that left gating", n)
		}
	})

	t.Run("GH-56_a_poll_while_a_status_read_is_in_flight_starts_no_second_read", func(t *testing.T) {
		h, s, o, tm := outageCalls(t, model.TaskGating, false)
		s.outageReading["a1"] = true
		if err := s.fireForgeOutage(t.Context(), p, tm); err != nil {
			t.Fatal(err)
		}
		want := map[string]time.Time{TimerForgeOutage: h.clk.Now().Add(statusEvery)}
		if diff := cmp.Diff(want, h.timers("a1")); diff != "" {
			t.Errorf("timers (-want +got):\n%s", diff)
		}
		if n := o.statusReads(); n != 0 {
			t.Errorf("status reads = %d, want none while one is in flight", n)
		}
	})
}

// The tables and writes a forge outage store fault aborts.
const (
	tableHolds  = "holds"
	tableEvents = "events"
	sqlInsert   = "INSERT"
	sqlUpdate   = "UPDATE"
	sqlDelete   = "DELETE"
)

// see SCENARIOS GH-56
func TestForgeOutageStoreFaults(t *testing.T) {
	parallel(t)
	p := brokenGateConfig().Projects[0]
	p.Gate.GitHub.StatusInterval = config.Duration(statusEvery)
	run := model.Run{ID: RunID("a1", 1), TaskID: "a1"}
	held := gate.Result{Head: headFirst}
	for _, tc := range []struct {
		name, table, op string
		held            bool
		call            func(ctx context.Context, s *Scheduler, tm store.Timer) error
	}{
		{"GH-56_a_failed_hold_write_is_an_error_never_an_unheld_outage", tableHolds, sqlInsert, false,
			func(ctx context.Context, s *Scheduler, _ store.Timer) error {
				return s.forgeOutage(ctx, p, run, prNumber, held)
			}},
		{"GH-56_a_failed_event_write_is_an_error_never_a_silent_hold", tableEvents, sqlInsert, false,
			func(ctx context.Context, s *Scheduler, _ store.Timer) error {
				return s.forgeOutage(ctx, p, run, prNumber, held)
			}},
		{"GH-56_a_failed_rearm_is_an_error_never_a_lost_poll", tableTimers, sqlInsert, false,
			func(ctx context.Context, s *Scheduler, tm store.Timer) error { return s.fireForgeOutage(ctx, p, tm) }},
		{"GH-56_a_failed_rerun_record_is_an_error_never_a_lifted_hold", tableEvents, sqlInsert, true,
			func(ctx context.Context, s *Scheduler, _ store.Timer) error {
				return s.outageOver(ctx, p, "a1", headFirst, startupFailed.StartupFailed)
			}},
		{"GH-56_a_failed_lift_is_an_error_never_a_lifted_hold", tableHolds, sqlUpdate, true,
			func(ctx context.Context, s *Scheduler, _ store.Timer) error {
				return s.outageOver(ctx, p, "a1", headFirst, startupFailed.StartupFailed)
			}},
		{"GH-56_a_failed_poll_disarm_is_an_error_never_a_lifted_hold", tableTimers, sqlDelete, false,
			func(ctx context.Context, s *Scheduler, _ store.Timer) error {
				return s.outageOver(ctx, p, "a1", headFirst, startupFailed.StartupFailed)
			}},
		{"GH-56_a_failed_orphan_lift_is_an_error_never_a_lifted_hold", tableHolds, sqlUpdate, true,
			func(ctx context.Context, s *Scheduler, _ store.Timer) error {
				return s.liftOrphanOutages(ctx, progress{})
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, s, _, tm := outageCalls(t, model.TaskGating, tc.held)
			h.fault(tc.table, tc.op)
			if err := tc.call(t.Context(), s, tm); err == nil {
				t.Errorf("with %s %s failing = nil, want an error", tc.table, tc.op)
			}
		})
	}
}
