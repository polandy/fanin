package sched

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

// queuedAfter adds a queued task id after pred whose recorded wait is kind.
func (r *budgetRig) queuedAfter(id, pred model.TaskID, kind model.WaitKind) {
	r.h.t.Helper()
	t := ownerTask(id)
	if pred != "" {
		t.After = []model.TaskID{pred}
	}
	r.h.addTask(t)
	r.sync()
	r.waits(id, kind)
}

// waits records kind as the queue wait of id.
func (r *budgetRig) waits(id model.TaskID, kind model.WaitKind) {
	r.h.t.Helper()
	r.do(func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.RecordQueueWait(ctx, projAlpha, id, kind, "waits")
		return err
	})
}

// budgetAsked lists the task of every open budget question.
func (r *budgetRig) budgetAsked() []model.TaskID {
	var out []model.TaskID
	for _, q := range r.questions() {
		out = append(out, model.TaskID(q.TaskID))
	}
	return out
}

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

// wantSilent checks that id has no open budget question; a holder may have its own.
func (r *budgetRig) wantSilent(id model.TaskID) {
	r.h.t.Helper()
	if got := r.budgetAsked(); slices.Contains(got, id) {
		r.h.t.Errorf("budget questions for %v, want none for %s", got, id)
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

// see SCENARIOS WD-28: a wait behind a live predecessor is planned; only the chain head carries a budget.
func TestStateBudgetChain(t *testing.T) {
	parallel(t)
	t.Run("WD-28_a_chain_of_3_behind_a_running_task_past_the_budget_asks_nothing", func(t *testing.T) {
		r := newBudgetRig(t)
		r.h.addTask(ownerTask("r0"))
		r.sync()
		r.do(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskState(ctx, "r0", model.TaskRunning, "test")
		})
		r.queuedAfter("c1", "r0", model.WaitPredecessor)
		r.queuedAfter("c2", "c1", model.WaitPredecessor)
		r.queuedAfter("c3", "c2", model.WaitPredecessor)
		for _, id := range []model.TaskID{"c1", "c2", "c3"} {
			if due := r.h.timers(id)[TimerStateBudget]; !due.IsZero() {
				t.Errorf("state_budget of %s armed at %v, want none: it waits as planned", id, due)
			}
		}
		r.at(72 * time.Hour)
		if got := r.budgetAsked(); len(got) != 0 {
			t.Errorf("budget questions for %v, want none", got)
		}
	})

	t.Run("WD-28_a_chain_whose_head_is_stuck_asks_once_for_the_head", func(t *testing.T) {
		r := newBudgetRig(t)
		r.queuedAfter("h0", "", model.WaitParkedCeiling)
		r.queuedAfter("c1", "h0", model.WaitPredecessor)
		r.queuedAfter("c2", "c1", model.WaitPredecessor)
		r.at(24 * time.Hour)
		if got := r.budgetAsked(); len(got) != 1 || got[0] != "h0" {
			t.Fatalf("budget questions for %v, want one for h0", got)
		}
		r.at(96 * time.Hour)
		if got := r.budgetAsked(); len(got) != 1 {
			t.Errorf("budget questions for %v after more waiting, want still one", got)
		}
	})

	t.Run("WD-28_a_predecessor_that_is_canceled_leaves_the_first_waiter_as_the_head", func(t *testing.T) {
		r := newBudgetRig(t)
		r.h.addTask(ownerTask("x0"))
		r.sync()
		r.do(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskState(ctx, "x0", model.TaskCanceled, "test")
		})
		r.queuedAfter("c1", "x0", model.WaitPredecessor)
		r.queuedAfter("c2", "c1", model.WaitPredecessor)
		r.at(24 * time.Hour)
		if got := r.budgetAsked(); len(got) != 1 || got[0] != "c1" {
			t.Errorf("budget questions for %v, want one for c1", got)
		}
	})

	t.Run("WD-28_a_predecessor_canceled_later_arms_the_waiter_from_the_cancel", func(t *testing.T) {
		r := newBudgetRig(t)
		r.h.addTask(ownerTask("r0"))
		r.sync()
		r.do(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskState(ctx, "r0", model.TaskRunning, "test")
		})
		r.queuedAfter("c1", "r0", model.WaitPredecessor)
		r.at(10 * time.Hour)
		r.do(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskState(ctx, "r0", model.TaskCanceled, "test")
		})
		if got, want := r.h.timers("c1")[TimerStateBudget], epoch.Add(34*time.Hour); !got.Equal(want) {
			t.Fatalf("state_budget of c1 due = %v, want %v: a day after its predecessor was canceled", got, want)
		}
		r.at(34 * time.Hour)
		if got := r.budgetAsked(); len(got) != 1 || got[0] != "c1" {
			t.Errorf("budget questions for %v, want one for c1", got)
		}
	})

	t.Run("WD-28_an_unknown_predecessor_is_no_live_one", func(t *testing.T) {
		r := newBudgetRig(t)
		r.queuedAfter("c1", "ghost", model.WaitPredecessor)
		r.at(24 * time.Hour)
		if got := r.budgetAsked(); len(got) != 1 || got[0] != "c1" {
			t.Errorf("budget questions for %v, want one for c1", got)
		}
	})

	t.Run("WD-28_an_acknowledged_question_is_not_asked_again_when_the_wait_kind_changes", func(t *testing.T) {
		r := newBudgetRig(t)
		r.queuedAfter(budgetTask, "", model.WaitActivePR)
		r.at(24 * time.Hour)
		if n := len(r.questions()); n != 1 {
			t.Fatalf("budget questions = %d, want 1", n)
		}
		svc, ok := r.h.questions.(*owner.Service)
		if !ok {
			t.Fatalf("owner channel %T, want *owner.Service", r.h.questions)
		}
		if _, err := svc.Answer(t.Context(), budgetTask, "2", owner.Ref{}); err != nil {
			t.Fatal(err)
		}
		r.sync()
		r.at(30 * time.Hour)
		r.waits(budgetTask, model.WaitParkedCeiling)
		r.at(40 * time.Hour)
		r.waits(budgetTask, model.WaitActivePR)
		r.at(200 * time.Hour)
		if n, q := len(r.exceeded()), len(r.questions()); n != 1 || q != 0 {
			t.Errorf("after new wait kinds: %d budget_exceeded, %d open questions; want 1 and 0", n, q)
		}
	})

	t.Run("WD-28_a_release_starts_a_new_queued_stay_that_may_ask_again", func(t *testing.T) {
		r := newBudgetRig(t)
		r.queuedAfter(budgetTask, "", model.WaitActivePR)
		r.at(24 * time.Hour)
		r.event(model.EventTaskReleased, "released", nil)
		r.at(48 * time.Hour)
		if n := len(r.exceeded()); n != 2 {
			t.Errorf("budget_exceeded = %d, want 2: the release is progress", n)
		}
	})
}

// see SCENARIOS WD-38: the queued_blocked budget runs only when nothing the waiter waits on moves.
func TestStateBudgetWaitChain(t *testing.T) {
	parallel(t)
	t.Run("WD-38_a_running_blocker_keeps_the_waiter_silent_past_24h", func(t *testing.T) {
		r := newBudgetRig(t)
		r.h.addTask(ownerTask(budgetTask))
		r.sync()
		r.state(model.TaskRunning)
		r.runTo(model.RunWorking, model.RunReported)
		if r.due().IsZero() {
			t.Fatal("no state_budget of the blocker, want its own budget armed")
		}
		r.queuedAfter("c1", budgetTask, model.WaitPredecessor)
		r.at(72 * time.Hour)
		if due := r.h.timers("c1")[TimerStateBudget]; !due.IsZero() {
			t.Errorf("state_budget of c1 armed at %v, want none", due)
		}
		if got := r.budgetAsked(); slices.Contains(got, "c1") {
			t.Errorf("budget questions for %v, want none for c1", got)
		}
	})

	t.Run("WD-38_a_failed_predecessor_superseded_by_a_running_task_is_silent", func(t *testing.T) {
		r := newBudgetRig(t)
		r.h.addTask(ownerTask("x0"))
		r.sync()
		r.move("x0", model.TaskRunning)
		r.move("x0", model.TaskFailed)
		r.supersede("x0", "x1")
		r.move("x1", model.TaskRunning)
		r.queuedAfter("c1", "x0", model.WaitPredecessor)
		r.at(72 * time.Hour)
		r.wantAsked()
	})

	t.Run("WD-38_superseding_it_later_re_arms_the_waiter", func(t *testing.T) {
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
		r.at(72 * time.Hour)
		r.wantAsked()
	})

	t.Run("WD-38_a_chain_where_nothing_moves_asks_exactly_once_and_names_the_stuck_end", func(t *testing.T) {
		r := newBudgetRig(t)
		r.h.addTask(ownerTask("x0"))
		r.sync()
		r.move("x0", model.TaskRunning)
		r.move("x0", model.TaskFailed)
		r.queuedAfter("c1", "x0", model.WaitPredecessor)
		r.queuedAfter("c2", "c1", model.WaitPredecessor)
		r.at(96 * time.Hour)
		r.wantAsked("c1")
		r.wantNamed("Task c1", "It waits on x0, which is failed.")
	})

	t.Run("WD-38_an_unknown_predecessor_is_named_as_unknown", func(t *testing.T) {
		r := newBudgetRig(t)
		r.queuedAfter("c1", "ghost", model.WaitPredecessor)
		r.at(24 * time.Hour)
		r.wantNamed("It waits on ghost, which is unknown.")
	})

	t.Run("WD-38_an_active_pr_wait_behind_a_gating_holder_is_silent", func(t *testing.T) {
		r := serialRig(t, model.TaskGating)
		r.queuedAfter("c1", "", model.WaitActivePR)
		r.at(72 * time.Hour)
		if due := r.h.timers("c1")[TimerStateBudget]; !due.IsZero() {
			t.Errorf("state_budget of c1 armed at %v, want none", due)
		}
		if got := r.budgetAsked(); slices.Contains(got, "c1") {
			t.Errorf("budget questions for %v, want none for c1", got)
		}
	})

	t.Run("WD-38_behind_a_paused_holder_the_question_names_it", func(t *testing.T) {
		r := serialRig(t, model.TaskGating)
		r.queuedAfter("c1", "", model.WaitActivePR)
		r.at(time.Minute)
		r.move("h0", model.TaskPaused)
		if got, want := r.h.timers("c1")[TimerStateBudget], epoch.Add(24*time.Hour+time.Minute); !got.Equal(want) {
			t.Fatalf("state_budget of c1 due = %v, want %v: a day after h0 paused", got, want)
		}
		r.at(24*time.Hour + time.Minute)
		r.wantAsked("c1")
		r.wantNamed("It waits on h0, which is paused.")
	})

	t.Run("WD-38_behind_one_live_and_one_paused_holder_is_silent", func(t *testing.T) {
		r := serialRig(t, model.TaskPaused)
		r.h.seedOpenPRAt("h1", model.TaskGating, 2)
		r.sync()
		r.queuedAfter("c1", "", model.WaitActivePR)
		r.at(72 * time.Hour)
		if due := r.h.timers("c1")[TimerStateBudget]; !due.IsZero() {
			t.Errorf("state_budget of c1 armed at %v, want none", due)
		}
		if got := r.budgetAsked(); slices.Contains(got, "c1") {
			t.Errorf("budget questions for %v, want none for c1", got)
		}
	})

	t.Run("WD-38_without_a_holder_the_clock_runs", func(t *testing.T) {
		r := newBudgetRig(t)
		r.queuedAfter("c1", "", model.WaitActivePR)
		r.at(24 * time.Hour)
		r.wantAsked("c1")
		if q := r.questions()[0].Question; strings.Contains(q, "It waits on") {
			t.Errorf("question %q names a task, want none", q)
		}
	})

	t.Run("WD-38_a_parked_ceiling_wait_still_asks", func(t *testing.T) {
		r := newBudgetRig(t)
		r.h.addTask(ownerTask("r0"))
		r.sync()
		r.move("r0", model.TaskRunning)
		r.queuedAfter("c1", "r0", model.WaitParkedCeiling)
		r.at(24 * time.Hour)
		r.wantAsked("c1")
	})

	t.Run("WD-38_a_reopened_store_keeps_the_deadline", func(t *testing.T) {
		r := serialRig(t, model.TaskPaused)
		r.queuedAfter("c1", "", model.WaitActivePR)
		due := r.h.timers("c1")[TimerStateBudget]
		if want := epoch.Add(24 * time.Hour); !due.Equal(want) {
			t.Fatalf("state_budget of c1 due = %v, want %v", due, want)
		}
		r.at(10 * time.Hour)
		r.h.st = storetest.OpenFile(t, r.h.path, r.h.clk, nil, store.WithoutSync())
		r.h.withOwner()
		r.restart()
		if got := r.h.timers("c1")[TimerStateBudget]; !got.Equal(due) {
			t.Fatalf("state_budget of c1 due = %v after the reopen, want %v", got, due)
		}
		r.at(24 * time.Hour)
		r.wantAsked("c1")
	})

	t.Run("WD-38_a_cyclic_chain_is_an_error_and_asks_nothing", func(t *testing.T) {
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
		tm := store.Timer{Project: projAlpha, TaskID: "c1", Kind: TimerStateBudget}
		if err := r.s.fireStateBudget(t.Context(), r.h.cfg.Projects[0], tm); !errors.Is(err, model.ErrSupersedeCycle) {
			t.Errorf("fireStateBudget = %v, want %v", err, model.ErrSupersedeCycle)
		}
		if err := r.s.budgetOnEvent(t.Context(), model.Event{Type: model.EventTaskState, Project: projAlpha,
			TaskID: "c1"}); err != nil {
			t.Fatalf("budgetOnEvent = %v, want the arm owed", err)
		}
		if !r.s.budgets.owed["c1"] {
			t.Errorf("owed budgets = %v, want c1", r.s.budgets.owed)
		}
		r.wantAsked()
	})
}

// besideRig is a budgetRig of a serial project that admits holders side by side as set configures it, with waiter c1
// recorded as waiting on the active PR once seed has set up the holders.
func besideRig(t *testing.T, set func(*config.Project), seed func(h *harness)) *budgetRig {
	t.Helper()
	r := newBudgetRig(t)
	p := &r.h.cfg.Projects[0]
	p.Serial, p.MaxParallel = true, 5
	set(p)
	r.restart()
	r.h.addTask(ownerTask("c1"))
	seed(r.h)
	r.sync()
	r.waits("c1", model.WaitActivePR)
	return r
}

// see SCENARIOS WD-38: only the holders that block this waiter decide its wait.
func TestStateBudgetBlockingHolder(t *testing.T) {
	parallel(t)
	lanes := func(p *config.Project) {
		p.SerialParallel, p.MaxParkedPRs = config.SerialParallelLanes, 0
		p.Lanes = []config.Lane{{Name: "core"}, {Name: "web", Paths: []string{"web/**"}}}
	}
	disjoint := func(p *config.Project) { p.SerialParallel = config.SerialParallelDisjoint }

	t.Run("WD-38_a_live_PR_of_another_lane_does_not_silence_a_stuck_lane", func(t *testing.T) {
		r := besideRig(t, lanes, func(h *harness) {
			h.seedOpenPR("a0", model.TaskRunning)
			h.sql(`UPDATE tasks SET lane = 'web' WHERE id = 'a0'`)
			h.seedOpenPRAt("h0", model.TaskPaused, 2)
		})
		r.at(24 * time.Hour)
		r.wantAsked("c1")
		r.wantNamed("It waits on h0, which is paused.")
	})

	t.Run("WD-38_a_stuck_PR_of_another_lane_is_not_named", func(t *testing.T) {
		r := besideRig(t, lanes, func(h *harness) {
			h.seedOpenPR("a0", model.TaskPaused)
			h.sql(`UPDATE tasks SET lane = 'web' WHERE id = 'a0'`)
			h.seedOpenPRAt("h0", model.TaskRunning, 2)
		})
		r.at(72 * time.Hour)
		r.wantAsked()
	})

	overlapping := func(stuck, moving model.TaskState) func(h *harness) {
		return func(h *harness) {
			h.seedOpenPR("a0", moving)
			h.sql(`UPDATE tasks SET allowed_paths = '["b/**"]' WHERE id = 'a0'`)
			h.seedOpenPRAt("h0", stuck, 2)
			h.sql(`UPDATE tasks SET allowed_paths = '["a/**"]' WHERE id = 'h0'`)
			h.sql(`UPDATE tasks SET allowed_paths = '["a/x.go"]' WHERE id = 'c1'`)
		}
	}
	t.Run("WD-38_a_live_PR_beside_the_paths_does_not_silence_a_stuck_overlap", func(t *testing.T) {
		r := besideRig(t, disjoint, overlapping(model.TaskPaused, model.TaskRunning))
		r.at(24 * time.Hour)
		r.wantAsked("c1")
		r.wantNamed("It waits on h0, which is paused.")
	})

	t.Run("WD-38_a_stuck_PR_beside_the_paths_is_not_named", func(t *testing.T) {
		r := besideRig(t, disjoint, overlapping(model.TaskRunning, model.TaskPaused))
		r.at(72 * time.Hour)
		r.wantAsked()
	})
}

// see SCENARIOS WD-38: the clock of an unblocked waiter counts from when its blocker left, not from its queueing.
func TestStateBudgetBlockerLeaves(t *testing.T) {
	parallel(t)
	// leaves moves the blocker after 30h, checks nothing is asked and the next stall is asked a day later.
	leaves := func(t *testing.T, r *budgetRig, blocker model.TaskID, to model.TaskState) {
		t.Helper()
		r.at(30 * time.Hour)
		r.move(blocker, to)
		r.sync()
		r.at(30 * time.Hour)
		r.wantSilent("c1")
		if got, want := r.h.timers("c1")[TimerStateBudget], epoch.Add(54*time.Hour); !got.Equal(want) {
			t.Fatalf("state_budget of c1 due = %v, want %v: a day after %s left", got, want, blocker)
		}
		r.restart()
		r.at(54 * time.Hour)
		if got := r.budgetAsked(); !slices.Contains(got, "c1") {
			t.Errorf("budget questions for %v, want one for c1", got)
		}
	}

	for _, to := range []model.TaskState{model.TaskPostMerge, model.TaskDone} {
		t.Run("WD-38_the_only_holder_moving_to_"+string(to)+"_asks_nothing_at_once", func(t *testing.T) {
			holder := model.TaskRunning
			if to == model.TaskPostMerge {
				holder = model.TaskGating // only a gating task may move to post_merge
			}
			r := serialRig(t, holder)
			r.queuedAfter("c1", "", model.WaitActivePR)
			leaves(t, r, "h0", to)
		})
	}

	t.Run("WD-38_the_last_after_task_finishing_asks_nothing_at_once", func(t *testing.T) {
		r := newBudgetRig(t)
		r.h.addTask(ownerTask("r0"))
		r.sync()
		r.move("r0", model.TaskRunning)
		r.queuedAfter("c1", "r0", model.WaitPredecessor)
		leaves(t, r, "r0", model.TaskDone)
	})
}

// see SCENARIOS WD-38: a waiter nothing blocks any more counts from when a holder left or parked, in every mode.
func TestStateBudgetNothingBlocks(t *testing.T) {
	parallel(t)
	// freed makes change after 30h, checks c1 is not asked then and is asked a day later.
	freed := func(t *testing.T, r *budgetRig, change func()) {
		t.Helper()
		r.at(30 * time.Hour)
		change()
		r.sync()
		r.at(30 * time.Hour)
		r.wantSilent("c1")
		if got, want := r.h.timers("c1")[TimerStateBudget], epoch.Add(54*time.Hour); !got.Equal(want) {
			t.Fatalf("state_budget of c1 due = %v, want %v: a day after the holder stopped blocking", got, want)
		}
		r.at(54 * time.Hour)
		if got := r.budgetAsked(); !slices.Contains(got, "c1") {
			t.Errorf("budget questions for %v, want one for c1", got)
		}
	}
	two := func(h *harness) {
		h.seedOpenPR("h0", model.TaskRunning)
		h.sql(`UPDATE tasks SET allowed_paths = '["a/**"]' WHERE id = 'h0'`)
		h.seedOpenPRAt("a0", model.TaskRunning, 2)
		h.sql(`UPDATE tasks SET allowed_paths = '["b/**"]' WHERE id = 'a0'`)
		h.sql(`UPDATE tasks SET allowed_paths = '["c/x.go"]' WHERE id = 'c1'`)
	}
	for mode, set := range map[string]func(*config.Project){
		"optimistic": func(p *config.Project) {
			p.SerialParallel, p.MaxParallel = config.SerialParallelOptimistic, 2
		},
		"full_disjoint_slots": func(p *config.Project) {
			p.SerialParallel, p.MaxParallel = config.SerialParallelDisjoint, 2
		},
		"an_active_limit_of_2": func(p *config.Project) { p.Serial, p.MaxActivePRs = false, 2 },
	} {
		t.Run("WD-38_one_of_two_holders_done_under_"+mode+"_asks_nothing_at_once", func(t *testing.T) {
			r := besideRig(t, set, two)
			freed(t, r, func() { r.move("h0", model.TaskDone) })
		})
	}

	// one is a rig of a non-serial project with max_active_prs 1 and the waiter c1 behind h0 in state.
	one := func(t *testing.T, state model.TaskState) *budgetRig {
		r := newBudgetRig(t)
		r.h.seedOpenPR("h0", state)
		r.queuedAfter("c1", "", model.WaitActivePR)
		return r
	}
	for _, to := range []model.TaskState{model.TaskNeedsOwner, model.TaskPaused} {
		t.Run("WD-38_a_holder_parking_as_"+string(to)+"_asks_nothing_at_once", func(t *testing.T) {
			r := one(t, model.TaskRunning)
			freed(t, r, func() { r.move("h0", to) })
		})
	}
	for name, moves := range map[string][]model.TaskState{
		"to_paused":              {model.TaskPaused},
		"to_needs_owner":         {model.TaskNeedsOwner},
		"to_queued":              {model.TaskQueued},
		"to_queued_then_backlog": {model.TaskQueued, model.TaskBacklog},
		"to_paused_then_queued":  {model.TaskPaused, model.TaskQueued},
	} {
		t.Run("WD-38_a_serial_holder_without_a_PR_going_"+name+"_asks_nothing_at_once", func(t *testing.T) {
			r := newBudgetRig(t)
			r.h.cfg.Projects[0].Serial = true
			r.restart()
			r.h.addTask(ownerTask("h0"))
			r.do(func(ctx context.Context, tx *store.Tx) error {
				return tx.CreateRun(ctx, model.Run{ID: RunID("h0", 1), TaskID: "h0", Number: 1, Branch: heldBranch,
					Token: "t", Worker: model.Worker{Agent: AgentName("h0", 1)}})
			})
			r.move("h0", model.TaskRunning)
			r.queuedAfter("c1", "", model.WaitActivePR)
			if got := r.h.timers("c1")[TimerStateBudget]; !got.IsZero() {
				t.Fatalf("state_budget of c1 due = %v behind the running h0, want none", got)
			}
			freed(t, r, func() {
				r.h.sql(`UPDATE runs SET state = 'succeeded' WHERE task_id = 'h0'`)
				for _, to := range moves {
					r.move("h0", to)
				}
			})
		})
	}
	t.Run("WD-38_a_task_that_never_ran_entering_queued_keeps_the_deadline", func(t *testing.T) {
		r := newBudgetRig(t)
		r.queuedAfter("c1", "", model.WaitActivePR)
		due := func() {
			t.Helper()
			if got, want := r.h.timers("c1")[TimerStateBudget], epoch.Add(24*time.Hour); !got.Equal(want) {
				t.Fatalf("state_budget of c1 due = %v, want %v", got, want)
			}
		}
		due()
		r.at(10 * time.Hour)
		r.h.addTask(ownerTask("n0"))
		r.move("n0", model.TaskBacklog)
		r.move("n0", model.TaskQueued)
		r.sync()
		due()
		r.at(24 * time.Hour)
		if got := r.budgetAsked(); !slices.Contains(got, "c1") {
			t.Errorf("budget questions for %v, want one for c1", got)
		}
	})
	t.Run("WD-38_a_holder_parking_on_its_reserved_numbers_asks_nothing_at_once", func(t *testing.T) {
		r := newBudgetRig(t)
		r.h.cfg.Projects[0].ReserveNumbers = true
		r.restart()
		r.h.addTask(ownerTask("a0"))
		r.h.seedOpenPR("h0", model.TaskRunning)
		r.do(func(ctx context.Context, tx *store.Tx) error {
			for _, id := range []model.TaskID{"a0", "h0"} {
				if _, err := tx.ReserveNumber(ctx, projAlpha, migSeries, id, 104); err != nil {
					return err
				}
			}
			return nil
		})
		r.move("a0", model.TaskRunning)
		r.queuedAfter("c1", "", model.WaitActivePR)
		freed(t, r, func() {
			r.h.sql(`UPDATE tasks SET after_ids = '["a0"]' WHERE id = 'h0'`)
			r.move("h0", model.TaskQueued)
		})
	})
	t.Run("WD-38_a_merge_hold_parking_the_holder_asks_nothing_at_once", func(t *testing.T) {
		r := one(t, model.TaskGating)
		freed(t, r, func() {
			r.do(func(ctx context.Context, tx *store.Tx) error {
				_, err := tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldMerge, Reason: "the merge waits"})
				return err
			})
		})
	})
}

// see SCENARIOS WD-38: what changes a wait without a state change of the holder arms the waiter too.
func TestStateBudgetWaiterRearm(t *testing.T) {
	parallel(t)
	t.Run("WD-38_a_merge_hold_on_a_gating_holder_arms_the_waiter", func(t *testing.T) {
		r := serialRig(t, model.TaskGating)
		r.queuedAfter("c1", "", model.WaitActivePR)
		r.at(time.Hour)
		r.do(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldMerge, Reason: "the merge waits"})
			return err
		})
		if r.h.timers("c1")[TimerStateBudget].IsZero() {
			t.Error("no state_budget of c1 behind the held h0, want one armed")
		}
	})

	t.Run("WD-38_a_cycle_fails_the_start_pass_and_still_arms_the_other_tasks", func(t *testing.T) {
		r := newBudgetRig(t)
		r.h.addTask(ownerTask("x0"))
		r.h.addTask(ownerTask("x1"))
		r.sync()
		r.queuedAfter("c1", "x0", model.WaitPredecessor)
		r.queuedAfter("c2", "", model.WaitParkedCeiling)
		r.h.sql(`UPDATE tasks SET state = 'failed', superseded_by = 'x1' WHERE id = 'x0'`)
		r.h.sql(`UPDATE tasks SET state = 'failed', superseded_by = 'x0' WHERE id = 'x1'`)
		r.h.sql(`DELETE FROM timers`)
		r.s.budgets = budgetPass{}
		if err := r.s.payBudgets(t.Context()); !errors.Is(err, model.ErrSupersedeCycle) {
			t.Errorf("payBudgets = %v, want %v", err, model.ErrSupersedeCycle)
		}
		if r.h.timers("c2")[TimerStateBudget].IsZero() {
			t.Error("no state_budget of c2 beside the cyclic c1, want one armed")
		}
		if err := r.s.payBudgets(t.Context()); !errors.Is(err, model.ErrSupersedeCycle) || !r.s.budgets.owed["c1"] {
			t.Errorf("payBudgets = %v, owed %v; want the cycle again and c1 owed", err, r.s.budgets.owed)
		}
	})

	t.Run("WD-38_a_failing_after_task_arms_a_waiter_of_another_project", func(t *testing.T) {
		r := newBudgetRig(t)
		other := &r.h.cfg.Projects[1]
		other.Loop, other.Budgets.State = config.LoopFanin, testStateBudgets
		r.restart()
		r.h.addTask(ownerTask("r0"))
		r.sync()
		r.move("r0", model.TaskRunning)
		waiter := ownerTask("c1")
		waiter.Project, waiter.After = other.Name, []model.TaskID{"r0"}
		r.h.addTask(waiter)
		r.sync()
		r.do(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.RecordQueueWait(ctx, other.Name, "c1", model.WaitPredecessor, "waits")
			return err
		})
		r.at(time.Hour)
		r.move("r0", model.TaskFailed)
		if got, want := r.h.timers("c1")[TimerStateBudget], epoch.Add(25*time.Hour); !got.Equal(want) {
			t.Errorf("state_budget of c1 due = %v, want %v", got, want)
		}
	})
}

// see SCENARIOS WD-38: whichever read of the chain fails, the pass fails and the owner is not asked.
func TestStateBudgetUnreadableChain(t *testing.T) {
	parallel(t)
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

	t.Run("WD-38_a_failed_read_behind_a_paused_holder_is_an_error_and_asks_nothing", func(t *testing.T) {
		r, q := rig(t)
		r.h.seedOpenPR("h0", model.TaskPaused)
		r.sync()
		r.queuedAfter("c1", "", model.WaitActivePR)
		sweep(t, r, q, "c1")
	})

	t.Run("WD-38_a_failed_read_behind_a_superseded_task_is_an_error_and_asks_nothing", func(t *testing.T) {
		r, q := rig(t)
		r.h.addTask(ownerTask("x0"))
		r.h.addTask(ownerTask("x1"))
		r.h.sql(`UPDATE tasks SET state = 'failed', superseded_by = 'x1' WHERE id = 'x0'`)
		r.h.sql(`UPDATE tasks SET state = 'failed' WHERE id = 'x1'`)
		r.queuedAfter("c1", "x0", model.WaitPredecessor)
		sweep(t, r, q, "c1")
	})

	t.Run("WD-38_unreadable_waiters_are_armed_by_the_next_pass", func(t *testing.T) {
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
