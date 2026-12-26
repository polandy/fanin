package sched

import (
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

// see SCENARIOS MG-19
func TestDraftPRWaitsForOwner(t *testing.T) {
	parallel(t)
	t.Run("MG-19_a_green_draft_PR_waits_in_gating_with_one_question_and_no_merge", func(t *testing.T) {
		draft := greenPR()
		draft.Draft = true
		r := prRig(t, mergeConfig(), draft)
		r.withOwner()
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(func() bool { return len(r.gatedQuestions()) == 1 })
		q := r.gatedQuestions()[0]
		if q.TaskID != "a1" || !strings.Contains(q.Question, prRef) || !strings.Contains(q.Question, "draft") {
			t.Errorf("question = %+v, want one for a1 naming PR %s and the draft", q, prRef)
		}
		if v := r.greenVerdictOf("a1"); !v.Ready || v.State != model.VerdictGreen {
			t.Errorf("verdict = %+v, want green and ready", v)
		}
		if got := r.task("a1").State; got != model.TaskGating {
			t.Errorf("a1 = %s, want gating", got)
		}
		r.noMerge()
	})
	t.Run("MG-19_a_go_on_a_PR_that_is_still_a_draft_merges_nothing_and_waits_again", func(t *testing.T) {
		draft := greenPR()
		draft.Draft = true
		r := prRig(t, mergeConfig(), draft)
		r.withOwner()
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(func() bool { return len(r.gatedQuestions()) == 1 })
		r.goMerge("a1")
		r.until(func() bool { return len(r.gatedQuestions()) == 1 && r.task("a1").State == model.TaskGating })
		r.noMerge()
	})
}
