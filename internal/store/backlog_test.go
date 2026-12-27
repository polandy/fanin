package store

import (
	"context"
	"fmt"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// parkTasks creates ids as backlog tasks of project.
func parkTasks(t *testing.T, s *Store, ids ...string) {
	t.Helper()
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		for _, id := range ids {
			parked := task(id)
			parked.State = model.TaskBacklog
			if err := tx.CreateTask(ctx, parked); err != nil {
				return err
			}
		}
		return nil
	})
}

// anyTask is a pull rule that accepts every task.
func anyTask(model.Task) bool { return true }

func taskState(t *testing.T, s *Store, id string) model.TaskState {
	t.Helper()
	got, err := s.Task(context.Background(), model.TaskID(id))
	if err != nil {
		t.Fatal(err)
	}
	return got.State
}

// see SCENARIOS CH-123
func TestBacklogPullStore(t *testing.T) {
	ctx := context.Background()
	t.Run("CH-123_the_backlog_read_returns_only_the_parked_tasks_of_the_project", func(t *testing.T) {
		s, _ := newStore(t)
		parkTasks(t, s, "b1", "b2")
		createTasks(t, s, "q1")
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			other := task("o1")
			other.Project, other.State = projectB, model.TaskBacklog
			return tx.CreateTask(ctx, other)
		})
		got, err := s.Backlog(ctx, project)
		if err != nil {
			t.Fatal(err)
		}
		var ids []model.TaskID
		for _, b := range got {
			ids = append(ids, b.ID)
		}
		if want := []model.TaskID{"b1", "b2"}; !cmp.Equal(ids, want) {
			t.Errorf("Backlog = %v, want %v", ids, want)
		}
	})

	t.Run("CH-123_the_move_queues_a_backlog_task_and_says_that_fanin_pulled_it", func(t *testing.T) {
		s, _ := newStore(t)
		parkTasks(t, s, "b1")
		moved, err := s.PullBacklog(ctx, "b1", anyTask)
		if err != nil || !moved {
			t.Fatalf("PullBacklog = %t, %v, want moved", moved, err)
		}
		if got := taskState(t, s, "b1"); got != model.TaskQueued {
			t.Errorf("state = %s, want %s", got, model.TaskQueued)
		}
		ev, err := s.LastTaskEvent(ctx, "b1", model.EventTaskState)
		if err != nil || ev.Detail != BacklogPullDetail {
			t.Errorf("task_state = %q, %v, want %q", ev.Detail, err, BacklogPullDetail)
		}
	})

	t.Run("CH-123_a_task_that_left_the_backlog_is_not_moved", func(t *testing.T) {
		s, _ := newStore(t)
		parkTasks(t, s, "b1")
		createTasks(t, s, "q1")
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.SetTaskState(ctx, "b1", model.TaskCanceled, "dropped")
		})
		for id, want := range map[string]model.TaskState{"b1": model.TaskCanceled, "q1": model.TaskQueued} {
			moved, err := s.PullBacklog(ctx, model.TaskID(id), anyTask)
			if err != nil || moved {
				t.Errorf("PullBacklog(%s) = %t, %v, want not moved and no error", id, moved, err)
			}
			if got := taskState(t, s, id); got != want {
				t.Errorf("state of %s = %s, want %s", id, got, want)
			}
		}
		if evs, err := s.TaskEventsOfType(ctx, "q1", model.EventTaskState); err != nil || len(evs) != 0 {
			t.Errorf("task_state events of q1 = %d, %v, want none", len(evs), err)
		}
	})

	t.Run("CH-123_a_move_of_an_unknown_task_is_an_error", func(t *testing.T) {
		s, _ := newStore(t)
		if moved, err := s.PullBacklog(ctx, "nope", anyTask); err == nil || moved {
			t.Errorf("PullBacklog = %t, %v, want an error", moved, err)
		}
	})

	t.Run("CH-123_a_pulled_task_waits_until_its_first_run", func(t *testing.T) {
		s, _ := newStore(t)
		parkTasks(t, s, "b1", "b2")
		createTasks(t, s, "q1")
		waits := func() bool {
			t.Helper()
			got, err := s.PulledWaiting(ctx, project)
			if err != nil {
				t.Fatal(err)
			}
			return got
		}
		if waits() {
			t.Error("PulledWaiting = true before any pull, want false")
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.SetTaskState(ctx, "b2", model.TaskQueued, "promoted from the backlog by the owner")
		})
		if waits() {
			t.Error("PulledWaiting = true for a task the owner promoted, want false")
		}
		if _, err := s.PullBacklog(ctx, "b1", anyTask); err != nil {
			t.Fatal(err)
		}
		if !waits() {
			t.Error("PulledWaiting = false while the pulled b1 is queued without a run, want true")
		}
		if got, err := s.PulledWaiting(ctx, projectB); err != nil || got {
			t.Errorf("PulledWaiting(%s) = %t, %v, want false", projectB, got, err)
		}
		run := func(n int, to model.RunState) {
			t.Helper()
			id := model.RunID(fmt.Sprintf("b1-run-%d", n))
			mustTx(t, s, func(ctx context.Context, tx *Tx) error {
				if err := tx.SetTaskState(ctx, "b1", model.TaskRunning, "started"); err != nil {
					return err
				}
				if err := tx.CreateRun(ctx, model.Run{ID: id, TaskID: "b1", Number: n, Slot: 1, Token: "t",
					State: model.RunStarting}); err != nil {
					return err
				}
				return tx.SetRunState(ctx, id, to, "")
			})
		}
		run(1, model.RunFailed)
		if waits() {
			t.Error("PulledWaiting = true while b1 is running, want false")
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.SetTaskState(ctx, "b1", model.TaskQueued, "spawn met a network outage")
		})
		if !waits() {
			t.Error("PulledWaiting = false for b1 queued again after a failed start, want true")
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.SetTaskState(ctx, "b1", model.TaskRunning, "started"); err != nil {
				return err
			}
			return tx.SetTaskState(ctx, "b1", model.TaskFailed, "refused")
		})
		if !waits() {
			t.Error("PulledWaiting = false for b1 failed before any run worked, want true")
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.SetTaskState(ctx, "b1", model.TaskQueued, "retried by the owner")
		})
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.SetTaskState(ctx, "b1", model.TaskPaused, "env_broken: the setup failed")
		})
		if !waits() {
			t.Error("PulledWaiting = false for b1 paused before any run worked, want true")
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.SetTaskState(ctx, "b1", model.TaskRunning, "started"); err != nil {
				return err
			}
			return tx.SetTaskState(ctx, "b1", model.TaskNeedsOwner, "the start needs the owner")
		})
		if !waits() {
			t.Error("PulledWaiting = false for b1 with the owner before any run worked, want true")
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.SetTaskState(ctx, "b1", model.TaskQueued, "answered by the owner")
		})
		run(2, model.RunWorking)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.SetTaskState(ctx, "b1", model.TaskFailed, "the worker gave up")
		})
		if waits() {
			t.Error("PulledWaiting = true for b1 failed after a run that worked, want false")
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.SetRunState(ctx, "b1-run-2", model.RunFailed, ""); err != nil {
				return err
			}
			if err := tx.SetTaskState(ctx, "b1", model.TaskQueued, "retried by the owner"); err != nil {
				return err
			}
			return tx.SetTaskState(ctx, "b1", model.TaskBacklog, "parked again")
		})
		if _, err := s.PullBacklog(ctx, "b1", anyTask); err != nil {
			t.Fatal(err)
		}
		if !waits() {
			t.Error("PulledWaiting = false for b1 pulled again after a run that worked before the pull, want true")
		}
		run(3, model.RunWorking)
		if waits() {
			t.Error("PulledWaiting = true for b1 running after the second pull, want false")
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.SetTaskState(ctx, "b1", model.TaskFailed, "the worker gave up")
		})
		if waits() {
			t.Error("PulledWaiting = true for b1 failed after a run that worked since the second pull, want false")
		}
	})

	t.Run("CH-123_the_move_applies_the_rule_and_the_open_milestone_to_the_row_it_reads", func(t *testing.T) {
		s, _ := newStore(t)
		parkTasks(t, s, "b1")
		m := createMilestone(t, s, project, "search")
		stays := func(why string, pulls func(model.Task) bool) {
			t.Helper()
			if moved, err := s.PullBacklog(ctx, "b1", pulls); err != nil || moved {
				t.Errorf("PullBacklog %s = %t, %v, want not moved and no error", why, moved, err)
			}
			if got := taskState(t, s, "b1"); got != model.TaskBacklog {
				t.Errorf("state %s = %s, want %s", why, got, model.TaskBacklog)
			}
		}
		stays("of a row the rule refuses", func(got model.Task) bool { return got.Title != "title b1" })
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.SetMilestoneState(ctx, m.ID, model.MilestoneActive, "go")
		})
		stays("behind an open milestone", anyTask)
		if evs, err := s.TaskEventsOfType(ctx, "b1", model.EventTaskState); err != nil || len(evs) != 0 {
			t.Errorf("task_state events of b1 = %d, %v, want none", len(evs), err)
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.SetMilestoneState(ctx, m.ID, model.MilestoneClosed, "closed")
		})
		if moved, err := s.PullBacklog(ctx, "b1", anyTask); err != nil || !moved {
			t.Errorf("PullBacklog after the milestone closed = %t, %v, want moved", moved, err)
		}
	})

	t.Run("CH-122_only_an_activated_milestone_holds_the_backlog", func(t *testing.T) {
		s, _ := newStore(t)
		m := createMilestone(t, s, project, "search")
		open := func() bool {
			t.Helper()
			got, err := s.MilestoneOpen(ctx, project)
			if err != nil {
				t.Fatal(err)
			}
			return got
		}
		if open() {
			t.Error("MilestoneOpen = true for a planned milestone, want false")
		}
		for _, st := range []model.MilestoneState{model.MilestoneActive, model.MilestoneAccepting, model.MilestoneAccepted} {
			mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.SetMilestoneState(ctx, m.ID, st, "next") })
			if !open() {
				t.Errorf("MilestoneOpen = false for a milestone that is %s, want true", st)
			}
			if got, err := s.MilestoneOpen(ctx, projectB); err != nil || got {
				t.Errorf("MilestoneOpen(%s) = %t, %v, want false", projectB, got, err)
			}
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.SetMilestoneState(ctx, m.ID, model.MilestoneClosed, "closed")
		})
		if open() {
			t.Error("MilestoneOpen = true for a closed milestone, want false")
		}
	})

	t.Run("CH-123_a_closed_store_fails_every_read_and_the_move", func(t *testing.T) {
		s, _ := newStore(t)
		parkTasks(t, s, "b1")
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Backlog(ctx, project); err == nil {
			t.Error("Backlog on a closed store = nil, want an error")
		}
		if _, err := s.PulledWaiting(ctx, project); err == nil {
			t.Error("PulledWaiting on a closed store = nil, want an error")
		}
		if _, err := s.MilestoneOpen(ctx, project); err == nil {
			t.Error("MilestoneOpen on a closed store = nil, want an error")
		}
		if _, err := s.PullBacklog(ctx, "b1", anyTask); err == nil {
			t.Error("PullBacklog on a closed store = nil, want an error")
		}
	})
}
