package owner

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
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

func TestCancelDeadDependency(t *testing.T) {
	t.Run("OA-22_a_dependent_is_asked_at_once_with_release_recommended", func(t *testing.T) {
		e := newEnv(t)
		fn := &fakeNotifier{}
		e.svc.SetNotifier(fn)
		e.dependent(t)
		if err := e.svc.Cancel(context.Background(), taskID, "", cancelWhy); err != nil {
			t.Fatal(err)
		}
		qs := e.openOf(t, nextID)
		if len(qs) != 1 {
			t.Fatalf("open questions of t2 = %v, want one", qs)
		}
		q := qs[0]
		if q.Kind != model.QuestionStuck || q.Question != "t2 waits on canceled t1" {
			t.Errorf("question = %+v, want the stuck question on the canceled wait", q)
		}
		if d := cmp.Diff([]string{StuckRelease, StuckCancel}, labelsOf(q)); d != "" {
			t.Errorf("options (-want +got):\n%s", d)
		}
		if got := q.Options[q.Recommended].Label; got != StuckRelease {
			t.Errorf("recommended = %q, want %q", got, StuckRelease)
		}
		if len(fn.got) != 1 || fn.got[0].TaskID != nextID {
			t.Errorf("notes = %+v, want one about t2", fn.got)
		}
		evs, err := e.st.Events(context.Background(), taskID)
		if err != nil {
			t.Fatal(err)
		}
		if last := evs[len(evs)-1]; last.Type != model.EventTaskCancelled {
			t.Errorf("last event of t1 = %s, want %s", last.Type, model.EventTaskCancelled)
		}
	})
	t.Run("OA-22_the_answer_release_closes_the_question_and_drops_the_wait", func(t *testing.T) {
		e := newEnv(t)
		e.dependent(t)
		if err := e.svc.Cancel(context.Background(), taskID, "", cancelWhy); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.Answer(context.Background(), nextID, "1", Ref{}); err != nil {
			t.Fatal(err)
		}
		if qs := e.openOf(t, nextID); len(qs) != 0 {
			t.Errorf("open questions of t2 = %v, want none", qs)
		}
		if got := e.task(t, nextID).After; len(got) != 0 {
			t.Errorf("t2 after = %v, want none", got)
		}
	})
	t.Run("OA-22_cancelling_the_dependent_closes_its_question", func(t *testing.T) {
		e := newEnv(t)
		e.dependent(t)
		if err := e.svc.Cancel(context.Background(), taskID, "", cancelWhy); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.Cancel(context.Background(), nextID, "", cancelWhy); err != nil {
			t.Fatal(err)
		}
		if qs := e.openOf(t, nextID); len(qs) != 0 {
			t.Errorf("open questions of t2 = %v, want none", qs)
		}
	})
	t.Run("OA-22_a_dependent_with_an_open_question_gets_no_second_one", func(t *testing.T) {
		e := newEnv(t)
		e.dependent(t)
		if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AskQuestion(ctx, model.OwnerQuestion{TaskID: nextID, Kind: model.QuestionPlan,
				Question: "which?", Options: []model.Option{{Label: "a"}, {Label: "b"}}})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.Cancel(context.Background(), taskID, "", cancelWhy); err != nil {
			t.Fatal(err)
		}
		if qs := e.openOf(t, nextID); len(qs) != 1 || qs[0].Kind != model.QuestionPlan {
			t.Errorf("open questions of t2 = %+v, want only the plan question", qs)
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

func TestCancelFindsTheReplacement(t *testing.T) {
	t.Run("OA-47_a_single_live_task_of_the_same_title_takes_the_waits", func(t *testing.T) {
		e := newEnv(t)
		e.dependent(t)
		e.twin(t, replID, "build")
		if err := e.svc.Cancel(context.Background(), taskID, "", cancelWhy); err != nil {
			t.Fatal(err)
		}
		if d := cmp.Diff([]model.TaskID{replID}, e.task(t, nextID).After); d != "" {
			t.Errorf("after of t2 (-want +got):\n%s", d)
		}
		if qs := e.openOf(t, nextID); len(qs) != 0 {
			t.Errorf("open questions of t2 = %v, want none", qs)
		}
		want := []string{cancelWhy + ReplacedDetail + "t5 for t2"}
		if d := cmp.Diff(want, e.events(t, model.EventTaskCancelled)); d != "" {
			t.Errorf("task_cancelled events (-want +got):\n%s", d)
		}
	})
	t.Run("OA-47_two_candidates_or_a_cycle_still_ask_the_owner", func(t *testing.T) {
		for name, setup := range map[string]func(e *env){
			"two": func(e *env) { e.twin(t, replID, "build"); e.twin(t, "t3", "build") },
			"cycle": func(e *env) {
				e.twin(t, replID, "build", nextID)
			},
		} {
			e := newEnv(t)
			e.dependent(t)
			setup(e)
			if err := e.svc.Cancel(context.Background(), taskID, "", cancelWhy); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if qs := e.openOf(t, nextID); len(qs) != 1 {
				t.Errorf("%s: open questions of t2 = %v, want one", name, qs)
			}
		}
	})
}
