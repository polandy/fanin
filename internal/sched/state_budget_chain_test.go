package sched

import (
	"context"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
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

// see SCENARIOS WD-28: a wait behind a live predecessor is planned; only the chain head carries a budget.
func TestStateBudgetChain(t *testing.T) {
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
