package sched

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const qTaskCount = "AND created_at <= ?"

// evalRig seeds an ineffective merged fix (l1) and an ineffective lessons entry, then moves past their window.
func evalRig(t *testing.T) *learnRig {
	t.Helper()
	r := newLearnRig(t, nil)
	clk := r.s.d.Clock.(*clock.Manual)
	seed := func(prefix string, n int) {
		err := r.st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
			for i := range n {
				id := model.TaskID(prefix + string(rune('a'+i)))
				if err := tx.CreateTask(ctx, model.Task{ID: id, Project: projAlpha, Shape: model.ShapePR,
					State: model.TaskDone}); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	seed("b", 10)
	r.reds(6, model.RedLint)
	err := r.st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: "l1", Project: projAlpha, Shape: model.ShapePR,
			State: model.TaskDone, Labels: []string{model.LabelLearn}}); err != nil {
			return err
		}
		if err := tx.CreateLearn(ctx, model.LearnTask{TaskID: "l1", Project: projAlpha, Cause: model.RedLint,
			Count: 6, Threshold: 3, Window: evalWindow}); err != nil {
			return err
		}
		if err := tx.MarkLearnMerged(ctx, "l1", "c-l1"); err != nil {
			return err
		}
		_, err := tx.AddLearnEntry(ctx, model.LearnEntry{Project: projAlpha, Cause: model.RedLint, Rule: memoryRule,
			TaskID: "z0", PR: 7, MergedAt: tx.Now()})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	clk.Advance(time.Hour)
	seed("a", 10)
	r.reds(6, model.RedLint)
	clk.Advance(evalWindow)
	return r
}

// TestLearnEvaluationFaults: an unreadable or unwritable store leaves the fix and the entry unjudged and is an
// error of the pass (SCENARIOS LR-11, LR-14).
func TestLearnEvaluationFaults(t *testing.T) {
	p := learnProject()
	p.Learn.MinTasks, p.Learn.MinDrop = 2, 50
	p.Lessons.MemoryChars = 1500
	for _, tc := range []struct {
		name, frag string
		nth        int
	}{
		{"LR-11_unreadable_merged_rows", qLearnRows, 1},
		{"LR-11_unreadable_red_causes_before", qRedCauses, 1},
		{"LR-11_unreadable_red_causes_after", qRedCauses, 2},
		{"LR-11_unreadable_task_count_before", qTaskCount, 1},
		{"LR-11_unreadable_task_count_after", qTaskCount, 2},
		{"LR-12_unreadable_evidence", qRedEvidence, 1},
		{"LR-12_unreadable_learn_rows_in_the_transaction", qLearnRows, 2},
		{"LR-12_unreadable_task_id", qNextTaskID, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := evalRig(t)
			r.failQuery(tc.frag, tc.nth)
			if err := r.s.evaluateFixes(t.Context(), p); !errors.Is(err, errStoreFault) {
				t.Errorf("evaluateFixes = %v, want the store fault", err)
			}
			r.failQuery("", 0)
			rows, err := r.st.LearnMerged(t.Context(), projAlpha)
			if err != nil || len(rows) != 1 || rows[0].Verdict != "" || len(r.rows()) != 1 {
				t.Errorf("rows = %+v, %v; want the fix unjudged and nothing queued", rows, err)
			}
		})
	}
	t.Run("LR-12_an_unwritable_follow_up_is_an_error", func(t *testing.T) {
		r := evalRig(t)
		r.sql(`CREATE TRIGGER fault_tasks BEFORE INSERT ON tasks BEGIN SELECT RAISE(ABORT, 'injected fault'); END`)
		if err := r.s.evaluateFixes(t.Context(), p); err == nil {
			t.Error("evaluateFixes on an unwritable store = nil, want an error")
		}
		if rows := r.rows(); len(rows) != 1 {
			t.Errorf("learn rows = %+v, want none queued", rows)
		}
	})
	t.Run("LR-12_an_unwritable_verdict_is_an_error", func(t *testing.T) {
		r := evalRig(t)
		r.sql(`CREATE TRIGGER fault_verdict BEFORE UPDATE OF verdict ON learn_tasks BEGIN SELECT RAISE(ABORT, 'injected fault'); END`)
		if err := r.s.evaluateFixes(t.Context(), p); err == nil {
			t.Error("evaluateFixes with an unwritable verdict = nil, want an error")
		}
		if rows := r.rows(); len(rows) != 1 {
			t.Errorf("learn rows = %+v, want the follow-up rolled back with the verdict", rows)
		}
	})
	for _, tc := range []struct {
		name, frag string
		nth        int
	}{
		{"LR-14_unreadable_entries", qLessons, 1},
		{"LR-14_unreadable_red_causes", qRedCauses, 1},
		{"LR-14_unreadable_task_count", qTaskCount, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := evalRig(t)
			r.failQuery(tc.frag, tc.nth)
			if err := r.s.evaluateEntries(t.Context(), p); !errors.Is(err, errStoreFault) {
				t.Errorf("evaluateEntries = %v, want the store fault", err)
			}
			r.failQuery("", 0)
			if got, err := r.st.LearnEntries(t.Context(), projAlpha); err != nil || len(got) != 1 {
				t.Errorf("entries = %+v, %v; want the entry kept", got, err)
			}
		})
	}
	t.Run("LR-14_an_unwritable_removal_is_an_error", func(t *testing.T) {
		r := evalRig(t)
		r.sql(`CREATE TRIGGER fault_entry BEFORE DELETE ON learn_entries BEGIN SELECT RAISE(ABORT, 'injected fault'); END`)
		if err := r.s.evaluateEntries(t.Context(), p); err == nil {
			t.Error("evaluateEntries with an unwritable removal = nil, want an error")
		}
	})
	t.Run("LR-11_the_pass_logs_and_goes_on_when_a_project_fails", func(t *testing.T) {
		r := evalRig(t)
		r.s.projects = append(r.s.projects, p)
		r.failQuery(qLearnRows, 1)
		r.s.evaluateLearn(t.Context())
	})
}
