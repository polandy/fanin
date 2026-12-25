package sched

import (
	"context"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// parkedRig is a harness with paused fix-lane task fixID and no running loop.
func parkedRig(t *testing.T, fix model.Task) *harness {
	t.Helper()
	h := newHarness(t, testConfig())
	h.withOwner()
	fix.FixLane, fix.Priority = true, model.PriorityHigh
	h.addTask(fix)
	h.sql(`UPDATE tasks SET state = 'paused' WHERE id = 'f1'`)
	return h
}

func (h *harness) askPark() {
	h.t.Helper()
	if err := h.s.askFixPark(h.t.Context(), h.alpha(), h.task(fixID)); err != nil {
		h.t.Fatalf("askFixPark = %v", err)
	}
}

// see SCENARIOS CH-106
func TestParkedTaskAsksOnce(t *testing.T) {
	parallel(t)
	for _, kind := range model.AllQuestionKinds {
		t.Run("CH-106_an_open_"+string(kind)+"_question_holds_the_parked_one_back", func(t *testing.T) {
			h := parkedRig(t, ownerTask(fixID))
			h.tx(func(ctx context.Context, tx *store.Tx) error {
				_, err := tx.AskQuestion(ctx, model.OwnerQuestion{ID: "open", TaskID: fixID, Kind: kind,
					Cause: model.StopOther, Question: "?", Options: []model.Option{{Label: "ok"}}})
				return err
			})
			h.askPark()
			if qs := h.openQuestions(); len(qs) != 1 || qs[0].ID != "open" {
				t.Fatalf("open questions = %+v, want only the %s one", qs, kind)
			}
			h.tx(func(ctx context.Context, tx *store.Tx) error {
				return tx.AnswerQuestion(ctx, "open", "ok", model.AnsweredByOwner)
			})
			h.askPark()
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
	ask := func(t *testing.T, h *harness) string {
		t.Helper()
		h.askPark()
		qs := h.parkedQuestions()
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
		h := newHarness(t, testConfig())
		h.withOwner()
		h.addTask(pred)
		fix.FixLane = true
		h.addTask(fix)
		h.sql(`UPDATE tasks SET state = 'paused' WHERE id = 'f1'`)
		want(t, ask(t, h), "It waits for predecessor a2 (the predecessor).")
	})

	t.Run("CH-106_a_ci_hold_by_id_and_reason", func(t *testing.T) {
		h := parkedRig(t, ownerTask(fixID))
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
		want(t, ask(t, h), "It waits for ci hold "+id+" ("+mainRed+").")
	})

	t.Run("CH-106_a_suspect_test_fix_by_id_and_title", func(t *testing.T) {
		h := parkedRig(t, ownerTask(fixID))
		h.addTask(pred)
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			if err := tx.AddSuspectTest(ctx, model.SuspectTest{Project: projAlpha, Test: redTest, TaskID: fixID,
				FixTask: "a2"}); err != nil {
				return err
			}
			return tx.AddSuspectWait(ctx, projAlpha, redTest, fixID)
		})
		want(t, ask(t, h), "It waits for predecessor a2 (the predecessor).")
	})

	t.Run("CH-106_its_PR_by_number_and_title", func(t *testing.T) {
		fix := ownerTask(fixID)
		fix.Title = "mend the test"
		h := parkedRig(t, fix)
		h.sql(`UPDATE tasks SET pr = 12 WHERE id = 'f1'`)
		h.sql(`INSERT INTO runs (id, task_id, attempt, state, created_at, updated_at) VALUES ('f1-1', 'f1', 1, 'succeeded', 1, 1)`)
		want(t, ask(t, h), "It waits on you for PR #12 (mend the test).")
	})

	t.Run("CH-106_nothing_else_waits_on_the_owner", func(t *testing.T) {
		h := parkedRig(t, ownerTask(fixID))
		want(t, ask(t, h), "It waits for you to unpark it.")
	})
}
