package sched

import (
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
)

const (
	testdataGlob = "cmd/**/testdata/**"
	configGlob   = "config/**"
	cmdGoGlob    = "cmd/fanin/*.go"
)

// broadFiles are exact files under the broad globs queued tasks hold.
var broadFiles = []string{"config/schema/settings.schema.json", "cmd/fanin/testdata/config-effective-alpha.json.golden"}

// broadHolderRig starts the high-priority a1 holding widenBase while q1, q2 and q3 hold broad globs over
// broadFiles and wait, queued without a run, on the paused z1; hold changes q1 before it is added.
func broadHolderRig(t *testing.T, hold func(*model.Task)) (*mergeRig, model.Run) {
	t.Helper()
	r, _ := widenRig(t, widenConfig(), nil)
	r.withOwner()
	r.bw = &fakeBranchWork{rt: r.rt, changed: slices.Clone(broadFiles)}
	r.branches = r.bw
	r.start()
	z := ownerTask("z1")
	z.State = model.TaskPaused
	r.addTask(z)
	for id, globs := range map[model.TaskID][]string{"q1": {testdataGlob}, "q2": {configGlob}, "q3": {cmdGoGlob}} {
		q := ownerTask(id)
		q.AllowedPaths = globs
		q.After = []model.TaskID{"z1"}
		if id == "q1" && hold != nil {
			hold(&q)
		}
		r.addTask(q)
	}
	a := ownerTask("a1")
	a.AllowedPaths = widenBase
	a.Priority = model.PriorityHigh
	r.addTask(a)
	r.until(r.runIn(RunID("a1", 1), model.RunWorking))
	return r, r.run(RunID("a1", 1))
}

// see SCENARIOS SC-31
func TestScopeWidenOverBroadQueuedHolders(t *testing.T) {
	t.Run("SC-31_a_recommended_widen_over_queued_broad_globs_is_answered_by_fanin", func(t *testing.T) {
		r, run := broadHolderRig(t, nil)
		r.askRecScope(r.questions.(*owner.Service), run, broadFiles, 0)
		r.drained()
		a1 := r.task("a1")
		if a1.State != model.TaskRunning || a1.SupersededBy != "" {
			t.Errorf("a1 %s superseded by %q, want running and not replaced", a1.State, a1.SupersededBy)
		}
		if d := cmp.Diff(append(slices.Clone(widenBase), broadFiles...), a1.AllowedPaths); d != "" {
			t.Errorf("a1 allowed_paths (-want +got):\n%s", d)
		}
		if _, err := r.st.OpenTaskQuestion(t.Context(), "a1"); err == nil {
			t.Error("a1 has an open question, want none")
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
		if len(ds) != 1 || ds[0].TaskID != "a1" || ds[0].DecidedBy != model.ActorFanind {
			t.Errorf("decisions %+v, want one by fanind on a1", ds)
		}
		for _, id := range []model.TaskID{"q1", "q2"} {
			if got := r.task(id); !slices.Contains(got.After, "a1") || got.State != model.TaskQueued {
				t.Errorf("%s %s after %v, want queued behind a1", id, got.State, got.After)
			}
		}
		if d := cmp.Diff([]model.TaskID{"z1"}, r.task("q3").After); d != "" {
			t.Errorf("q3 after (-want +got), want no wait: %s holds none of the files:\n%s", cmdGoGlob, d)
		}
	})

	t.Run("SC-31_a_blocked_push_over_queued_broad_globs_widens_and_nudges_on", func(t *testing.T) {
		r, run := broadHolderRig(t, nil)
		r.report(run, model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision,
			Text: pushRefusedText, WidenPaths: broadFiles})
		r.drained()
		if got := r.run(run.ID).State; got != model.RunWorking {
			t.Errorf("run state = %s, want %s", got, model.RunWorking)
		}
		if _, err := r.st.OpenTaskQuestion(t.Context(), "a1"); err == nil {
			t.Error("a1 has an open question, want none")
		}
	})

	for name, hold := range map[string]func(*model.Task){
		"SC-31_a_holder_with_a_pushed_branch_keeps_the_owner_question": func(q *model.Task) { q.Branch = "feat/q1" },
		"SC-31_a_holder_with_a_pr_keeps_the_owner_question":            func(q *model.Task) { q.PR = 7 },
	} {
		t.Run(name, func(t *testing.T) {
			r, run := broadHolderRig(t, hold)
			r.askRecScope(r.questions.(*owner.Service), run, broadFiles, 0)
			q := r.openScopeQuestion()
			if q.Answer != "" {
				t.Errorf("question answered %q by %s, want it open for the owner", q.Answer, q.AnsweredBy)
			}
			if got := r.events("a1", model.EventScopeWidened); len(got) != 0 {
				t.Errorf("scope_widened %q, want none", got)
			}
			if got := r.task("a1"); got.State == model.TaskCanceled {
				t.Error("a1 canceled, want the high-priority task kept")
			}
		})
	}

	t.Run("SC-31_a_running_holder_keeps_the_owner_question", func(t *testing.T) {
		r, run := broadHolderRig(t, nil)
		b := ownerTask("b1")
		b.AllowedPaths = []string{testdataGlob}
		r.addTask(b)
		r.until(r.runIn(RunID("b1", 1), model.RunWorking))
		r.askRecScope(r.questions.(*owner.Service), run, broadFiles, 0)
		if q := r.openScopeQuestion(); q.Answer != "" {
			t.Errorf("question answered %q, want it open for the owner", q.Answer)
		}
		if got := r.events("a1", model.EventScopeWidened); len(got) != 0 {
			t.Errorf("scope_widened %q, want none", got)
		}
	})

	t.Run("SC-31_a_protected_path_keeps_the_owner_question_and_names_it", func(t *testing.T) {
		r, run := broadHolderRig(t, nil)
		r.askRecScope(r.questions.(*owner.Service), run, append(slices.Clone(broadFiles), "Makefile"), 0)
		q := r.openScopeQuestion()
		if q.Answer != "" || !strings.Contains(q.Question, "protected: Makefile") {
			t.Errorf("question %+v, want it open naming the protected Makefile", q)
		}
	})
}
