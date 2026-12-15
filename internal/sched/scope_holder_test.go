package sched

import (
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// holderRig starts task a1 holding widenBase after b1 holding plainFiles: b1 waits on the paused z1 and stays
// queued without a run, or, when running is set, runs before a1 starts.
func holderRig(t *testing.T, running bool) (*mergeRig, model.Run) {
	t.Helper()
	r, _ := widenRig(t, widenConfig(), nil)
	r.withOwner()
	r.bw = &fakeBranchWork{rt: r.rt, changed: slices.Clone(plainFiles)}
	r.branches = r.bw
	r.start()
	b := ownerTask("b1")
	b.AllowedPaths = plainFiles
	if running {
		r.addTask(b)
		r.until(r.runIn(RunID("b1", 1), model.RunWorking))
	} else {
		z := ownerTask("z1")
		z.State = model.TaskPaused
		r.addTask(z)
		b.After = []model.TaskID{"z1"}
		r.addTask(b)
	}
	a := ownerTask("a1")
	a.AllowedPaths = widenBase
	r.addTask(a)
	r.until(r.runIn(RunID("a1", 1), model.RunWorking))
	return r, r.run(RunID("a1", 1))
}

// untilWidenedOrReplaced waits until a1's scope is widened or a1 is canceled for a replacement.
func (r *mergeRig) untilWidenedOrReplaced() {
	r.t.Helper()
	r.until(func() bool {
		return len(r.events("a1", model.EventScopeWidened)) == 1 || r.task("a1").State == model.TaskCanceled
	})
}

// see SCENARIOS SC-29
func TestScopeWidenOverQueuedHolder(t *testing.T) {
	t.Run("SC-29_a_running_task_widens_onto_files_a_never_started_task_holds_and_the_holder_waits_for_it", func(t *testing.T) {
		r, run := holderRig(t, false)
		r.askScope(run, plainFiles)
		r.untilWidenedOrReplaced()
		r.drained()
		a1 := r.task("a1")
		if a1.State != model.TaskRunning || a1.SupersededBy != "" {
			t.Errorf("a1 %s superseded by %q, want running and not replaced", a1.State, a1.SupersededBy)
		}
		if d := cmp.Diff(append(slices.Clone(widenBase), plainFiles...), a1.AllowedPaths); d != "" {
			t.Errorf("a1 allowed_paths (-want +got):\n%s", d)
		}
		if got := r.run(run.ID).State; got != model.RunWorking {
			t.Errorf("run state = %s, want %s", got, model.RunWorking)
		}
		b1 := r.task("b1")
		if d := cmp.Diff([]model.TaskID{"z1", "a1"}, b1.After); d != "" {
			t.Errorf("b1 after (-want +got):\n%s", d)
		}
		if d := cmp.Diff(plainFiles, b1.AllowedPaths); d != "" {
			t.Errorf("b1 allowed_paths (-want +got):\n%s", d)
		}
		if got := r.newTasks(); len(got) != 1 || got[0].ID != "z1" {
			t.Errorf("other tasks %+v, want only z1: no replacement", got)
		}
		qs, err := r.st.TaskQuestions(t.Context(), "a1")
		if err != nil {
			t.Fatal(err)
		}
		if len(qs) != 1 || qs[0].Answer != model.ScopeWiden || qs[0].AnsweredBy != model.AnsweredByFanin {
			t.Errorf("questions %+v, want one answered %q by %s", qs, model.ScopeWiden, model.AnsweredByFanin)
		}
		ds, err := r.st.Decisions(t.Context(), false)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(ds, func(d model.Decision) bool {
			return d.TaskID == "a1" && d.DecidedBy == model.ActorFanind && strings.Contains(d.Why, "b1")
		}) {
			t.Errorf("decisions %+v, want one by fanind on a1 naming b1", ds)
		}
	})

	t.Run("SC-29_a_push_refused_on_files_a_never_started_task_holds_widens_and_nudges_on", func(t *testing.T) {
		r, run := holderRig(t, false)
		r.report(run, model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision,
			Text: pushRefusedText, WidenPaths: plainFiles})
		r.untilWidenedOrReplaced()
		r.drained()
		if got := r.task("a1").State; got != model.TaskRunning {
			t.Errorf("a1 state = %s, want %s", got, model.TaskRunning)
		}
		if d := cmp.Diff([]model.TaskID{"z1", "a1"}, r.task("b1").After); d != "" {
			t.Errorf("b1 after (-want +got):\n%s", d)
		}
	})

	t.Run("SC-29_a_running_holder_keeps_the_replacement", func(t *testing.T) {
		r, run := holderRig(t, true)
		r.askScope(run, plainFiles)
		r.checkReplaced(plainFiles)
		if got := r.task("b1").After; len(got) != 0 {
			t.Errorf("b1 after = %v, want none", got)
		}
	})
}
