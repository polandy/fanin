package sched

import (
	"context"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// decideOn records a pending worker decision on task in run and returns its ID.
func decideOn(t *testing.T, st *store.Store, run model.Run) string {
	t.Helper()
	var id string
	if err := st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
		var err error
		id, err = tx.AddDecision(ctx, model.Decision{TaskID: run.TaskID, RunID: run.ID, Question: "parse or read?",
			Options: []model.Option{{Label: "parse"}, {Label: "read"}}, Chosen: 1, Why: "matches the package"})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

// TestMergeConfirmsDecisionsOA96 covers SCENARIOS OA-96: fanind's merge and a merge made elsewhere confirm the task's
// decisions by merge with the PR number.
func TestMergeConfirmsDecisionsOA96(t *testing.T) {
	parallel(t)
	check := func(t *testing.T, st *store.Store, id string) {
		t.Helper()
		d, err := st.Decision(t.Context(), id)
		if err != nil || d.State != model.DecisionConfirmed || d.ResolvedBy != model.ResolvedByMerge || d.PR != prNumber {
			t.Errorf("decision = %+v, %v; want confirmed by merge of PR %d", d, err, prNumber)
		}
	}
	t.Run("OA-96_fanind_merge_confirms_the_decision", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.start()
		run := r.startPR("a1", "")
		id := decideOn(t, r.st, run)
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		check(t, r.st, id)
	})
	t.Run("OA-96_a_merge_made_elsewhere_confirms_the_decision", func(t *testing.T) {
		pr := greenPR()
		pr.State = forge.StateMerged
		r := prRig(t, mergeConfig(), pr)
		r.ciFixes = &fakeCIFixes{merged: map[int]bool{prNumber: true}}
		r.start()
		run := r.startPR("a1", "")
		id := decideOn(t, r.st, run)
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		check(t, r.st, id)
	})
}
