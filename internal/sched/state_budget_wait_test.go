package sched

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

// move sets the state of id and syncs its events.
func (r *budgetRig) move(id model.TaskID, st model.TaskState) {
	r.h.t.Helper()
	r.do(func(ctx context.Context, tx *store.Tx) error { return tx.SetTaskState(ctx, id, st, "test") })
}

// supersede replaces old by a new task in one transaction, as fanin task supersede does.
func (r *budgetRig) supersede(old, by model.TaskID) {
	r.h.t.Helper()
	r.h.addTask(ownerTask(by))
	r.do(func(ctx context.Context, tx *store.Tx) error { return owner.SupersedeTx(ctx, tx, old, by, "test") })
}

// serialRig is a budgetRig of a strictly serial project whose task h0 holds a PR in state.
func serialRig(t *testing.T, state model.TaskState) *budgetRig {
	t.Helper()
	r := newBudgetRig(t)
	r.h.cfg.Projects[0].Serial = true
	r.restart()
	r.h.seedOpenPR("h0", state)
	r.sync()
	return r
}

// wantAsked checks that exactly the tasks want have an open budget question.
func (r *budgetRig) wantAsked(want ...model.TaskID) {
	r.h.t.Helper()
	got := r.budgetAsked()
	if len(got) != len(want) {
		r.h.t.Fatalf("budget questions for %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			r.h.t.Fatalf("budget questions for %v, want %v", got, want)
		}
	}
}

// wantNamed checks that the only budget question holds every part.
func (r *budgetRig) wantNamed(parts ...string) {
	r.h.t.Helper()
	qs := r.questions()
	if len(qs) != 1 {
		r.h.t.Fatalf("budget questions = %d, want 1", len(qs))
	}
	for _, p := range parts {
		if !strings.Contains(qs[0].Question, p) {
			r.h.t.Errorf("question %q does not name %q", qs[0].Question, p)
		}
	}
}

// see SCENARIOS WD-28: a superseded predecessor stands for its replacement.
func TestStateBudgetSuperseded(t *testing.T) {
	t.Run("WD-28_a_failed_predecessor_superseded_by_a_running_replacement_is_silent", func(t *testing.T) {
		r := newBudgetRig(t)
		r.h.addTask(ownerTask("x0"))
		r.sync()
		r.move("x0", model.TaskRunning)
		r.queuedAfter("c1", "x0", model.WaitPredecessor)
		r.at(time.Hour)
		r.move("x0", model.TaskFailed)
		if r.h.timers("c1")[TimerStateBudget].IsZero() {
			t.Fatal("no state_budget of c1 behind the failed x0, want one armed")
		}
		r.at(2 * time.Hour)
		r.supersede("x0", "x1")
		if due := r.h.timers("c1")[TimerStateBudget]; !due.IsZero() {
			t.Errorf("state_budget of c1 armed at %v after the supersede, want none", due)
		}
		r.move("x1", model.TaskRunning)
		r.at(72 * time.Hour)
		r.wantAsked()
	})

	t.Run("WD-28_a_replacement_that_fails_puts_the_waiter_on_the_clock_from_there", func(t *testing.T) {
		r := newBudgetRig(t)
		r.h.addTask(ownerTask("x0"))
		r.sync()
		r.move("x0", model.TaskRunning)
		r.move("x0", model.TaskFailed)
		r.queuedAfter("c1", "x0", model.WaitPredecessor)
		r.supersede("x0", "x1")
		r.move("x1", model.TaskRunning)
		r.at(10 * time.Hour)
		r.move("x1", model.TaskFailed)
		if got, want := r.h.timers("c1")[TimerStateBudget], epoch.Add(34*time.Hour); !got.Equal(want) {
			t.Fatalf("state_budget of c1 due = %v, want %v", got, want)
		}
		r.at(34 * time.Hour)
		r.wantAsked("c1")
		r.wantNamed("Task c1", "x1", "failed")
	})

	t.Run("WD-28_a_cyclic_chain_is_an_error_and_asks_nothing", func(t *testing.T) {
		r := newBudgetRig(t)
		r.h.addTask(ownerTask("x0"))
		r.h.addTask(ownerTask("x1"))
		r.sync()
		for _, id := range []model.TaskID{"x0", "x1"} {
			r.move(id, model.TaskRunning)
			r.move(id, model.TaskFailed)
		}
		r.queuedAfter("c1", "x0", model.WaitPredecessor)
		r.h.sql(`UPDATE tasks SET superseded_by = 'x1' WHERE id = 'x0'`)
		r.h.sql(`UPDATE tasks SET superseded_by = 'x0' WHERE id = 'x1'`)
		p := r.h.cfg.Projects[0]
		tm := store.Timer{Project: projAlpha, TaskID: "c1", Kind: TimerStateBudget}
		if err := r.s.fireStateBudget(t.Context(), p, tm); !errors.Is(err, model.ErrSupersedeCycle) {
			t.Errorf("fireStateBudget = %v, want %v", err, model.ErrSupersedeCycle)
		}
		if err := r.s.budgetOnEvent(t.Context(), model.Event{Type: model.EventTaskSuperseded, Project: projAlpha,
			TaskID: "x0"}); err != nil {
			t.Fatalf("budgetOnEvent = %v, want the arm owed", err)
		}
		if err := r.s.payBudgets(t.Context()); !errors.Is(err, model.ErrSupersedeCycle) {
			t.Errorf("payBudgets = %v, want %v", err, model.ErrSupersedeCycle)
		}
		r.wantAsked()
	})

	t.Run("WD-28_a_cycle_of_after_waits_is_an_error_and_asks_nothing", func(t *testing.T) {
		r := newBudgetRig(t)
		r.queuedAfter("c1", "", model.WaitPredecessor)
		r.queuedAfter("c2", "c1", model.WaitPredecessor)
		r.h.sql(`UPDATE tasks SET after_ids = '["c2"]' WHERE id = 'c1'`)
		tm := store.Timer{Project: projAlpha, TaskID: "c1", Kind: TimerStateBudget}
		if err := r.s.fireStateBudget(t.Context(), r.h.cfg.Projects[0], tm); err == nil {
			t.Error("fireStateBudget = nil, want the cycle's error")
		}
		r.wantAsked()
	})
}

// see SCENARIOS WD-28: a wait on the active PR runs only while its holder makes no progress.
func TestStateBudgetActivePR(t *testing.T) {
	t.Run("WD-28_a_wait_behind_a_gating_holder_is_silent", func(t *testing.T) {
		r := serialRig(t, model.TaskGating)
		r.queuedAfter("c1", "", model.WaitActivePR)
		if due := r.h.timers("c1")[TimerStateBudget]; !due.IsZero() {
			t.Errorf("state_budget of c1 armed at %v, want none", due)
		}
		r.at(72 * time.Hour)
		for _, id := range r.budgetAsked() {
			if id == "c1" {
				t.Error("budget question for c1, want none: h0 gates")
			}
		}
	})

	t.Run("WD-28_a_holder_paused_on_the_owner_asks_once_after_a_day_and_is_named", func(t *testing.T) {
		r := serialRig(t, model.TaskGating)
		r.queuedAfter("c1", "", model.WaitActivePR)
		r.queuedAfter("c2", "", model.WaitActivePR)
		r.queuedAfter("c3", "c1", model.WaitPredecessor)
		r.at(time.Minute)
		r.move("h0", model.TaskPaused)
		if got, want := r.h.timers("c1")[TimerStateBudget], epoch.Add(24*time.Hour+time.Minute); !got.Equal(want) {
			t.Fatalf("state_budget of c1 due = %v, want %v: a day after h0 paused", got, want)
		}
		r.at(24 * time.Hour)
		r.wantAsked()
		r.at(24*time.Hour + time.Minute)
		r.wantAsked("c1")
		r.wantNamed("Task c1", "h0", "paused")
		r.at(96 * time.Hour)
		r.wantAsked("c1")
	})

	t.Run("WD-28_the_next_waiter_is_the_head_once_the_first_is_canceled", func(t *testing.T) {
		r := serialRig(t, model.TaskNeedsOwner)
		r.queuedAfter("c1", "", model.WaitActivePR)
		r.queuedAfter("c2", "", model.WaitActivePR)
		if due := r.h.timers("c2")[TimerStateBudget]; !due.IsZero() {
			t.Errorf("state_budget of c2 armed at %v, want none: c1 is the head", due)
		}
		r.at(time.Hour)
		r.move("c1", model.TaskCanceled)
		r.at(24 * time.Hour)
		r.wantAsked("c2")
	})

	t.Run("WD-28_a_paused_holder_whose_fix_runs_is_silent_until_the_fix_fails", func(t *testing.T) {
		r := serialRig(t, model.TaskPaused)
		r.h.seedFix("h0")
		r.sync()
		r.move(fixID, model.TaskRunning)
		r.queuedAfter("c1", "", model.WaitActivePR)
		r.at(30 * time.Hour)
		r.wantAsked()
		r.move(fixID, model.TaskFailed)
		if got, want := r.h.timers("c1")[TimerStateBudget], epoch.Add(54*time.Hour); !got.Equal(want) {
			t.Fatalf("state_budget of c1 due = %v, want %v: a day after the fix failed", got, want)
		}
		r.at(54 * time.Hour)
		r.wantAsked("c1")
		r.wantNamed("h0", redTest)
	})

	t.Run("WD-28_a_queued_holder_carries_its_own_budget", func(t *testing.T) {
		r := serialRig(t, model.TaskQueued)
		r.queuedAfter("c1", "", model.WaitActivePR)
		if due := r.h.timers("c1")[TimerStateBudget]; !due.IsZero() {
			t.Errorf("state_budget of c1 armed at %v, want none", due)
		}
		r.at(48 * time.Hour)
		r.wantAsked()
	})

	t.Run("WD-28_a_holder_queued_behind_its_own_waiter_is_a_deadlock_and_asks_once", func(t *testing.T) {
		r := serialRig(t, model.TaskQueued)
		r.queuedAfter("c0", "", model.WaitActivePR)
		r.queuedAfter("c1", "", model.WaitActivePR)
		r.h.sql(`UPDATE tasks SET after_ids = '["c1"]' WHERE id = 'h0'`)
		r.waits("h0", model.WaitPredecessor)
		r.restart()
		r.at(24 * time.Hour)
		r.wantAsked("c1")
		r.wantNamed("h0", "queued behind c1")
	})

	t.Run("WD-28_a_reopened_store_keeps_the_deadline_behind_a_paused_holder", func(t *testing.T) {
		r := serialRig(t, model.TaskPaused)
		r.queuedAfter("c1", "", model.WaitActivePR)
		due := r.h.timers("c1")[TimerStateBudget]
		if want := epoch.Add(24 * time.Hour); !due.Equal(want) {
			t.Fatalf("state_budget of c1 due = %v, want %v", due, want)
		}
		r.at(10 * time.Hour)
		st, err := store.Open(t.Context(), r.h.path, r.h.clk, store.WithoutSync())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := st.Close(); err != nil {
				t.Error(err)
			}
		})
		r.h.st = st
		r.h.withOwner()
		r.restart()
		if got := r.h.timers("c1")[TimerStateBudget]; !got.Equal(due) {
			t.Fatalf("state_budget of c1 due = %v after the reopen, want %v", got, due)
		}
		r.at(24 * time.Hour)
		r.wantAsked("c1")
	})
}

// see SCENARIOS WD-28: the question names the stuck end of the chain and what it waits for.
func TestStateBudgetNamesTheStuckEnd(t *testing.T) {
	for _, c := range []struct {
		name  string
		state model.TaskState
		want  string
	}{
		{"canceled", model.TaskCanceled, "canceled"},
		{"failed", model.TaskFailed, "failed"},
		{"backlog", model.TaskBacklog, "backlog"},
	} {
		t.Run("WD-28_a_chain_behind_a_"+c.name+"_task_asks_once_and_names_it", func(t *testing.T) {
			r := newBudgetRig(t)
			r.h.addTask(ownerTask("x0"))
			r.h.sql(`UPDATE tasks SET state = '` + string(c.state) + `' WHERE id = 'x0'`)
			r.queuedAfter("c1", "x0", model.WaitPredecessor)
			r.queuedAfter("c2", "c1", model.WaitPredecessor)
			r.at(72 * time.Hour)
			r.wantAsked("c1")
			r.wantNamed("Task c1", "x0", c.want)
		})
	}
	t.Run("WD-28_an_unknown_task_is_named", func(t *testing.T) {
		r := newBudgetRig(t)
		r.queuedAfter("c1", "ghost", model.WaitPredecessor)
		r.at(24 * time.Hour)
		r.wantNamed("ghost", "unknown")
	})
}

// see SCENARIOS WD-28: whichever read of the chain fails, the pass fails and the owner is not asked.
func TestStateBudgetUnreadableChain(t *testing.T) {
	rig := func(t *testing.T) (*budgetRig, *queryFault) {
		cfg := testConfig()
		cfg.Projects[0].Budgets.State = testStateBudgets
		cfg.Projects[0].Serial = true
		h, q := queryFaulted(t, cfg)
		h.withOwner()
		r := &budgetRig{h: h}
		r.restart()
		return r, q
	}
	const maxReads = 200
	// sweep fails the n-th read of the due budget of id for every n; the pass without a fault asks for id.
	sweep := func(t *testing.T, r *budgetRig, q *queryFault, id model.TaskID) {
		t.Helper()
		r.h.clk.Advance(48 * time.Hour)
		tm := store.Timer{Project: projAlpha, TaskID: id, Kind: TimerStateBudget}
		for n := range maxReads {
			q.set("SELECT", n)
			err := r.s.fireStateBudget(t.Context(), r.h.cfg.Projects[0], tm)
			q.set("", 0)
			if err == nil {
				if n == 0 {
					t.Fatal("no read failed, want the chain read")
				}
				r.wantAsked(id)
				return
			}
			if !errors.Is(err, errStoreFault) {
				t.Fatalf("read %d: fireStateBudget = %v, want the store fault", n, err)
			}
			r.wantAsked()
		}
		t.Fatalf("fireStateBudget still fails after %d reads", maxReads)
	}

	t.Run("WD-28_a_failed_read_behind_a_paused_holder_is_an_error_and_asks_nothing", func(t *testing.T) {
		r, q := rig(t)
		r.h.seedOpenPR("h0", model.TaskPaused)
		r.h.seedFix("h0")
		r.sync()
		r.move(fixID, model.TaskRunning)
		r.move(fixID, model.TaskFailed)
		r.queuedAfter("c1", "", model.WaitActivePR)
		sweep(t, r, q, "c1")
	})

	t.Run("WD-28_a_failed_read_behind_a_deadlocked_holder_is_an_error_and_asks_nothing", func(t *testing.T) {
		r, q := rig(t)
		r.h.seedOpenPR("h0", model.TaskQueued)
		r.queuedAfter("c1", "", model.WaitActivePR)
		r.h.sql(`UPDATE tasks SET after_ids = '["c1"]' WHERE id = 'h0'`)
		sweep(t, r, q, "c1")
	})

	t.Run("WD-28_a_failed_read_behind_a_superseded_task_is_an_error_and_asks_nothing", func(t *testing.T) {
		r, q := rig(t)
		r.h.addTask(ownerTask("x0"))
		r.h.addTask(ownerTask("x1"))
		r.h.sql(`UPDATE tasks SET state = 'failed', superseded_by = 'x1' WHERE id = 'x0'`)
		r.h.sql(`UPDATE tasks SET state = 'failed' WHERE id = 'x1'`)
		r.queuedAfter("c1", "x0", model.WaitPredecessor)
		sweep(t, r, q, "c1")
	})

	t.Run("WD-28_unreadable_waiters_are_armed_by_the_next_pass", func(t *testing.T) {
		r, q := rig(t)
		r.h.seedOpenPR("h0", model.TaskRunning)
		r.queuedAfter("c1", "", model.WaitActivePR)
		r.h.sql(`UPDATE tasks SET state = 'paused' WHERE id = 'h0'`)
		ev := model.Event{Type: model.EventTaskState, Project: projAlpha, TaskID: "h0"}
		want := epoch.Add(24 * time.Hour)
		for n := range maxReads {
			r.h.sql(`DELETE FROM timers`)
			r.s.budgets = budgetPass{started: true}
			q.set("SELECT", n)
			err := r.s.budgetOnEvent(t.Context(), ev)
			q.set("", 0)
			if err != nil {
				t.Fatalf("read %d: budgetOnEvent = %v, want the arm owed", n, err)
			}
			clean := r.s.budgets.started && len(r.s.budgets.owed) == 0
			if err := r.s.payBudgets(t.Context()); err != nil {
				t.Fatalf("read %d: payBudgets = %v", n, err)
			}
			if got := r.h.timers("c1")[TimerStateBudget]; !got.Equal(want) {
				t.Fatalf("read %d: state_budget of c1 due = %v, want %v", n, got, want)
			}
			if clean {
				if n == 0 {
					t.Fatal("no read failed, want an owed arm")
				}
				return
			}
		}
		t.Fatalf("the arm is still owed after %d reads", maxReads)
	})
}
