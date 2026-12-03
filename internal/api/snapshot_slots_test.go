package api

import (
	"context"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const branchA1 = "feat/a1"

// see SCENARIOS CH-12
func TestSnapshotSlotsApartFromPRLane(t *testing.T) {
	t.Run("CH-12_project_info_counts_slots_and_the_PR_lane_apart", func(t *testing.T) {
		e := newFleetEnv(t, nil)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			for _, task := range []model.Task{{ID: "a1", Title: "holds a PR"}, {ID: "a2", Title: "holds a slot"}} {
				task.Project, task.Shape = projAlpha, model.ShapePR
				if err := tx.CreateTask(ctx, task); err != nil {
					return err
				}
			}
			for _, st := range []model.TaskState{model.TaskRunning, model.TaskGating} {
				if err := tx.SetTaskState(ctx, "a1", st, ""); err != nil {
					return err
				}
			}
			if err := tx.SetTaskState(ctx, "a2", model.TaskRunning, ""); err != nil {
				return err
			}
			for i, id := range []model.TaskID{"a1", "a2"} {
				run := model.RunID(id + "-1")
				if err := tx.CreateRun(ctx, model.Run{ID: run, TaskID: id, Number: 1, Slot: i + 1, State: model.RunWorking,
					Branch: "feat/" + string(id)}); err != nil {
					return err
				}
			}
			return tx.SetRunResult(ctx, "a1-1", model.Result{Kind: model.ResultDonePR, PR: 7, Branch: branchA1})
		})
		got := projectInfoOf(t, snapshot(t, e), projAlpha)
		if got.SlotsUsed != 1 || got.ActivePRs != 1 || got.ParkedPRs != 0 {
			t.Errorf("slots_used=%d active_prs=%d parked_prs=%d, want 1, 1, 0: the gating PR holds a lane place, not a slot",
				got.SlotsUsed, got.ActivePRs, got.ParkedPRs)
		}
	})
}
