package owner

import (
	"context"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/scope"
	"github.com/polandy/fanin/internal/store"
)

// see SCENARIOS SC-29
func TestAutoWidenOverNeverStartedHolder(t *testing.T) {
	files := []string{"docs/user/a.md"}
	const holder = model.TaskID("h1")
	tests := []struct {
		name string
		// seed builds h1 and what t1 and h1 wait on.
		seed      func(ctx context.Context, tx *store.Tx) error
		refusal   scope.Refusal
		wantAfter []model.TaskID
	}{
		{"SC-29_a_backlog_holder_without_a_run_waits_on_the_widened_task", func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: holder, Project: proj, Shape: model.ShapePR,
				State: model.TaskBacklog, AllowedPaths: files})
		}, "", []model.TaskID{taskID}},
		{"SC-29_a_holder_already_waiting_on_the_task_gains_no_second_wait", func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: holder, Project: proj, Shape: model.ShapePR,
				AllowedPaths: files, After: []model.TaskID{taskID}})
		}, "", []model.TaskID{taskID}},
		{"SC-29_a_holder_with_a_run_still_refuses", func(ctx context.Context, tx *store.Tx) error {
			if err := tx.CreateTask(ctx, model.Task{ID: holder, Project: proj, Shape: model.ShapePR,
				AllowedPaths: files}); err != nil {
				return err
			}
			return tx.CreateRun(ctx, model.Run{ID: "h1-run-1", TaskID: holder, Number: 1})
		}, scope.RefusedOtherTask, nil},
		{"SC-29_a_holder_the_task_waits_on_still_refuses", func(ctx context.Context, tx *store.Tx) error {
			if err := tx.CreateTask(ctx, model.Task{ID: holder, Project: proj, Shape: model.ShapePR,
				AllowedPaths: files}); err != nil {
				return err
			}
			return tx.SetTaskAfter(ctx, taskID, []model.TaskID{holder})
		}, scope.RefusedOtherTask, nil},
		{"SC-29_a_holder_with_a_pr_still_refuses", func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: holder, Project: proj, Shape: model.ShapePR,
				AllowedPaths: files, PR: 7})
		}, scope.RefusedOtherTask, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			ctx := t.Context()
			var refusal scope.Refusal
			if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
				if err := tc.seed(ctx, tx); err != nil {
					return err
				}
				var err error
				refusal, err = AutoWidenTx(ctx, tx, AutoWiden{Task: taskID, RunID: runID, Paths: files,
					Enabled: true, Why: "test"})
				return err
			}); err != nil {
				t.Fatal(err)
			}
			if refusal != tc.refusal {
				t.Errorf("refusal = %q, want %q", refusal, tc.refusal)
			}
			h, err := e.st.Task(ctx, holder)
			if err != nil {
				t.Fatal(err)
			}
			if d := cmp.Diff(tc.wantAfter, h.After); d != "" {
				t.Errorf("h1 after (-want +got):\n%s", d)
			}
			if d := cmp.Diff(files, h.AllowedPaths); d != "" {
				t.Errorf("h1 allowed_paths (-want +got):\n%s", d)
			}
		})
	}
}

// see SCENARIOS SC-41, SC-42, SC-44
func TestAutoWidenStartedHolder(t *testing.T) {
	pause := func(ctx context.Context, tx *store.Tx) error {
		return tx.CreateTask(ctx, model.Task{ID: "p1", Project: proj, Shape: model.ShapePR, State: model.TaskPaused,
			AllowedPaths: []string{"internal/**"}})
	}
	tests := []struct {
		name  string
		diffs map[model.TaskID][]string
		seed  func(context.Context, *store.Tx) error
		want  scope.Refusal
	}{
		{"SC-41_a_glob_the_holder_never_used", map[model.TaskID][]string{"h1": nil}, nil, ""},
		{"SC-41_without_diffs_a_glob_holds_as_before", nil, nil, scope.RefusedOtherTask},
		{"SC-41_a_paused_task_that_never_started_holds_by_its_glob", map[model.TaskID][]string{"h1": nil}, pause,
			scope.RefusedOtherTask},
		{"SC-42_a_changed_file", map[model.TaskID][]string{"h1": {heldAPI}}, nil, scope.RefusedOtherTask},
		{"SC-44_a_holder_without_a_read_diff", map[model.TaskID][]string{}, nil, scope.RefusedUnreadable},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := newCompanionEnv(t, "internal/api/")
			if tc.seed != nil {
				e.tx(tc.seed)
			}
			w := request(heldAPI)
			w.Diffs = tc.diffs
			e.want(w, tc.want)
			ds, err := e.st.TaskDecisions(t.Context(), taskID)
			if err != nil {
				t.Fatal(err)
			}
			if tc.want != "" {
				if len(ds) != 0 {
					t.Errorf("decisions = %+v, want none", ds)
				}
				return
			}
			if len(ds) != 1 || !strings.Contains(ds[0].Why, "only a glob of another started task covers "+heldAPI) {
				t.Errorf("decisions = %+v, want one naming the glob over %s", ds, heldAPI)
			}
		})
	}
}
