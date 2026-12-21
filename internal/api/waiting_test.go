package api

import (
	"context"
	"slices"
	"testing"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// seedWait creates the tasks of project alpha in order; each gets a run when running, gating or paused.
func seedWait(t *testing.T, e *env, tasks ...model.Task) {
	t.Helper()
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		for i, task := range tasks {
			state := task.State
			task.Project, task.Shape, task.State = projAlpha, model.ShapePR, ""
			if err := tx.CreateTask(ctx, task); err != nil {
				return err
			}
			switch state {
			case model.TaskRunning, model.TaskGating:
				if err := tx.SetTaskState(ctx, task.ID, model.TaskRunning, ""); err != nil {
					return err
				}
				if err := tx.CreateRun(ctx, model.Run{ID: model.RunID(task.ID + "-1"), TaskID: task.ID, Number: 1, Slot: i + 1,
					State: model.RunWorking, Branch: "feat/" + string(task.ID)}); err != nil {
					return err
				}
				if state == model.TaskGating {
					if err := tx.SetRunResult(ctx, model.RunID(task.ID+"-1"), model.Result{Kind: model.ResultDonePR, PR: 159}); err != nil {
						return err
					}
					if err := tx.SetTaskState(ctx, task.ID, model.TaskGating, ""); err != nil {
						return err
					}
				}
			}
		}
		return nil
	})
}

func waitingOf(t *testing.T, snap wire.Snapshot, id string) *wire.Waiting {
	t.Helper()
	for _, task := range snap.Tasks {
		if task.ID == id {
			return task.Waiting
		}
	}
	t.Fatalf("task %s is not in the snapshot", id)
	return nil
}

// see SCENARIOS UI-R15
func TestSnapshotWaitingReasons(t *testing.T) {
	gating := model.Task{ID: "a1", State: model.TaskGating}

	t.Run("UI-R15_a_task_behind_an_open_pr_names_it_and_the_project_says_why_nothing_starts", func(t *testing.T) {
		e := newEnvConfig(t, func(c *Config) { c.ProjectInfo = testProjectInfo })
		seedWait(t, e, gating, model.Task{ID: "a2"})
		snap := snapshot(t, e)
		w := waitingOf(t, snap, "a2")
		const text = "waits on open PR #159 of a1: one open PR per project"
		if w == nil || w.Kind != string(model.WaitActivePR) || w.Text != text || w.Short == "" {
			t.Fatalf("a2 waiting = %+v, want kind active_pr, text %q", w, text)
		}
		if want := "1 ready task waits, none starts: " + text; projectInfoOf(t, snap, projAlpha).WhyNothing != want {
			t.Errorf("why_nothing = %q, want %q", projectInfoOf(t, snap, projAlpha).WhyNothing, want)
		}
		if waitingOf(t, snap, "a1") != nil {
			t.Error("a gating task has no waiting reason")
		}
	})

	t.Run("UI-R15_a_chain_member_names_its_root", func(t *testing.T) {
		e := newEnvConfig(t, func(c *Config) { c.ProjectInfo = testProjectInfo })
		seedWait(t, e, gating, model.Task{ID: "a2"}, model.Task{ID: "a3", After: []model.TaskID{"a2"}})
		w := waitingOf(t, snapshot(t, e), "a3")
		const text = "waits for a2, which waits on open PR #159 of a1: one open PR per project"
		if w == nil || w.Kind != string(model.WaitPredecessor) || w.Root != "a2" || w.Text != text {
			t.Errorf("a3 waiting = %+v, want predecessor, root a2, text %q", w, text)
		}
	})

	t.Run("UI-R15_a_paused_project_says_so", func(t *testing.T) {
		e := newEnvConfig(t, func(c *Config) { c.ProjectInfo = testProjectInfo })
		seedWait(t, e, model.Task{ID: "a2"})
		e.tx(t, func(ctx context.Context, tx *store.Tx) error { _, err := tx.RequestPause(ctx, projAlpha); return err })
		snap := snapshot(t, e)
		if w := waitingOf(t, snap, "a2"); w == nil || w.Kind != string(model.WaitProjectPaused) {
			t.Errorf("a2 waiting = %+v, want project_paused", w)
		}
	})

	t.Run("UI-R15_a_hold_is_the_reason_of_a_ready_task", func(t *testing.T) {
		e := newEnvConfig(t, func(c *Config) { c.ProjectInfo = testProjectInfo })
		seedWait(t, e, model.Task{ID: "a2"})
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldStop, Reason: "base is red"})
			return err
		})
		if w := waitingOf(t, snapshot(t, e), "a2"); w == nil || w.Kind != string(model.WaitHold) {
			t.Errorf("a2 waiting = %+v, want hold", w)
		}
	})

	t.Run("UI-R15_busy_slots_are_the_reason_and_a_worker_silences_the_project_line", func(t *testing.T) {
		e := newEnvConfig(t, func(c *Config) { c.ProjectInfo = testProjectInfo })
		seedWait(t, e, model.Task{ID: "a1", State: model.TaskRunning}, model.Task{ID: "a2", State: model.TaskRunning},
			model.Task{ID: "a3"})
		snap := snapshot(t, e)
		w := waitingOf(t, snap, "a3")
		// the first running task holds the one open PR only once it reports one: slots decide here
		if w == nil || w.Kind != string(model.WaitSlotsBusy) {
			t.Errorf("a3 waiting = %+v, want slots_busy", w)
		}
		if got := projectInfoOf(t, snap, projAlpha).WhyNothing; got != "" {
			t.Errorf("why_nothing = %q, want none while workers run", got)
		}
	})

	t.Run("UI-R15_a_startable_task_has_no_reason", func(t *testing.T) {
		e := newEnvConfig(t, func(c *Config) { c.ProjectInfo = testProjectInfo })
		seedWait(t, e, model.Task{ID: "a2"})
		snap := snapshot(t, e)
		if w := waitingOf(t, snap, "a2"); w != nil {
			t.Errorf("a2 waiting = %+v, want none", w)
		}
		if got := projectInfoOf(t, snap, projAlpha).WhyNothing; got != "" {
			t.Errorf("why_nothing = %q, want none", got)
		}
	})
}

// see SCENARIOS FX-4
func TestLaneHoldersOf(t *testing.T) {
	tasks := []model.Task{
		{ID: "f1", Project: "p", State: model.TaskRunning, FixLane: true},
		{ID: "f2", Project: "p", State: model.TaskNeedsOwner, FixLane: true},
		{ID: "f3", Project: "p", State: model.TaskGating, FixLane: true, PR: 7},
		{ID: "f4", Project: "p", State: model.TaskQueued, FixLane: true},
	}
	occupants := map[string][]model.TaskID{"p": {"f1", "f2", "f3", "f4", "archived"}}
	t.Run("FX-4_open_unparked_occupants_hold_the_lane", func(t *testing.T) {
		got := laneHoldersOf(occupants, tasks, nil)["p"]
		want := []model.TaskID{"f1", "f3", "f4"}
		if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
			t.Errorf("holders = %v, want %v", got, want)
		}
	})
	t.Run("FX-4_a_merge_held_gating_occupant_holds_no_slot", func(t *testing.T) {
		holds := []model.Hold{{ID: "h1", Project: "p", Kind: model.HoldStop}}
		if !mergeHeld(holds, "p", "f3", 7) {
			t.Fatal("the stop hold does not stop the merge of f3")
		}
		got := laneHoldersOf(occupants, tasks, holds)["p"]
		if slices.Contains(got, "f3") || !slices.Contains(got, "f1") {
			t.Errorf("holders = %v, want f1 and no f3 while a hold stops its merge", got)
		}
	})
}
