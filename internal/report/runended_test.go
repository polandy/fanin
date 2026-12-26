package report

import (
	"context"
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// TestRunEnded covers SCENARIOS VF-64: a run is over for its verify when its state is final or its task merged or
// ended; a live run is not, and an unknown run is an error, never an answer.
func TestRunEnded(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name       string
		run        model.RunID
		runState   model.RunState
		taskPath   []model.TaskState
		wantReason string
	}{
		{name: "VF-64_a_working_run_is_live", run: "r2"},
		{name: "VF-64_a_reported_run_of_a_gating_task_is_live", run: "r2", runState: model.RunReported,
			taskPath: []model.TaskState{model.TaskRunning, model.TaskGating}},
		{name: "VF-64_a_rolled_over_run_ended", run: "r1", wantReason: "run rolled_over"},
		{name: "VF-64_a_failed_run_ended", run: "r2", runState: model.RunFailed, wantReason: "run failed"},
		{name: "VF-64_a_merged_task_ends_its_run", run: "r2", runState: model.RunReported,
			taskPath:   []model.TaskState{model.TaskRunning, model.TaskGating, model.TaskPostMerge},
			wantReason: "task post_merge"},
		{name: "VF-64_a_canceled_task_ends_its_run", run: "r2", taskPath: []model.TaskState{model.TaskCanceled},
			wantReason: "run canceled"},
		{name: "VF-64_a_failed_task_ends_its_reported_run", run: "r2", runState: model.RunReported,
			taskPath:   []model.TaskState{model.TaskRunning, model.TaskGating, model.TaskFailed},
			wantReason: "task failed"},
		{name: "VF-64_a_done_task_ends_its_reported_run", run: "r2", runState: model.RunReported,
			taskPath: []model.TaskState{model.TaskRunning, model.TaskDone}, wantReason: "run canceled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
				if tc.runState != "" {
					if err := tx.SetRunState(ctx, "r2", tc.runState, "test"); err != nil {
						return err
					}
				}
				for _, s := range tc.taskPath {
					if err := tx.SetTaskState(ctx, "t1", s, "test"); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			reason, ended, err := e.svc.RunEnded(ctx, tc.run)
			if err != nil || reason != tc.wantReason || ended != (tc.wantReason != "") {
				t.Errorf("RunEnded = %q, %v, %v; want %q", reason, ended, err, tc.wantReason)
			}
		})
	}

	t.Run("VF-64_an_unknown_run_is_an_error", func(t *testing.T) {
		e := newEnv(t)
		if _, ended, err := e.svc.RunEnded(ctx, "nope"); !errors.Is(err, store.ErrNotFound) || ended {
			t.Errorf("RunEnded = %v, %v; want store.ErrNotFound, not ended", ended, err)
		}
	})
}
