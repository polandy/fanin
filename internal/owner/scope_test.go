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

// Paths the scope tests add.
const (
	scopeCmd    = "cmd/"
	scopeFanind = "cmd/fanind/"
	scopeDocs   = "docs/**"
)

// scoped gives t1 the allowed paths.
func (e *env) scoped(t *testing.T, paths ...string) {
	t.Helper()
	if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		return tx.SetTaskAllowedPaths(ctx, taskID, paths)
	}); err != nil {
		t.Fatal(err)
	}
}

func TestWidenScope(t *testing.T) {
	ctx := context.Background()
	t.Run("OA-50_new_paths_are_added_after_the_old_ones_and_logged", func(t *testing.T) {
		e := newEnv(t)
		e.scoped(t, "internal/gate/", scopeDocs)
		added, err := e.svc.WidenScope(ctx, taskID, []string{scopeFanind, scopeDocs, scopeFanind})
		if err != nil {
			t.Fatal(err)
		}
		if d := cmp.Diff([]string{scopeFanind}, added); d != "" {
			t.Errorf("added (-want +got):\n%s", d)
		}
		want := []string{"internal/gate/", scopeDocs, scopeFanind}
		if d := cmp.Diff(want, e.task(t, taskID).AllowedPaths); d != "" {
			t.Errorf("allowed_paths (-want +got):\n%s", d)
		}
		if d := cmp.Diff([]string{ScopeDetail + scopeFanind}, e.events(t, model.EventTaskScopeWidened)); d != "" {
			t.Errorf("task_scope_widened events (-want +got):\n%s", d)
		}
	})
	t.Run("OA-50_paths_already_in_scope_change_and_log_nothing", func(t *testing.T) {
		e := newEnv(t)
		e.scoped(t, scopeDocs)
		before := e.task(t, taskID)
		added, err := e.svc.WidenScope(ctx, taskID, []string{scopeDocs})
		if err != nil || len(added) != 0 {
			t.Fatalf("WidenScope = %v, %v; want nothing added", added, err)
		}
		if got := e.task(t, taskID); got.Revision != before.Revision {
			t.Errorf("revision %d, want %d unchanged", got.Revision, before.Revision)
		}
		if got := e.events(t, model.EventTaskScopeWidened); len(got) != 0 {
			t.Errorf("events %v, want none", got)
		}
	})
	for _, state := range []model.TaskState{model.TaskQueued, model.TaskPaused, model.TaskFailed} {
		t.Run("OA-50_a_"+string(state)+"_task_takes_new_paths", func(t *testing.T) {
			e := newEnv(t)
			e.scoped(t, scopeDocs)
			switch state {
			case model.TaskQueued:
				e.to(t, "", model.TaskQueued)
			case model.TaskPaused:
				e.to(t, "", model.TaskPaused)
			case model.TaskFailed:
				e.to(t, "", model.TaskFailed)
			}
			if _, err := e.svc.WidenScope(ctx, taskID, []string{scopeCmd}); err != nil {
				t.Fatal(err)
			}
			if d := cmp.Diff([]string{scopeDocs, scopeCmd}, e.task(t, taskID).AllowedPaths); d != "" {
				t.Errorf("allowed_paths (-want +got):\n%s", d)
			}
		})
	}
	for _, tc := range []struct {
		name   string
		states []model.TaskState
		paths  []string
		id     model.TaskID
		want   error
	}{
		{"OA-50_a_done_task_is_refused", []model.TaskState{model.TaskDone}, []string{scopeCmd}, taskID, ErrScopeClosed},
		{"OA-50_a_canceled_task_is_refused", []model.TaskState{model.TaskCanceled}, []string{scopeCmd}, taskID,
			ErrScopeClosed},
		{"OA-50_an_unknown_task_is_not_found", nil, []string{scopeCmd}, unknown, store.ErrNotFound},
		{"OA-50_no_paths_is_refused", nil, nil, taskID, scope.ErrInvalid},
		{"OA-50_an_invalid_path_is_refused", nil, []string{"../x"}, taskID, scope.ErrInvalid},
		{"OA-50_over_the_cap_is_refused", nil, manyPaths(scope.MaxPaths), taskID, scope.ErrInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.scoped(t, scopeDocs)
			if len(tc.states) > 0 {
				e.to(t, "", tc.states...)
			}
			if _, err := e.svc.WidenScope(ctx, tc.id, tc.paths); !errors.Is(err, tc.want) {
				t.Errorf("WidenScope = %v, want %v", err, tc.want)
			}
			if d := cmp.Diff([]string{scopeDocs}, e.task(t, taskID).AllowedPaths); d != "" {
				t.Errorf("allowed_paths (-want +got):\n%s", d)
			}
			if got := e.events(t, model.EventTaskScopeWidened); len(got) != 0 {
				t.Errorf("events %v, want none", got)
			}
		})
	}
	t.Run("OA-50_a_task_without_a_scope_stays_unscoped", func(t *testing.T) {
		e := newEnv(t)
		if _, err := e.svc.WidenScope(ctx, taskID, []string{scopeCmd}); !errors.Is(err, ErrNoScope) {
			t.Errorf("WidenScope = %v, want %v", err, ErrNoScope)
		}
		if got := e.task(t, taskID).AllowedPaths; len(got) != 0 {
			t.Errorf("allowed_paths %v, want none", got)
		}
	})
}

func manyPaths(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = "dir" + string(rune('a'+i)) + "/"
	}
	return out
}
