package owner

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/scope"
	"github.com/polandy/fanin/internal/store"
)

// docsAll and scopeBase are the globs the widen tests use.
const (
	docsDir   = "docs/"
	docsAll   = "docs/**"
	scopeBase = "internal/scope/"
)

func (e *env) setScope(t *testing.T, paths ...string) {
	t.Helper()
	e.edit(t, func(ctx context.Context, tx *store.Tx) error { return tx.SetTaskAllowedPaths(ctx, taskID, paths) })
}

// see SCENARIOS SC-3
func TestWidenScope(t *testing.T) {
	t.Run("SC-3_globs_are_added_once_and_logged", func(t *testing.T) {
		e := newEnv(t)
		e.setScope(t, scopeBase)
		if err := e.svc.WidenScope(context.Background(), taskID, []string{docsAll, scopeBase, docsAll},
			"schema registration"); err != nil {
			t.Fatal(err)
		}
		if d := cmp.Diff([]string{scopeBase, docsAll}, e.task(t, taskID).AllowedPaths); d != "" {
			t.Errorf("allowed_paths (-want +got):\n%s", d)
		}
		want := []string{ScopeWidenedDetail + docsAll + ": schema registration"}
		if d := cmp.Diff(want, e.events(t, model.EventScopeWidened)); d != "" {
			t.Errorf("scope_widened events (-want +got):\n%s", d)
		}
	})

	for _, tc := range []struct {
		name  string
		globs []string
		id    model.TaskID
		want  error
	}{
		{"SC-3_an_invalid_glob_is_refused", []string{"docs/[a"}, taskID, scope.ErrInvalid},
		{"SC-3_an_absolute_path_is_refused", []string{"/etc"}, taskID, scope.ErrInvalid},
		{"SC-3_no_glob_is_refused", nil, taskID, ErrNoGlobs},
		{"SC-3_an_unknown_task_is_not_found", []string{docsDir}, unknown, store.ErrNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.setScope(t, scopeBase)
			if err := e.svc.WidenScope(context.Background(), tc.id, tc.globs, ""); !errors.Is(err, tc.want) {
				t.Errorf("WidenScope = %v, want %v", err, tc.want)
			}
			if d := cmp.Diff([]string{scopeBase}, e.task(t, taskID).AllowedPaths); d != "" {
				t.Errorf("allowed_paths (-want +got):\n%s", d)
			}
			if got := e.events(t, model.EventScopeWidened); len(got) != 0 {
				t.Errorf("scope_widened events %v, want none", got)
			}
		})
	}

	t.Run("SC-3_more_than_the_cap_is_refused", func(t *testing.T) {
		e := newEnv(t)
		var globs []string
		for i := range scope.MaxPaths + 1 {
			globs = append(globs, "d"+string(rune('a'+i))+"/")
		}
		if err := e.svc.WidenScope(context.Background(), taskID, globs, ""); !errors.Is(err, scope.ErrInvalid) {
			t.Errorf("WidenScope = %v, want %v", err, scope.ErrInvalid)
		}
	})

	t.Run("SC-3_a_finished_task_is_refused", func(t *testing.T) {
		e := newEnv(t)
		e.to(t, "", model.TaskGating, model.TaskPostMerge, model.TaskDone)
		if err := e.svc.WidenScope(context.Background(), taskID, []string{docsDir}, ""); !errors.Is(err, ErrScopeClosed) {
			t.Errorf("WidenScope = %v, want %v", err, ErrScopeClosed)
		}
	})
}

// scopeQuestion asks the scope question of task t1 with the worker's named globs.
func (e *env) scopeQuestion(t *testing.T, globs ...string) string {
	t.Helper()
	return e.askRun(t, model.OwnerQuestion{Cause: model.StopOther, TaskID: taskID, RunID: runID, Kind: model.QuestionScope,
		Question: "alpha: fanin/scope is red; widen allowed_paths?", WidenPaths: globs,
		Options: []model.Option{{Label: model.ScopeWiden}, {Label: "Split"}, {Label: "Override"}}})
}

func TestAnswerScope(t *testing.T) {
	t.Run("SC-3_the_widen_option_applies_the_named_globs", func(t *testing.T) {
		e := newEnv(t)
		e.setScope(t, scopeBase)
		e.scopeQuestion(t, "docs/dev/", "cmd/fanin/*_test.go")
		if _, err := e.svc.Answer(context.Background(), taskID, "1", Ref{}); err != nil {
			t.Fatal(err)
		}
		want := []string{scopeBase, "docs/dev/", "cmd/fanin/*_test.go"}
		if d := cmp.Diff(want, e.task(t, taskID).AllowedPaths); d != "" {
			t.Errorf("allowed_paths (-want +got):\n%s", d)
		}
		if got := len(e.events(t, model.EventScopeWidened)); got != 1 {
			t.Errorf("scope_widened events = %d, want 1", got)
		}
		if got := e.openOf(t, taskID); len(got) != 0 {
			t.Errorf("open questions %v, want none", got)
		}
	})

	t.Run("SC-3_another_option_leaves_the_scope", func(t *testing.T) {
		e := newEnv(t)
		e.setScope(t, scopeBase)
		e.scopeQuestion(t, "docs/dev/")
		if _, err := e.svc.Answer(context.Background(), taskID, "2", Ref{}); err != nil {
			t.Fatal(err)
		}
		if d := cmp.Diff([]string{scopeBase}, e.task(t, taskID).AllowedPaths); d != "" {
			t.Errorf("allowed_paths (-want +got):\n%s", d)
		}
		if got := e.events(t, model.EventScopeWidened); len(got) != 0 {
			t.Errorf("scope_widened events %v, want none", got)
		}
	})

	t.Run("SC-3_a_scope_question_with_an_invalid_glob_is_not_stored", func(t *testing.T) {
		e := newEnv(t)
		_, err := e.svc.AskRun(context.Background(), model.OwnerQuestion{Cause: model.StopOther, TaskID: taskID, RunID: runID,
			Kind: model.QuestionScope, Question: "alpha: widen?", WidenPaths: []string{"../x"},
			Options: []model.Option{{Label: model.ScopeWiden}, {Label: "Split"}}})
		if !errors.Is(err, model.ErrInvalidQuestion) {
			t.Errorf("AskRun = %v, want %v", err, model.ErrInvalidQuestion)
		}
	})
}

// files returns n files each in a directory of its own, so none can be compacted.
func files(prefix string, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("%s%02d/f.go", prefix, i)
	}
	return out
}

// see SCENARIOS SC-10
func TestWidenCompacts(t *testing.T) {
	t.Run("SC-10_answering_widen_with_11_plus_11_entries_succeeds_with_a_compacted_list", func(t *testing.T) {
		e := newEnv(t)
		allowed := files("old", 9)
		allowed = append(allowed, "cmd/x.go", "cmd/x_test.go")
		e.setScope(t, allowed...)
		add := files("new", 9)
		add = append(add, "api/y.go", "api/y_test.go")
		e.scopeQuestion(t, add...)
		if _, err := e.svc.Answer(context.Background(), taskID, "1", Ref{}); err != nil {
			t.Fatal(err)
		}
		want := append(files("old", 9), "cmd/x*.go")
		want = append(want, files("new", 9)...)
		want = append(want, "api/y*.go")
		if d := cmp.Diff(want, e.task(t, taskID).AllowedPaths); d != "" {
			t.Errorf("allowed_paths (-want +got):\n%s", d)
		}
		if got := e.openOf(t, taskID); len(got) != 0 {
			t.Errorf("open questions %v, want none", got)
		}
	})

	t.Run("SC-10_the_project's_guard_paths_stay_exact", func(t *testing.T) {
		e := newEnv(t)
		e.svc.SetGuardPaths(func(project string) []string {
			if project != proj {
				return nil
			}
			return []string{"quality/**"}
		})
		e.setScope(t, files("old", 17)...)
		add := []string{"quality/a.yml", "quality/b.yml", "docs/x.md", "docs/y.md", "docs/z.md"}
		if err := e.svc.WidenScope(context.Background(), taskID, add, ""); err != nil {
			t.Fatal(err)
		}
		want := append(files("old", 17), "quality/a.yml", "quality/b.yml", "docs/*.md")
		if d := cmp.Diff(want, e.task(t, taskID).AllowedPaths); d != "" {
			t.Errorf("allowed_paths (-want +got):\n%s", d)
		}
	})

	t.Run("SC-10_a_widen_that_cannot_compact_under_the_cap_is_refused_and_changes_nothing", func(t *testing.T) {
		e := newEnv(t)
		e.setScope(t, files("old", 11)...)
		err := e.svc.WidenScope(context.Background(), taskID, files("new", 11), "")
		if !errors.Is(err, scope.ErrInvalid) {
			t.Errorf("WidenScope = %v, want %v", err, scope.ErrInvalid)
		}
		if d := cmp.Diff(files("old", 11), e.task(t, taskID).AllowedPaths); d != "" {
			t.Errorf("allowed_paths (-want +got):\n%s", d)
		}
	})
}

// see SCENARIOS SC-12
func TestWidenClosesScopeQuestion(t *testing.T) {
	t.Run("SC-12_a_widening_that_covers_every_path_closes_the_question_and_resumes_the_task", func(t *testing.T) {
		e := newEnv(t)
		e.setScope(t, scopeBase)
		qid := e.scopeQuestion(t, "docs/dev/", "cmd/fanin/x.go")
		if err := e.svc.WidenScope(context.Background(), taskID, []string{"docs/**", "cmd/fanin/x.go"}, ""); err != nil {
			t.Fatal(err)
		}
		q, err := e.st.Question(context.Background(), qid)
		if err != nil {
			t.Fatal(err)
		}
		if q.Answer != model.ScopeWiden || q.AnsweredBy != model.AnsweredByFanin {
			t.Errorf("question answer %q by %q, want %q by %q", q.Answer, q.AnsweredBy, model.ScopeWiden,
				model.AnsweredByFanin)
		}
		if got := e.state(t); got != model.TaskRunning {
			t.Errorf("task state = %s, want %s", got, model.TaskRunning)
		}
		if got := len(e.events(t, model.EventQuestionAnswered)); got != 1 {
			t.Errorf("question_answered events = %d, want 1", got)
		}
		if got := len(e.events(t, model.EventScopeWidened)); got != 1 {
			t.Errorf("scope_widened events = %d, want 1", got)
		}
	})

	t.Run("SC-12_a_widening_that_leaves_a_path_uncovered_keeps_the_question_open", func(t *testing.T) {
		e := newEnv(t)
		e.setScope(t, scopeBase)
		e.scopeQuestion(t, "docs/dev/", "cmd/fanin/x.go")
		if err := e.svc.WidenScope(context.Background(), taskID, []string{"docs/**"}, ""); err != nil {
			t.Fatal(err)
		}
		if got := len(e.openOf(t, taskID)); got != 1 {
			t.Errorf("open questions = %d, want 1", got)
		}
		if got := e.state(t); got != model.TaskNeedsOwner {
			t.Errorf("task state = %s, want %s", got, model.TaskNeedsOwner)
		}
	})
}

// see SCENARIOS SC-28
func TestScopeAnswerStands(t *testing.T) {
	ctx := context.Background()
	t.Run("SC-28_a_repeated_scope_question_is_answered_from_the_recorded_answer", func(t *testing.T) {
		e := newEnv(t)
		first := e.scopeQuestion(t, "playwright.config.ts")
		if _, err := e.svc.Answer(ctx, taskID, "2", Ref{}); err != nil {
			t.Fatal(err)
		}
		again, err := e.svc.AskRun(ctx, model.OwnerQuestion{Cause: model.StopOther, TaskID: taskID, RunID: runID, Kind: model.QuestionScope,
			Question: "alpha: widen again?", WidenPaths: []string{"playwright.config.ts"},
			Options: []model.Option{{Label: model.ScopeWiden}, {Label: "Split"}}})
		if err != nil {
			t.Fatal(err)
		}
		if again != first {
			t.Errorf("AskRun = %q, want the recorded question %q", again, first)
		}
		qs, err := e.st.TaskQuestions(ctx, taskID)
		if err != nil {
			t.Fatal(err)
		}
		if len(qs) != 1 || qs[0].Answer != "Split" {
			t.Errorf("questions = %+v, want the one answered \"Split\"", qs)
		}
	})
	t.Run("SC-28_a_widening_answer_does_not_stand_and_other_paths_are_asked", func(t *testing.T) {
		e := newEnv(t)
		e.scopeQuestion(t, "a/**")
		if _, err := e.svc.Answer(ctx, taskID, "2", Ref{}); err != nil {
			t.Fatal(err)
		}
		id := e.scopeQuestion(t, "b/**")
		if q, err := e.st.Question(ctx, id); err != nil || q.Answer != "" {
			t.Errorf("question for other paths = %+v %v, want it open", q, err)
		}
	})
}

func TestScopeAnswerUnreadable(t *testing.T) {
	t.Run("SC-28_an_unreadable_record_refuses_the_scope_question", func(t *testing.T) {
		e := newEnv(t)
		if err := e.st.Close(); err != nil {
			t.Fatal(err)
		}
		_, err := e.svc.AskRun(context.Background(), model.OwnerQuestion{Cause: model.StopOther, TaskID: taskID, RunID: runID,
			Kind: model.QuestionScope, Question: "alpha: widen?", WidenPaths: []string{"a/**"},
			Options: []model.Option{{Label: model.ScopeWiden}, {Label: "Split"}}})
		if err == nil || !strings.Contains(err.Error(), "recorded answers") {
			t.Errorf("AskRun = %v, want a recorded-answers read error", err)
		}
	})
}
