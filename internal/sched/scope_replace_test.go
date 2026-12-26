package sched

import (
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

// replaceRig starts task a1, built by edit, holding widenBase, and pauses b1 holding owned, so b1 stays open
// without a run.
func replaceRig(t *testing.T, cfg config.Config, owned []string, edit func(*model.Task), opts ...store.Option) (*mergeRig, model.Run) {
	t.Helper()
	r, _ := widenRig(t, cfg, nil)
	if len(opts) > 0 {
		r.storeOpts = append(r.storeOpts, opts...)
		r.reopen()
	}
	r.withOwner()
	r.bw = &fakeBranchWork{rt: r.rt, recorded: r.ended, changed: append(slices.Clone(plainFiles), "CHANGELOG.md", ".github/workflows/ci.yml")}
	r.branches = r.bw
	r.start()
	b := ownerTask("b1")
	b.AllowedPaths = owned
	b.State = model.TaskPaused
	r.addTask(b)
	a := ownerTask("a1")
	a.AllowedPaths = widenBase
	if edit != nil {
		edit(&a)
	}
	r.addTask(a)
	r.until(r.runIn(RunID("a1", 1), model.RunWorking))
	return r, r.run(RunID("a1", 1))
}

// askScope raises the worker's scope question on files for run.
func (r *mergeRig) askScope(run model.Run, files []string) {
	r.t.Helper()
	if _, err := r.questions.(*owner.Service).AskRun(r.t.Context(), model.OwnerQuestion{Cause: model.StopOther, TaskID: run.TaskID, RunID: run.ID,
		Project: projAlpha, Kind: model.QuestionScope, Question: "alpha: may I touch these files?",
		WidenPaths: files, Options: []model.Option{{Label: model.ScopeWiden}, {Label: model.ScopeLeave}}}); err != nil {
		r.t.Fatal(err)
	}
}

// newTasks lists the project's tasks other than a1 and b1.
func (r *mergeRig) newTasks() []model.Task {
	r.t.Helper()
	all, err := r.st.ProjectTasks(r.t.Context(), projAlpha)
	if err != nil {
		r.t.Fatal(err)
	}
	return slices.DeleteFunc(all, func(t model.Task) bool { return t.ID == "a1" || t.ID == "b1" })
}

// checkReplaced checks that a1 is canceled for one replacement after b1 that holds both scopes.
func (r *mergeRig) checkReplaced(files []string) model.Task {
	r.t.Helper()
	r.until(r.taskIn("a1", model.TaskCanceled))
	r.drained()
	news := r.newTasks()
	if len(news) != 1 {
		r.t.Fatalf("new tasks = %+v, want one replacement", news)
	}
	repl := news[0]
	a1 := r.task("a1")
	if a1.SupersededBy != repl.ID {
		r.t.Errorf("a1 superseded_by = %q, want %q", a1.SupersededBy, repl.ID)
	}
	if got, want := r.fullEvents("a1", model.EventTaskCancelled), ScopeReplacedReason+"b1"; len(got) != 1 ||
		!strings.HasPrefix(got[0].Detail, want) {
		r.t.Errorf("task_cancelled = %+v, want one starting %q", got, want)
	}
	if len(repl.After) != 0 {
		r.t.Errorf("replacement after = %v, want none: a1 waited on nothing (SC-26)", repl.After)
	}
	if d := cmp.Diff(append(slices.Clone(widenBase), files...), repl.AllowedPaths); d != "" {
		r.t.Errorf("replacement allowed_paths (-want +got):\n%s", d)
	}
	if !strings.HasPrefix(repl.Prompt, "do a1") || !strings.Contains(repl.Prompt, "b1") {
		r.t.Errorf("replacement prompt = %q, want a1's prompt and a line naming b1", repl.Prompt)
	}
	if got := r.events("a1", model.EventScopeWidened); len(got) != 0 {
		r.t.Errorf("scope_widened %q, want none", got)
	}
	return repl
}

// see SCENARIOS SC-14
func TestScopeReplace(t *testing.T) {
	parallel(t)
	t.Run("SC-14_a_scope_question_on_files_another_open_task_holds_queues_a_replacement_and_cancels_the_original", func(t *testing.T) {
		r, run := replaceRig(t, widenConfig(), plainFiles, nil)
		r.askScope(run, plainFiles)
		r.checkReplaced(plainFiles)
		qs, err := r.st.TaskQuestions(t.Context(), "a1")
		if err != nil {
			t.Fatal(err)
		}
		if len(qs) != 1 || qs[0].AnsweredBy != model.AnsweredByFanin || !strings.Contains(qs[0].Answer, "b1") {
			t.Errorf("questions %+v, want one answered by %s naming b1", qs, model.AnsweredByFanin)
		}
		if got := r.run(run.ID).State; got != model.RunCanceled {
			t.Errorf("run state = %s, want %s", got, model.RunCanceled)
		}
	})

	t.Run("SC-14_a_push_refused_on_files_another_open_task_holds_queues_a_replacement", func(t *testing.T) {
		r, run := replaceRig(t, widenConfig(), plainFiles, nil)
		r.report(run, model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision,
			Text: pushRefusedText, WidenPaths: plainFiles})
		r.checkReplaced(plainFiles)
		if got := r.events("a1", model.EventQuestionAsked); len(got) != 0 {
			t.Errorf("questions asked %q, want none", got)
		}
	})
}

// see SCENARIOS SC-15
func TestScopeReplaceRefused(t *testing.T) {
	parallel(t)
	cases := []struct {
		name  string
		owned []string
		files []string
		cfg   func(*config.Config)
		edit  func(*model.Task)
	}{
		{name: "SC-15_a_file_no_other_task_holds", owned: []string{readmeFile}, files: plainFiles},
		{name: "SC-15_a_path_on_the_worker_deny_list", owned: []string{"CHANGELOG.md"}, files: []string{"CHANGELOG.md"}},
		{name: "SC-15_a_quality_guard_path", owned: plainFiles, files: plainFiles,
			cfg: func(c *config.Config) { *c = guardConfig() }},
		{name: "SC-15_a_workflow_file", owned: []string{".github/workflows/"}, files: []string{".github/workflows/ci.yml"}},
		{name: "SC-15_a_pushed_branch", owned: plainFiles, files: plainFiles,
			edit: func(a *model.Task) { a.Branch = "feat/a1" }},
		{name: "SC-15_a_PR", owned: plainFiles, files: plainFiles, edit: func(a *model.Task) { a.PR = prNumber }},
		{name: "SC-15_priority_high", owned: plainFiles, files: plainFiles,
			edit: func(a *model.Task) { a.Priority = model.PriorityHigh }},
		{name: "SC-15_a_release_label", owned: plainFiles, files: plainFiles,
			edit: func(a *model.Task) { a.Labels = []string{"release"} }},
		{name: "SC-15_a_secrets_label", owned: plainFiles, files: plainFiles,
			edit: func(a *model.Task) { a.Labels = []string{"secrets"} }},
	}
	for _, tc := range cases {
		t.Run(tc.name+"_keeps_the_owner_question", func(t *testing.T) {
			cfg := widenConfig()
			if tc.cfg != nil {
				tc.cfg(&cfg)
			}
			r, run := replaceRig(t, cfg, tc.owned, tc.edit)
			r.askScope(run, tc.files)
			r.until(r.logged("scope question weighed by fanind"))
			r.drained()
			q, err := r.st.OpenTaskQuestion(t.Context(), "a1")
			if err != nil || q.Kind != model.QuestionScope {
				t.Errorf("open question = %+v, %v; want the scope question", q, err)
			}
			if got := r.task("a1").State; got == model.TaskCanceled {
				t.Errorf("a1 state = %s, want it open", got)
			}
			if got := r.newTasks(); len(got) != 0 {
				t.Errorf("new tasks = %+v, want none", got)
			}
		})
	}

}

// see SCENARIOS SC-15
func TestScopeReplaceableRuns(t *testing.T) {
	task := ownerTask("a1")
	task.Shape, task.State = model.ShapePR, model.TaskRunning
	b1 := ownerTask("b1")
	b1.AllowedPaths, b1.State = plainFiles, model.TaskPaused
	cases := []struct {
		name string
		res  *model.Result
		want bool
	}{
		{"SC-15_no_report_is_replaced", nil, true},
		{"SC-15_a_blocked_report_is_replaced", &model.Result{Kind: model.ResultBlocked}, true},
		{"SC-15_a_pushed_report_keeps_the_owner_question", &model.Result{Kind: model.ResultPushed, Branch: "feat/a1"}, false},
		{"SC-15_a_done_pr_report_keeps_the_owner_question", &model.Result{Kind: model.ResultDonePR, PR: prNumber}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runs := []model.Run{{ID: RunID("a1", 1), TaskID: "a1", Result: tc.res}}
			owners, ok := replaceable(task, runs, []model.Task{task, b1}, plainFiles, nil)
			if ok != tc.want {
				t.Fatalf("replaceable = %v (%v), want %v", ok, owners, tc.want)
			}
			if ok && !slices.Equal(owners, []model.TaskID{"b1"}) {
				t.Errorf("owners = %v, want [b1]", owners)
			}
		})
	}
}

// see SCENARIOS SC-16
func TestScopeReplaceFault(t *testing.T) {
	parallel(t)
	t.Run("SC-16_a_store_failure_leaves_no_replacement_no_cancel_and_no_answer", func(t *testing.T) {
		r, run := replaceRig(t, widenConfig(), plainFiles, nil)
		r.sql(`CREATE TRIGGER fault_cancel BEFORE UPDATE OF state ON tasks WHEN NEW.state = 'canceled' ` +
			`BEGIN SELECT RAISE(ABORT, 'injected fault'); END`)
		r.askScope(run, plainFiles)
		r.until(r.logged(stepFailed))
		if got := r.newTasks(); len(got) != 0 {
			t.Errorf("new tasks = %+v, want none", got)
		}
		if got := r.task("a1").State; got == model.TaskCanceled {
			t.Errorf("a1 state = %s, want it open", got)
		}
		q, err := r.st.OpenTaskQuestion(t.Context(), "a1")
		if err != nil || q.Kind != model.QuestionScope {
			t.Errorf("open question = %+v, %v; want the scope question unanswered", q, err)
		}
	})
}
