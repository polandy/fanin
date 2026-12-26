package owner

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/store"
)

const (
	replID    = model.TaskID("t5")
	cancelWhy = "superseded"
)

// queue creates the queued tasks of proj, each with its after.
func (e *env) queue(t *testing.T, tasks map[model.TaskID][]model.TaskID) {
	t.Helper()
	if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		for _, id := range []model.TaskID{"t2", "t3", "t4", replID} {
			after, ok := tasks[id]
			if !ok {
				continue
			}
			if err := tx.CreateTask(ctx, model.Task{ID: id, Project: proj, Title: string(id), Shape: model.ShapePR,
				After: after}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestCancelReplacement(t *testing.T) {
	t.Run("OA-22_the_waits_on_the_canceled_task_move_to_the_replacement", func(t *testing.T) {
		e := newEnv(t)
		e.queue(t, map[model.TaskID][]model.TaskID{
			"t2": {taskID}, "t3": {taskID, replID}, "t4": {"t2"}, replID: nil,
		})
		if err := e.svc.Cancel(context.Background(), taskID, replID, cancelWhy); err != nil {
			t.Fatal(err)
		}
		for id, want := range map[model.TaskID][]model.TaskID{"t2": {replID}, "t3": {replID}, "t4": {"t2"}} {
			if d := cmp.Diff(want, e.task(t, id).After); d != "" {
				t.Errorf("after of %s (-want +got):\n%s", id, d)
			}
		}
		want := []string{cancelWhy + ReplacedDetail + "t5 for t2, t3"}
		if d := cmp.Diff(want, e.events(t, model.EventTaskCancelled)); d != "" {
			t.Errorf("task_cancelled events (-want +got):\n%s", d)
		}
		for _, id := range []model.TaskID{"t2", "t3"} {
			if qs := e.openOf(t, id); len(qs) != 0 {
				t.Errorf("open questions of %s = %v, want none", id, qs)
			}
		}
	})
	t.Run("OA-22_a_trimmed_replacement_without_dependents_only_cancels", func(t *testing.T) {
		e := newEnv(t)
		e.queue(t, map[model.TaskID][]model.TaskID{replID: nil})
		if err := e.svc.Cancel(context.Background(), taskID, " "+replID+" ", ""); err != nil {
			t.Fatal(err)
		}
		want := []string{DefaultCancelReason + ReplacedDetail + "t5"}
		if d := cmp.Diff(want, e.events(t, model.EventTaskCancelled)); d != "" {
			t.Errorf("task_cancelled events (-want +got):\n%s", d)
		}
	})
	for _, tc := range []struct {
		name  string
		tasks map[model.TaskID][]model.TaskID
		repl  model.TaskID
	}{
		{"OA-22_a_replacement_that_waits_on_a_dependent_is_a_cycle",
			map[model.TaskID][]model.TaskID{"t2": {taskID}, "t3": {"t2"}, replID: {"t3"}}, replID},
		{"OA-22_a_replacement_that_waits_on_the_canceled_task_is_a_cycle",
			map[model.TaskID][]model.TaskID{"t2": {taskID}, replID: {taskID}}, replID},
		{"OA-22_the_task_itself_is_no_replacement", nil, taskID},
		{"OA-22_an_unknown_replacement", nil, unknown},
		{"OA-22_a_replacement_of_another_project", map[model.TaskID][]model.TaskID{}, "other-1"},
		{"OA-22_a_canceled_replacement", map[model.TaskID][]model.TaskID{replID: nil}, "t-dead"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.queue(t, tc.tasks)
			if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
				if err := tx.CreateTask(ctx, model.Task{ID: "other-1", Project: "other", Title: "x",
					Shape: model.ShapePR}); err != nil {
					return err
				}
				if err := tx.CreateTask(ctx, model.Task{ID: "t-dead", Project: proj, Title: "x",
					Shape: model.ShapePR}); err != nil {
					return err
				}
				return tx.SetTaskState(ctx, "t-dead", model.TaskCanceled, "")
			}); err != nil {
				t.Fatal(err)
			}
			err := e.svc.Cancel(context.Background(), taskID, tc.repl, cancelWhy)
			if !errors.Is(err, ErrBadReplacement) {
				t.Fatalf("Cancel = %v, want ErrBadReplacement", err)
			}
			if got := e.state(t); got != model.TaskRunning {
				t.Errorf("task state = %s, want it left %s", got, model.TaskRunning)
			}
			if got := e.events(t, model.EventTaskCancelled); len(got) != 0 {
				t.Errorf("task_cancelled events %v, want none", got)
			}
			for id, want := range tc.tasks {
				if d := cmp.Diff(want, e.task(t, id).After, cmpEmpty); d != "" {
					t.Errorf("after of %s (-want +got):\n%s", id, d)
				}
			}
		})
	}
}

// cmpEmpty treats a nil and an empty after list as equal.
var cmpEmpty = cmp.Comparer(func(a, b []model.TaskID) bool { return len(a) == 0 && len(b) == 0 || cmp.Equal(a, b) })

// releasedDecisions returns the open decision records of task id.
func (e *env) releasedDecisions(t *testing.T, id model.TaskID) []model.Decision {
	t.Helper()
	ds, err := e.st.Decisions(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	var out []model.Decision
	for _, d := range ds {
		if d.TaskID == id {
			out = append(out, d)
		}
	}
	return out
}

func TestCancelDeadDependency(t *testing.T) {
	t.Run("OA-22_a_dependent_drops_the_wait_at_once_with_one_decision_and_no_question", func(t *testing.T) {
		e := newEnv(t)
		fn := &fakeNotifier{}
		e.svc.SetNotifier(notify.Questions{N: fn})
		e.dependent(t)
		if err := e.svc.Cancel(context.Background(), taskID, "", cancelWhy); err != nil {
			t.Fatal(err)
		}
		if qs := e.openOf(t, nextID); len(qs) != 0 {
			t.Errorf("open questions of t2 = %v, want none", qs)
		}
		if got := e.task(t, nextID).After; len(got) != 0 {
			t.Errorf("t2 after = %v, want none", got)
		}
		if got := e.task(t, nextID).State; got != model.TaskQueued {
			t.Errorf("t2 state = %s, want queued", got)
		}
		ds := e.releasedDecisions(t, nextID)
		if len(ds) != 1 {
			t.Fatalf("decisions of t2 = %+v, want one", ds)
		}
		if got := ds[0].Options[ds[0].Chosen].Label; got != StuckRelease || ds[0].Why != ReleaseDecisionWhy {
			t.Errorf("decision = %+v, want chosen %q why %q", ds[0], StuckRelease, ReleaseDecisionWhy)
		}
		if ds[0].DecidedBy != model.ActorFanind {
			t.Errorf("decided by %q, want %q", ds[0].DecidedBy, model.ActorFanind)
		}
		if evs := e.events(t, model.EventTaskReleased); len(evs) != 1 {
			t.Errorf("task_released events = %v, want one", evs)
		}
		if len(fn.got) != 0 {
			t.Errorf("notes = %+v, want none", fn.got)
		}
	})
	t.Run("OA-22_a_dependent_that_still_waits_on_a_failed_task_is_asked", func(t *testing.T) {
		e := newEnv(t)
		e.dependent(t)
		e.twin(t, "t3", "other")
		if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetTaskAfter(ctx, nextID, []model.TaskID{taskID, "t3"}); err != nil {
				return err
			}
			if err := tx.SetTaskState(ctx, "t3", model.TaskRunning, ""); err != nil {
				return err
			}
			return tx.SetTaskState(ctx, "t3", model.TaskFailed, "boom")
		}); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.Cancel(context.Background(), taskID, "", cancelWhy); err != nil {
			t.Fatal(err)
		}
		if got := e.task(t, nextID).After; len(got) != 1 || got[0] != "t3" {
			t.Errorf("t2 after = %v, want [t3]", got)
		}
		if qs := e.openOf(t, nextID); len(qs) != 1 {
			t.Errorf("open questions of t2 = %v, want the one on failed t3", qs)
		}
	})
	t.Run("OA-22_cancel_cascade_cancels_the_dependents_recursively", func(t *testing.T) {
		e := newEnv(t)
		e.queue(t, map[model.TaskID][]model.TaskID{"t2": {taskID}, "t3": {"t2"}, "t4": nil})
		if err := e.svc.CancelCascade(context.Background(), taskID, cancelWhy); err != nil {
			t.Fatal(err)
		}
		for _, id := range []model.TaskID{"t2", "t3"} {
			if got := e.task(t, id).State; got != model.TaskCanceled {
				t.Errorf("%s state = %s, want canceled", id, got)
			}
			if qs := e.openOf(t, id); len(qs) != 0 {
				t.Errorf("open questions of %s = %v, want none", id, qs)
			}
			if ds := e.releasedDecisions(t, id); len(ds) != 0 {
				t.Errorf("decisions of %s = %v, want none", id, ds)
			}
		}
		if got := e.task(t, "t4").State; got != model.TaskQueued {
			t.Errorf("t4 state = %s, want queued", got)
		}
	})
	t.Run("OA-22_cancel_without_cascade_leaves_the_dependents_of_a_dependent_alone", func(t *testing.T) {
		e := newEnv(t)
		e.queue(t, map[model.TaskID][]model.TaskID{"t2": {taskID}, "t3": {"t2"}})
		if err := e.svc.Cancel(context.Background(), taskID, "", cancelWhy); err != nil {
			t.Fatal(err)
		}
		if got := e.task(t, "t2").State; got != model.TaskQueued {
			t.Errorf("t2 state = %s, want queued", got)
		}
	})
	t.Run("OA-22_cascade_with_a_replacement_is_refused", func(t *testing.T) {
		e := newEnv(t)
		e.queue(t, map[model.TaskID][]model.TaskID{"t2": {taskID}, replID: nil})
		if err := e.svc.CancelWith(context.Background(), taskID, replID, cancelWhy, true); !errors.Is(err, ErrBadReplacement) {
			t.Errorf("err = %v, want ErrBadReplacement", err)
		}
	})
	t.Run("OA-22_the_stuck_sweep_releases_a_wait_on_a_canceled_task_once", func(t *testing.T) {
		e := newEnv(t)
		e.dependent(t)
		if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetTaskState(ctx, taskID, model.TaskCanceled, cancelWhy); err != nil {
				return err
			}
			_, err := tx.AskQuestion(ctx, model.OwnerQuestion{Cause: model.StopOther, TaskID: nextID, Kind: model.QuestionStuck,
				Question: "t2 waits on canceled t1", Options: []model.Option{{Label: StuckRelease}, {Label: StuckCancel}}})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if _, err := e.svc.AskStuck(context.Background(), nextID, model.StopOther); err != nil {
				t.Fatal(err)
			}
		}
		if qs := e.openOf(t, nextID); len(qs) != 0 {
			t.Errorf("open questions of t2 = %v, want none", qs)
		}
		if ds := e.releasedDecisions(t, nextID); len(ds) != 1 {
			t.Errorf("decisions of t2 = %+v, want exactly one", ds)
		}
	})
	t.Run("OA-22_cancelling_the_dependent_after_the_release_works", func(t *testing.T) {
		e := newEnv(t)
		e.dependent(t)
		if err := e.svc.Cancel(context.Background(), taskID, "", cancelWhy); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.Cancel(context.Background(), nextID, "", cancelWhy); err != nil {
			t.Fatal(err)
		}
	})
}

func (e *env) twin(t *testing.T, id model.TaskID, title string, after ...model.TaskID) {
	t.Helper()
	if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		return tx.CreateTask(ctx, model.Task{ID: id, Project: proj, Title: title, Shape: model.ShapePR, After: after})
	}); err != nil {
		t.Fatal(err)
	}
}

func TestCancelNeverGuessesTheReplacement(t *testing.T) {
	t.Run("OA-47_a_live_task_of_the_same_title_is_no_replacement", func(t *testing.T) {
		e := newEnv(t)
		e.dependent(t)
		e.twin(t, replID, "build")
		if err := e.svc.Cancel(context.Background(), taskID, "", cancelWhy); err != nil {
			t.Fatal(err)
		}
		if got := e.task(t, nextID).After; len(got) != 0 {
			t.Errorf("after of t2 = %v, want the wait on t1 dropped, not moved to the same-title twin", got)
		}
		if got := e.task(t, taskID).SupersededBy; got != "" {
			t.Errorf("t1 superseded_by = %q, want none without an explicit replacement", got)
		}
		if qs := e.openOf(t, nextID); len(qs) != 0 {
			t.Errorf("open questions of t2 = %v, want none", qs)
		}
		if d := cmp.Diff([]string{cancelWhy}, e.events(t, model.EventTaskCancelled)); d != "" {
			t.Errorf("task_cancelled events (-want +got):\n%s", d)
		}
	})
}
