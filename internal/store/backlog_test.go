package store

import (
	"context"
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

func taskState(t *testing.T, s *Store, id string) model.TaskState {
	t.Helper()
	got, err := s.Task(context.Background(), model.TaskID(id))
	if err != nil {
		t.Fatal(err)
	}
	return got.State
}

// see SCENARIOS CH-120
func TestBacklogPullStore(t *testing.T) {
	ctx := context.Background()
	t.Run("CH-120_the_backlog_read_returns_only_the_parked_tasks_of_the_project", func(t *testing.T) {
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

	t.Run("CH-120_the_move_queues_a_backlog_task_and_says_that_fanin_pulled_it", func(t *testing.T) {
		s, _ := newStore(t)
		parkTasks(t, s, "b1")
		moved, err := s.PullBacklog(ctx, "b1")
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

	t.Run("CH-120_a_task_that_left_the_backlog_is_not_moved", func(t *testing.T) {
		s, _ := newStore(t)
		parkTasks(t, s, "b1")
		createTasks(t, s, "q1")
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.SetTaskState(ctx, "b1", model.TaskCanceled, "dropped")
		})
		for id, want := range map[string]model.TaskState{"b1": model.TaskCanceled, "q1": model.TaskQueued} {
			moved, err := s.PullBacklog(ctx, model.TaskID(id))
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

	t.Run("CH-120_a_move_of_an_unknown_task_is_an_error", func(t *testing.T) {
		s, _ := newStore(t)
		if moved, err := s.PullBacklog(ctx, "nope"); err == nil || moved {
			t.Errorf("PullBacklog = %t, %v, want an error", moved, err)
		}
	})

	t.Run("CH-120_a_pulled_task_waits_until_its_first_run", func(t *testing.T) {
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
		if _, err := s.PullBacklog(ctx, "b1"); err != nil {
			t.Fatal(err)
		}
		if !waits() {
			t.Error("PulledWaiting = false while the pulled b1 is queued without a run, want true")
		}
		if got, err := s.PulledWaiting(ctx, projectB); err != nil || got {
			t.Errorf("PulledWaiting(%s) = %t, %v, want false", projectB, got, err)
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.CreateRun(ctx, model.Run{ID: "b1-run-1", TaskID: "b1", Number: 1, Slot: 1, Token: "t"})
		})
		if waits() {
			t.Error("PulledWaiting = true after the first run of b1, want false")
		}
	})

	t.Run("CH-119_only_an_activated_milestone_holds_the_backlog", func(t *testing.T) {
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

	t.Run("CH-120_a_closed_store_fails_every_read_and_the_move", func(t *testing.T) {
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
		if _, err := s.PullBacklog(ctx, "b1"); err == nil {
			t.Error("PullBacklog on a closed store = nil, want an error")
		}
	})
}
