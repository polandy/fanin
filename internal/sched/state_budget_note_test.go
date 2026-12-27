package sched

import (
	"context"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const oldQuestionID = "old"

// see SCENARIOS WD-42
func TestStateBudgetIsANote(t *testing.T) {
	parallel(t)
	waits := map[model.BudgetPhase]string{
		model.PhaseReported:      "It waits for the checks to take up its report.",
		model.PhaseGateRead:      "It waits for a read of the checks of its pull request.",
		model.PhaseReviewStart:   "It waits for a review of its pull request to start.",
		model.PhaseCIPending:     "It waits for the checks of its pull request to finish.",
		model.PhaseQueuedBlocked: "It waits on a0, which is unknown.",
		model.PhaseOwnerWait:     "It waits for your answer.",
	}
	for _, c := range budgetCases() {
		t.Run("WD-42_"+c.name+"_one_event_one_note_no_question", func(t *testing.T) {
			r := newBudgetRig(t)
			task := ownerTask(budgetTask)
			if c.phase == model.PhaseQueuedBlocked {
				task.After = []model.TaskID{"a0"}
				r.h.addTask(ownerTask("a0"))
				waits[c.phase] = "It waits on a0, which is failed."
			}
			r.h.addTask(task)
			if c.phase == model.PhaseQueuedBlocked {
				r.h.sql(`UPDATE tasks SET state = 'failed' WHERE id = 'a0'`)
			}
			r.sync()
			c.seed(r)
			state := r.h.task(budgetTask).State
			r.at(c.limit)
			r.at(10 * c.limit)
			if n := len(r.exceeded()); n != 1 {
				t.Fatalf("budget_exceeded = %d, want 1", n)
			}
			notes := r.h.nt.sent()
			if len(notes) != 1 || notes[0].TaskID != budgetTask {
				t.Fatalf("notes = %+v, want one of %s", notes, budgetTask)
			}
			for _, want := range []string{string(budgetTask), string(c.phase), c.limit.String(), waits[c.phase]} {
				if !strings.Contains(notes[0].Text, want) {
					t.Errorf("note = %q, want it to contain %q", notes[0].Text, want)
				}
			}
			if qs := r.h.openQuestions(); len(qs) != 0 {
				t.Errorf("open questions = %+v, want none", qs)
			}
			if got := r.h.task(budgetTask).State; got != state {
				t.Errorf("state = %s, want still %s", got, state)
			}
		})
	}

	t.Run("WD-42_an_old_budget_question_is_closed_once_at_start", func(t *testing.T) {
		r := newBudgetRig(t)
		r.h.addTask(ownerTask(budgetTask))
		r.sync()
		r.do(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AskQuestion(ctx, model.OwnerQuestion{ID: oldQuestionID, TaskID: budgetTask, Kind: model.QuestionBudget,
				Cause: model.StopOther, Question: "too long", Options: []model.Option{{Label: "Act"}, {Label: "Acknowledged"}}})
			return err
		})
		r.restart()
		r.restart()
		q, err := r.h.st.Question(t.Context(), oldQuestionID)
		if err != nil {
			t.Fatal(err)
		}
		if q.AnsweredAt.IsZero() || q.Answer != "superseded by the note" || q.AnsweredBy != model.AnsweredByFanin {
			t.Errorf("old question = %+v, want closed by fanin as superseded by the note", q)
		}
		if n := len(r.h.eventsOf(budgetTask, model.EventQuestionAnswered)); n != 1 {
			t.Errorf("question_answered = %d, want 1", n)
		}
		if notes := r.h.nt.sent(); len(notes) != 0 {
			t.Errorf("notes = %+v, want none: the owner had the question", notes)
		}
	})
}

func TestStateBudgetWords(t *testing.T) {
	parallel(t)
	t.Run("UT-19_the_reminder_uses_the_target_words_in_every_phase", func(t *testing.T) {
		advice := map[model.BudgetPhase]string{
			model.PhaseReported: "read fanind's log for why the reported pull request of %s did not reach the checks " +
				"and fix that cause",
			model.PhaseGateRead: "check the pull request of %s on the forge and fanind's log for the read of its checks, " +
				"then fix the token or forge cause",
			model.PhaseReviewStart: "read fanind's log for why the review of %s did not start and fix the reviewer setup",
			model.PhaseCIPending: "open the checks of the pull request of %s on the forge; " +
				"re-run or fix the CI run that does not finish",
			model.PhaseCIBacklog: "wait: the check runs of %s wait for a free runner; " +
				"add runners or cancel other queued runs to speed it up",
			model.PhaseQueuedBlocked: "merge or cancel what %s waits on, or drop the wait with fanin task release",
			model.PhaseOwnerWait:     "answer the open question of %s, or cancel it with fanin task cancel",
		}
		if diff := cmp.Diff(advice, budgetAdvice); diff != "" {
			t.Errorf("advice (-want +got):\n%s", diff)
		}
		waits := map[model.BudgetPhase]string{
			model.PhaseReported:      "the checks to take up its report",
			model.PhaseGateRead:      "a read of the checks of its pull request",
			model.PhaseReviewStart:   "a review of its pull request to start",
			model.PhaseCIPending:     "the checks of its pull request to finish",
			model.PhaseCIBacklog:     "a free CI runner",
			model.PhaseQueuedBlocked: "its next start, though nothing it waited on blocks it",
			model.PhaseOwnerWait:     "your answer",
		}
		if diff := cmp.Diff(waits, budgetWaitsFor); diff != "" {
			t.Errorf("waits (-want +got):\n%s", diff)
		}
	})
}
