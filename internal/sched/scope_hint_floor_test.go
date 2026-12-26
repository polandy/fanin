package sched

import (
	"fmt"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/scope"
)

// see SCENARIOS SC-65
func TestScopeHintProtected(t *testing.T) {
	parallel(t)
	held := []string{workflowFile}
	mixed := []string{readmeFile, workflowFile}
	t.Run("SC-65_a_workflow_file_on_a_PR_is_asked_about_and_nothing_merges", func(t *testing.T) {
		r, sc := hintRig(t, hintConfig(), mixed)
		r.start()
		r.report(r.startScoped("a1", widenBase), donePR)
		r.checkRefused("a1", held, scope.RefusedWorkflow)
		if got := sc.statuses(); len(got) != 1 || got[0].State != forge.StatusFailure {
			t.Errorf("statuses = %+v, want one failure", got)
		}
		r.noMerge()
	})
	t.Run("SC-65_the_owner_widens_and_the_PR_merges_on_the_go", func(t *testing.T) {
		r, _ := hintRig(t, hintConfig(), mixed)
		r.start()
		r.report(r.startScoped("a1", widenBase), donePR)
		q := r.scopeQuestion("a1")
		if _, err := r.questions.(*owner.Service).Answer(t.Context(), "a1", "1", owner.Ref{QuestionID: q.ID}); err != nil {
			t.Fatal(err)
		}
		r.until(func() bool { return len(r.gatedQuestions()) == 1 })
		r.noMerge()
		r.goMerge("a1")
		r.until(r.taskIn("a1", model.TaskDone))
	})
	t.Run("SC-65_a_blocked_report_asks_about_the_protected_file_alone", func(t *testing.T) {
		r, _ := hintRig(t, hintConfig(), nil)
		run := r.pushRefused(mixed)
		r.checkRefused("a1", held, scope.RefusedWorkflow)
		if n := r.nudgesNamed(run, prompt.NudgeScopeHint); n != 0 {
			t.Errorf("%d hint nudges, want none", n)
		}
	})
	t.Run("SC-65_a_blocked_report_without_paths_on_a_red_PR_asks_about_the_file", func(t *testing.T) {
		r, _ := hintRig(t, hintConfig(), mixed)
		r.start()
		run := r.startScoped("a1", widenBase)
		r.report(run, donePR)
		q := r.scopeQuestion("a1")
		if _, err := r.questions.(*owner.Service).Answer(t.Context(), "a1", "2", owner.Ref{QuestionID: q.ID}); err != nil {
			t.Fatal(err)
		}
		r.backAtWork(run, 1)
		r.report(run, model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision, Text: "fanin/scope is red"})
		if d := cmp.Diff(held, r.scopeQuestion("a1").WidenPaths); d != "" {
			t.Errorf("widen_paths (-want +got):\n%s", d)
		}
	})
	t.Run("SC-65_a_file_moved_away_from_a_protected_path_is_asked_about", func(t *testing.T) {
		inside := widenBase[0] + "ci.yml"
		r, _ := hintRig(t, hintConfig(), []string{inside})
		r.f.patches = []forge.FilePatch{{Path: inside, From: workflowFile}}
		r.start()
		r.report(r.startScoped("a1", widenBase), donePR)
		r.checkRefused("a1", held, scope.RefusedWorkflow)
	})
	t.Run("SC-35_a_loosened_shared_path_goes_to_the_owner_in_advise_too", func(t *testing.T) {
		cfg := hintConfig()
		cfg.Projects[0].ScopeSharedPaths = []string{sharedBaseline}
		r, _ := hintRig(t, cfg, []string{readmeFile, sharedBaseline})
		r.f.patches = []forge.FilePatch{looseBaseline}
		r.start()
		r.report(r.startScoped("a1", widenBase), donePR)
		r.checkRefused("a1", []string{sharedBaseline}, scope.RefusedShared)
	})
	t.Run("SC-65_a_reload_leaves_the_question_on_a_protected_file_open", func(t *testing.T) {
		r, _ := hintRig(t, widenConfig(), nil)
		r.pushRefused(held)
		q := r.scopeQuestion("a1")
		if err := r.reconfigure(hintConfig()); err != nil {
			t.Fatal(err)
		}
		r.drained()
		if open := r.scopeQuestion("a1"); open.ID != q.ID {
			t.Errorf("open question = %s, want %s still open", open.ID, q.ID)
		}
	})
	t.Run("SC-65_a_full_list_asks_once_and_the_question_stays", func(t *testing.T) {
		full := make([]string, scope.MaxPaths)
		for i := range full {
			full[i] = fmt.Sprintf("d%02d/x%02d/", i, i)
		}
		r, _ := hintRig(t, hintConfig(), held)
		r.start()
		r.report(r.startScoped("a1", full), donePR)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		r.drained()
		q, err := r.st.OpenTaskQuestion(t.Context(), "a1")
		if err != nil || !strings.Contains(q.Question, workflowFile) {
			t.Errorf("question = %+v, %v; want one naming %s", q, err, workflowFile)
		}
		if got := r.events("a1", model.EventQuestionAsked); len(got) != 1 {
			t.Errorf("questions asked %q, want one", got)
		}
	})
}
