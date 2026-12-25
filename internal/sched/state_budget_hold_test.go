package sched

import (
	"context"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const (
	testHoldDrainTimeout = 10 * time.Minute
	testPushVerify       = 30 * time.Minute
)

func newHoldRig(t *testing.T) *budgetRig {
	t.Helper()
	r := newBudgetRig(t)
	r.h.cfg.DrainTimeout = config.Duration(testHoldDrainTimeout)
	r.h.cfg.Projects[0].PushVerifyTimeout = config.Duration(testPushVerify)
	r.restart()
	r.h.addTask(ownerTask(budgetTask))
	r.sync()
	return r
}

// drain starts the process drain and records its drain_started event, as the loop does.
func (r *budgetRig) drain() {
	r.h.t.Helper()
	r.sw.Start()
	r.syncDrains()
	r.s.startDrain(r.h.t.Context())
	r.sync()
}

func (r *budgetRig) cancelDrain() {
	r.h.t.Helper()
	if _, err := r.sw.Cancel(); err != nil {
		r.h.t.Fatal(err)
	}
	r.syncDrains()
	r.sync()
}

// reported seeds a running task whose run reported now.
func (r *budgetRig) reported() {
	r.h.t.Helper()
	r.state(model.TaskRunning)
	r.runTo(model.RunWorking, model.RunReported)
	r.event(model.EventResultReported, "done_pr", nil)
}

// quietAt moves to d and wants neither an event nor a question, after a check that held the budget for why.
func (r *budgetRig) quietAt(d time.Duration, why model.BudgetHold) {
	r.h.t.Helper()
	before := r.h.stats.StateBudgetHeld(why)
	r.at(d)
	if n, q := len(r.exceeded()), len(r.questions()); n != 0 || q != 0 {
		r.h.t.Fatalf("at %s: budget_exceeded = %d, questions = %d, want none", d, n, q)
	}
	if r.h.stats.StateBudgetHeld(why) <= before {
		r.h.t.Fatalf("at %s: held counter for %s stayed %d, want the check to have looked", d, why, before)
	}
}

// silentAt moves to d and wants neither an event nor a question.
func (r *budgetRig) silentAt(d time.Duration) {
	r.h.t.Helper()
	r.at(d)
	if n, q := len(r.exceeded()), len(r.questions()); n != 0 || q != 0 {
		r.h.t.Fatalf("at %s: budget_exceeded = %d, questions = %d, want none", d, n, q)
	}
}

func (r *budgetRig) asksAt(d time.Duration) {
	r.h.t.Helper()
	r.at(d)
	if n, q := len(r.exceeded()), len(r.questions()); n != 1 || q != 1 {
		r.h.t.Fatalf("at %s: budget_exceeded = %d, questions = %d, want 1 each", d, n, q)
	}
}

// see SCENARIOS WD-34
func TestStateBudgetDrain(t *testing.T) {
	parallel(t)
	t.Run("WD-34_DP-25_a_run_reported_in_a_drain_is_not_asked_about", func(t *testing.T) {
		r := newHoldRig(t)
		r.drain()
		r.reported()
		r.quietAt(3*time.Minute, model.BudgetHeldDrain)
		r.quietAt(6*time.Minute, model.BudgetHeldDrain)
	})

	t.Run("WD-34_after_the_drain_the_budget_starts_anew", func(t *testing.T) {
		r := newHoldRig(t)
		r.drain()
		r.reported()
		r.quietAt(5*time.Minute, model.BudgetHeldDrain)
		r.cancelDrain()
		r.silentAt(7*time.Minute - time.Second)
		r.asksAt(7 * time.Minute)
	})

	t.Run("WD-34_DP-25_past_the_drain_deadline_the_budget_counts_as_before", func(t *testing.T) {
		r := newHoldRig(t)
		r.drain()
		r.reported()
		r.quietAt(testHoldDrainTimeout-time.Second, model.BudgetHeldDrain)
		r.asksAt(testHoldDrainTimeout + SlotRepoll)
	})

	t.Run("WD-34_a_restart_after_the_drain_does_not_ask_about_the_old_age", func(t *testing.T) {
		r := newHoldRig(t)
		r.drain()
		r.reported()
		r.h.clk.Advance(5 * time.Minute)
		r.restart()
		r.silentAt(7*time.Minute - time.Second)
		r.asksAt(7 * time.Minute)
	})

	t.Run("WD-34_a_restart_after_the_drain_deadline_asks", func(t *testing.T) {
		r := newHoldRig(t)
		r.drain()
		r.reported()
		r.h.clk.Advance(testHoldDrainTimeout + time.Minute)
		r.restart()
		r.asksAt(testHoldDrainTimeout + time.Minute)
	})

	t.Run("WD-34_a_gate_read_goes_on_in_a_drain_and_keeps_its_budget", func(t *testing.T) {
		r := newHoldRig(t)
		r.drain()
		r.state(model.TaskRunning)
		r.runTo(model.RunWorking, model.RunReported)
		r.state(model.TaskGating)
		r.asksAt(2 * time.Minute)
	})

	t.Run("WD-34_a_stopping_drain_holds_the_gate_read_budget", func(t *testing.T) {
		r := newHoldRig(t)
		r.sw.Stop()
		r.drain()
		r.state(model.TaskRunning)
		r.runTo(model.RunWorking, model.RunReported)
		r.state(model.TaskGating)
		r.quietAt(2*time.Minute, model.BudgetHeldDrain)
	})

	t.Run("WD-34_DP-25_a_deploy_drain_holds_a_queued_blocked_budget_until_its_deadline", func(t *testing.T) {
		r := newHoldRig(t)
		r.h.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.StartDeployDrain(ctx, 25*time.Hour)
			return err
		})
		r.do(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.RecordQueueWait(ctx, projAlpha, budgetTask, model.WaitActivePR, "waits for a PR")
			return err
		})
		r.syncDrains()
		r.quietAt(24*time.Hour, model.BudgetHeldDrain)
		r.asksAt(25*time.Hour + SlotRepoll)
	})
}

// see SCENARIOS WD-35
func TestStateBudgetVerify(t *testing.T) {
	parallel(t)
	t.Run("WD-35_a_verify_in_flight_holds_the_reported_budget_and_its_end_starts_it_anew", func(t *testing.T) {
		r := newHoldRig(t)
		end, err := r.sw.BeginVerify(string(RunID(budgetTask, 1)))
		if err != nil {
			t.Fatal(err)
		}
		r.reported()
		r.quietAt(3*time.Minute, model.BudgetHeldVerify)
		end()
		r.silentAt(4 * time.Minute)
		r.asksAt(5 * time.Minute)
	})

	t.Run("WD-35_a_verify_past_its_own_limit_asks", func(t *testing.T) {
		r := newHoldRig(t)
		end, err := r.sw.BeginVerify(string(RunID(budgetTask, 1)))
		if err != nil {
			t.Fatal(err)
		}
		defer end()
		r.reported()
		r.quietAt(testPushVerify-time.Second, model.BudgetHeldVerify)
		r.asksAt(testPushVerify + SlotRepoll)
	})
}

// see SCENARIOS WD-36
func TestStateBudgetSlotWait(t *testing.T) {
	parallel(t)
	gating := func(r *budgetRig, state model.Verdict) {
		r.state(model.TaskRunning)
		r.runTo(model.RunWorking, model.RunReported)
		r.state(model.TaskGating)
		r.verdict(model.GateVerdict{State: state, Reason: model.ReasonCIRed})
		r.do(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.ArmTimer(ctx, store.Timer{Project: projAlpha, TaskID: budgetTask, Kind: "gate_poll",
				DueAt: epoch.Add(48 * time.Hour)})
			return err
		})
	}

	t.Run("WD-36_a_red_PR_whose_return_waits_for_a_slot_is_not_asked_about", func(t *testing.T) {
		r := newHoldRig(t)
		gating(r, model.VerdictRed)
		r.s.slotWaits[budgetTask] = &slotWait{}
		r.quietAt(2*time.Hour, model.BudgetHeldSlot)
		delete(r.s.slotWaits, budgetTask)
		r.silentAt(4*time.Hour - time.Minute)
		r.asksAt(4*time.Hour + SlotRepoll)
	})

	t.Run("WD-36_a_CI_run_that_does_not_finish_keeps_its_budget", func(t *testing.T) {
		r := newHoldRig(t)
		gating(r, model.VerdictPending)
		r.s.slotWaits[budgetTask] = &slotWait{}
		r.asksAt(2 * time.Hour)
	})

	t.Run("WD-34_a_drain_held_fix_round_does_not_count", func(t *testing.T) {
		r := newHoldRig(t)
		gating(r, model.VerdictRed)
		r.h.cfg.DrainTimeout = config.Duration(3 * time.Hour)
		r.s.d.Config.DrainTimeout = r.h.cfg.DrainTimeout
		r.drain()
		r.quietAt(2*time.Hour, model.BudgetHeldDrain)
	})
}

// see SCENARIOS WD-34, WD-35
func TestDriverWaits(t *testing.T) {
	parallel(t)
	check := func(r *budgetRig) {
		r.h.t.Helper()
		ctx := r.h.t.Context()
		runs, err := r.h.st.Runs(ctx, budgetTask)
		if err != nil {
			r.h.t.Fatal(err)
		}
		pr := progress{runs: map[model.TaskID][]model.Run{budgetTask: runs}}
		for range UndrivenPasses {
			p, _ := r.s.project(projAlpha)
			if err := r.s.checkDriver(ctx, p, r.h.task(budgetTask), pr, false, false); err != nil {
				r.h.t.Fatal(err)
			}
		}
	}
	undriven := func(r *budgetRig) int { return len(r.h.eventsOf(budgetTask, model.EventUndriven)) }

	t.Run("WD-34_a_reported_run_that_waits_for_the_drain_has_a_driver_until_its_deadline", func(t *testing.T) {
		r := newHoldRig(t)
		r.drain()
		r.reported()
		check(r)
		if n := undriven(r); n != 0 {
			t.Fatalf("undriven = %d in drain, want 0", n)
		}
		r.h.clk.Advance(testHoldDrainTimeout)
		check(r)
		if n := undriven(r); n != 1 {
			t.Fatalf("undriven = %d past the drain deadline, want 1", n)
		}
	})

	t.Run("WD-34_a_drain_does_not_end_an_open_undriven_episode", func(t *testing.T) {
		r := newHoldRig(t)
		r.reported()
		check(r)
		r.drain()
		check(r)
		if n := len(r.h.eventsOf(budgetTask, model.EventDriven)); n != 0 {
			t.Fatalf("driven = %d, want the episode to stay open", n)
		}
	})

	t.Run("WD-35_a_verify_in_flight_drives_the_reported_run", func(t *testing.T) {
		r := newHoldRig(t)
		end, err := r.sw.BeginVerify(string(RunID(budgetTask, 1)))
		if err != nil {
			t.Fatal(err)
		}
		r.reported()
		check(r)
		if n := undriven(r); n != 0 {
			t.Fatalf("undriven = %d during the verify, want 0", n)
		}
		end()
		check(r)
		if n := undriven(r); n != 1 {
			t.Fatalf("undriven = %d after the verify, want 1", n)
		}
	})
}

// see SCENARIOS WD-34
func TestSyncDrainFaults(t *testing.T) {
	parallel(t)
	t.Run("WD-34_an_unreadable_drain_history_is_an_error", func(t *testing.T) {
		r := newHoldRig(t)
		r.s.drains.loaded = false
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := r.s.syncDrain(ctx); err == nil || r.s.drains.loaded {
			t.Errorf("syncDrain = %v, loaded = %t, want an error and another try", err, r.s.drains.loaded)
		}
	})

	t.Run("WD-34_an_unwritable_drain_end_is_tried_again", func(t *testing.T) {
		r := newHoldRig(t)
		r.drain()
		if _, err := r.sw.Cancel(); err != nil {
			t.Fatal(err)
		}
		r.h.fault("events", "INSERT")
		if err := r.s.syncDrain(t.Context()); err == nil {
			t.Fatal("syncDrain = nil, want the failed write")
		}
		r.h.clearFault("events", "INSERT")
		r.syncDrains()
		if n := len(r.h.daemonEvents(model.EventDrainEnded)); n != 1 {
			t.Errorf("drain_ended = %d, want 1", n)
		}
	})
}

// see SCENARIOS DP-25
func TestStateBudgetDeployDrainRestart(t *testing.T) {
	parallel(t)
	t.Run("DP-25_the_first_step_after_a_restart_in_a_deploy_drain_asks_nothing", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].Budgets.State = testStateBudgets
		h := newHarness(t, cfg)
		h.withOwner()
		h.addTask(ownerTask(budgetTask))
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			if _, err := tx.RecordQueueWait(ctx, projAlpha, budgetTask, model.WaitActivePR, "waits for a PR"); err != nil {
				return err
			}
			_, err := tx.StartDeployDrain(ctx, 48*time.Hour)
			return err
		})
		h.clk.Advance(25 * time.Hour)
		h.start()
		h.quiet()
		if n, q := len(h.eventsOf(budgetTask, model.EventBudgetExceeded)), len(h.openQuestions()); n != 0 || q != 0 {
			t.Fatalf("budget_exceeded = %d, questions = %d in the deploy drain, want none", n, q)
		}
		if h.stats.StateBudgetHeld(model.BudgetHeldDrain) == 0 {
			t.Error("held counter = 0, want the first timer pass to have looked at the task")
		}
	})
}
