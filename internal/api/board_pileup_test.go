package api

import (
	"context"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

func TestBoardPileUp(t *testing.T) {
	fill := func(t *testing.T, e *env) {
		t.Helper()
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			for _, task := range []model.Task{
				{ID: "a0", Title: "merged"},
				{ID: "a1", Title: "holds the PR"},
				{ID: "a2", Title: "new work"},
				{ID: "a3", Title: "takes over", PR: 7},
				{ID: "a4", Title: "stacked", After: []model.TaskID{"a0"}},
			} {
				task.Project, task.Shape = projAlpha, model.ShapePR
				if err := tx.CreateTask(ctx, task); err != nil {
					return err
				}
			}
			for _, st := range []model.TaskState{model.TaskRunning, model.TaskGating, model.TaskDone} {
				if err := tx.SetTaskState(ctx, "a0", st, ""); err != nil {
					return err
				}
			}
			for _, st := range []model.TaskState{model.TaskRunning, model.TaskGating} {
				if err := tx.SetTaskState(ctx, "a1", st, ""); err != nil {
					return err
				}
			}
			if err := tx.CreateRun(ctx, model.Run{ID: "a1-1", TaskID: "a1", Number: 1, Slot: 1, Branch: branchA1,
				State: model.RunWorking}); err != nil {
				return err
			}
			return tx.SetRunResult(ctx, "a1-1", model.Result{Kind: model.ResultDonePR, PR: 7, Branch: branchA1})
		})
	}
	next := func(t *testing.T, b wire.BoardProject, id string) wire.BoardTask {
		t.Helper()
		i := slices.IndexFunc(b.Next, func(x wire.BoardTask) bool { return x.ID == id })
		if i < 0 {
			t.Fatalf("next has no %s: %+v", id, b.Next)
		}
		return b.Next[i]
	}

	t.Run("CH-8_a_queued_task_behind_an_open_pr_says_why_it_waits", func(t *testing.T) {
		e := newFleetEnv(t, nil)
		fill(t, e)
		b := boardOf(t, snapshot(t, e), projAlpha)
		got := next(t, b, "a2")
		want := wire.BoardTask{ID: "a2", Title: "new work", State: string(model.TaskQueued), Shape: string(model.ShapePR),
			UpdatedAt: got.UpdatedAt, Blocked: true, Reason: "waits (active PR #7 of a1)", ReasonClass: "self",
			WaitKind: string(model.WaitPlanned), WaitOn: "PR #7 of a1"}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("a2 (-want +got):\n%s", diff)
		}
	})

	t.Run("CH-8_a_task_that_continues_the_pr_is_not_capped_but_a_chain_task_waits", func(t *testing.T) {
		e := newFleetEnv(t, nil)
		fill(t, e)
		b := boardOf(t, snapshot(t, e), projAlpha)
		if got := next(t, b, "a3"); got.Reason != "" || got.Blocked {
			t.Errorf("a3 = %+v, want no reason: it continues PR #7", got)
		}
		if got := next(t, b, "a4"); got.Reason != "waits (active PR #7 of a1)" {
			t.Errorf("a4 = %+v, want the wait reason: a chain task is counted like any other", got)
		}
	})
}
