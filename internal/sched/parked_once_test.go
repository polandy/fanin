package sched

import (
	"context"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const (
	openQuestionID = "open"
	parkedRun      = model.RunID("f1-1")
)

// parkedRig is a budgetRig, so no loop runs, with paused fix-lane task fixID.
func parkedRig(t *testing.T, fix model.Task) *budgetRig {
	t.Helper()
	r := newBudgetRig(t)
	fix.FixLane, fix.Priority = true, model.PriorityHigh
	r.h.addTask(fix)
	r.h.sql(`UPDATE tasks SET state = 'paused' WHERE id = 'f1'`)
	return r
}

func (r *budgetRig) askPark() {
	r.h.t.Helper()
	if err := r.s.askFixPark(r.h.t.Context(), r.h.cfg.Projects[0], r.h.task(fixID)); err != nil {
		r.h.t.Fatalf("askFixPark = %v", err)
	}
}

// see SCENARIOS CH-106
func TestParkedTaskAsksOnce(t *testing.T) {
	parallel(t)
	for _, kind := range model.AllQuestionKinds {
		t.Run("CH-106_an_open_"+string(kind)+"_question_holds_the_parked_one_back", func(t *testing.T) {
			r := parkedRig(t, ownerTask(fixID))
			h := r.h
			h.tx(func(ctx context.Context, tx *store.Tx) error {
				q := model.OwnerQuestion{ID: openQuestionID, TaskID: fixID, Kind: kind, Cause: model.StopOther, Question: "?",
					Options: []model.Option{{Label: "ok"}, {Label: "no"}}}
				if kind == model.QuestionScope {
					q.WidenPaths = []string{"docs/dev/spec/owner.md"}
					q.Options = []model.Option{{Label: model.ScopeWiden}, {Label: model.ScopeLeave}}
				}
				_, err := tx.AskQuestion(ctx, q)
				return err
			})
			r.askPark()
			if qs := h.openQuestions(); len(qs) != 1 || qs[0].ID != openQuestionID {
				t.Fatalf("open questions = %+v, want only the %s one", qs, kind)
			}
			h.tx(func(ctx context.Context, tx *store.Tx) error {
				return tx.AnswerQuestion(ctx, openQuestionID, "ok", model.AnsweredByOwner)
			})
			r.askPark()
			want := 1
			if kind == model.QuestionParked {
				want = 0 // the same pause was already asked about
			}
			if n := len(h.parkedQuestions()); n != want {
				t.Errorf("parked questions after the answer = %d, want %d", n, want)
			}
		})
	}
}

// see SCENARIOS CH-106
func TestParkedQuestionNamesTheWait(t *testing.T) {
	parallel(t)
	ask := func(t *testing.T, r *budgetRig) string {
		t.Helper()
		r.askPark()
		qs := r.h.parkedQuestions()
		if len(qs) != 1 {
			t.Fatalf("parked questions = %d, want 1", len(qs))
		}
		return qs[0].Question
	}
	want := func(t *testing.T, text, part string) {
		t.Helper()
		if !strings.Contains(text, part) {
			t.Errorf("question = %q, want it to contain %q", text, part)
		}
	}
	pred := ownerTask("a2")
	pred.Title = "the predecessor"

	t.Run("CH-106_a_predecessor_by_id_and_title", func(t *testing.T) {
		fix := ownerTask(fixID)
		fix.After = []model.TaskID{"a2"}
		r := newBudgetRig(t)
		h := r.h
		fix.FixLane = true
		h.addTask(pred)
		h.addTask(fix)
		h.sql(`UPDATE tasks SET state = 'paused' WHERE id = 'f1'`)
		want(t, ask(t, r), "It waits for predecessor a2 (the predecessor).")
	})

	t.Run("CH-106_a_ci_hold_by_id_and_reason", func(t *testing.T) {
		r := parkedRig(t, ownerTask(fixID))
		h := r.h
		h.addTask(pred)
		h.sql(`UPDATE tasks SET state = 'failed' WHERE id = 'a2'`)
		var id string
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			hold, err := tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldCI, Reason: mainRed, FixTask: "a2"})
			if err != nil {
				return err
			}
			id = hold
			return tx.AddSuspectWait(ctx, projAlpha, model.HoldCheckKey+"ci", fixID)
		})
		want(t, ask(t, r), "It waits for ci hold "+id+" ("+mainRed+").")
	})

	t.Run("CH-106_a_suspect_test_fix_by_id_and_title", func(t *testing.T) {
		r := parkedRig(t, ownerTask(fixID))
		h := r.h
		h.addTask(pred)
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			if err := tx.AddSuspectTest(ctx, model.SuspectTest{Project: projAlpha, Test: redTest, TaskID: fixID,
				FixTask: "a2"}); err != nil {
				return err
			}
			return tx.AddSuspectWait(ctx, projAlpha, redTest, fixID)
		})
		want(t, ask(t, r), "It waits for predecessor a2 (the predecessor).")
	})

	t.Run("CH-106_its_PR_by_number_and_title", func(t *testing.T) {
		fix := ownerTask(fixID)
		fix.Title = "mend the test"
		r := parkedRig(t, fix)
		h := r.h
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			if err := tx.CreateRun(ctx, model.Run{ID: parkedRun, TaskID: fixID, Number: 1, Branch: heldBranch, Token: "t"}); err != nil {
				return err
			}
			return tx.SetRunResult(ctx, parkedRun, model.Result{Kind: model.ResultDonePR, PR: 12, Branch: heldBranch})
		})
		want(t, ask(t, r), "It waits on you for PR #12 of f1 (mend the test).")
	})

	t.Run("CH-106_nothing_else_waits_on_the_owner", func(t *testing.T) {
		r := parkedRig(t, ownerTask(fixID))
		want(t, ask(t, r), "It waits for you to unpark it.")
	})
}

// see SCENARIOS CH-106: a wait that cannot be read is an error, never a question without it.
func TestParkedWaitUnreadable(t *testing.T) {
	parallel(t)
	for _, table := range []string{"suspect_waits", "holds", "tasks"} {
		t.Run("CH-106_unreadable_"+table+"_is_an_error", func(t *testing.T) {
			r := parkedRig(t, ownerTask(fixID))
			r.h.addTask(ownerTask("a2"))
			r.h.tx(func(ctx context.Context, tx *store.Tx) error {
				return tx.AddSuspectWait(ctx, projAlpha, model.HoldCheckKey+"ci", fixID)
			})
			fix := r.h.task(fixID)
			fix.After = []model.TaskID{"a2"}
			p := r.h.cfg.Projects[0]
			restore := r.h.renamed(table)
			defer restore()
			if _, err := r.s.parkedWait(t.Context(), p, fix); err == nil {
				t.Errorf("parkedWait with %s unreadable = nil error", table)
			}
		})
	}
	t.Run("CH-106_an_unknown_predecessor_is_named_as_unknown", func(t *testing.T) {
		r := parkedRig(t, ownerTask(fixID))
		fix := r.h.task(fixID)
		fix.After = []model.TaskID{"ghost"}
		got, err := r.s.parkedWait(t.Context(), r.h.cfg.Projects[0], fix)
		if err != nil || got != "It waits for predecessor ghost (unknown)." {
			t.Errorf("parkedWait = %q, %v; want the unknown predecessor", got, err)
		}
	})
}
