package owner

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/scope"
	"github.com/polandy/fanin/internal/store"
)

// docsAll and scopeBase are the globs the widen tests use.
const (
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
		{"SC-3_an_unknown_task_is_not_found", []string{"docs/"}, unknown, store.ErrNotFound},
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
		if err := e.svc.WidenScope(context.Background(), taskID, []string{"docs/"}, ""); !errors.Is(err, ErrScopeClosed) {
			t.Errorf("WidenScope = %v, want %v", err, ErrScopeClosed)
		}
	})
}

// scopeQuestion asks the scope question of task t1 with the worker's named globs.
func (e *env) scopeQuestion(t *testing.T, globs ...string) string {
	t.Helper()
	return e.askRun(t, model.OwnerQuestion{TaskID: taskID, RunID: runID, Kind: model.QuestionScope,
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
		_, err := e.svc.AskRun(context.Background(), model.OwnerQuestion{TaskID: taskID, RunID: runID,
			Kind: model.QuestionScope, Question: "alpha: widen?", WidenPaths: []string{"../x"},
			Options: []model.Option{{Label: model.ScopeWiden}, {Label: "Split"}}})
		if !errors.Is(err, model.ErrInvalidQuestion) {
			t.Errorf("AskRun = %v, want %v", err, model.ErrInvalidQuestion)
		}
	})
}
