package owner

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const (
	supersedeWhy = "redo"
	actorAndy    = "andy"
)

// allTasks reads every task of proj.
func (e *env) allTasks(t *testing.T) []model.Task {
	t.Helper()
	ts, err := e.st.ProjectTasks(context.Background(), proj)
	if err != nil {
		t.Fatal(err)
	}
	return ts
}

// finish walks task id from running to done.
func (e *env) finish(t *testing.T, id model.TaskID) {
	t.Helper()
	for _, st := range []model.TaskState{model.TaskGating, model.TaskPostMerge, model.TaskDone} {
		e.setState(t, id, st)
	}
}

func TestSupersede(t *testing.T) {
	ctx := context.Background()
	t.Run("OA-48_a_replacement_queued_after_the_failure_takes_the_waits_and_closes_the_question", func(t *testing.T) {
		e := newEnv(t)
		e.dependent(t)
		e.setState(t, taskID, model.TaskFailed)
		if _, err := e.svc.AskStuck(ctx, nextID, model.StopOther); err != nil {
			t.Fatal(err)
		}
		if qs := e.openOf(t, nextID); len(qs) != 1 {
			t.Fatalf("open questions of t2 after the cancel = %v, want one", qs)
		}
		e.queue(t, map[model.TaskID][]model.TaskID{replID: nil})
		if err := e.svc.Supersede(model.WithActor(ctx, actorAndy), taskID, replID, supersedeWhy); err != nil {
			t.Fatal(err)
		}
		if got := e.task(t, taskID).SupersededBy; got != replID {
			t.Errorf("t1 superseded_by = %q, want %q", got, replID)
		}
		if qs := e.openOf(t, nextID); len(qs) != 0 {
			t.Errorf("open questions of t2 = %v, want none once its wait resolves to the queued t5", qs)
		}
		ev := e.lastEvent(t, model.EventTaskSuperseded)
		if want := "t1" + SupersededDetail + "t5: " + supersedeWhy + RankInheritedDetail + "1024"; ev.Detail != want || ev.Actor != actorAndy {
			t.Errorf("task_superseded = %q by %q, want %q by %q", ev.Detail, ev.Actor, want, actorAndy)
		}
		if d := cmp.Diff([]model.TaskID{taskID}, e.task(t, nextID).After); d != "" {
			t.Errorf("after of t2 (-want +got):\n%s", d)
		}
	})
	t.Run("OA-49_cancel_with_a_replacement_sets_superseded_by", func(t *testing.T) {
		e := newEnv(t)
		e.queue(t, map[model.TaskID][]model.TaskID{replID: nil})
		if err := e.svc.Cancel(model.WithActor(ctx, actorAndy), taskID, replID, cancelWhy); err != nil {
			t.Fatal(err)
		}
		if got := e.task(t, taskID).SupersededBy; got != replID {
			t.Errorf("t1 superseded_by = %q, want %q", got, replID)
		}
		if ev := e.lastEvent(t, model.EventTaskSuperseded); ev.Actor != actorAndy {
			t.Errorf("task_superseded actor = %q, want %q", ev.Actor, actorAndy)
		}
	})
	t.Run("CH-17_a_replacement_failed_without_a_successor_yields_exactly_one_stuck_question", func(t *testing.T) {
		e := newEnv(t)
		e.dependent(t)
		e.setState(t, taskID, model.TaskFailed)
		e.queue(t, map[model.TaskID][]model.TaskID{replID: nil})
		if err := e.svc.Supersede(ctx, taskID, replID, ""); err != nil {
			t.Fatal(err)
		}
		e.setState(t, replID, model.TaskRunning)
		e.setState(t, replID, model.TaskFailed)
		if _, err := e.svc.AskStuck(ctx, nextID, model.StopOther); err != nil {
			t.Fatal(err)
		}
		qs := e.openOf(t, nextID)
		if len(qs) != 1 || !strings.Contains(qs[0].Question, "failed t5") {
			t.Errorf("open questions of t2 = %+v, want exactly one naming failed t5", qs)
		}
		if asked, err := e.svc.AskStuck(ctx, nextID, model.StopOther); err != nil || asked {
			t.Errorf("AskStuck(t2) = %t, %v; want no second question", asked, err)
		}
	})
	t.Run("CH-17_release_drops_the_wait_whose_chain_ends_dead", func(t *testing.T) {
		e := newEnv(t)
		e.dependent(t)
		e.queue(t, map[model.TaskID][]model.TaskID{replID: nil})
		e.setState(t, taskID, model.TaskFailed)
		if err := e.svc.Supersede(ctx, taskID, replID, ""); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.ReleaseTask(ctx, nextID, "", ""); !errors.Is(err, ErrNotStranded) {
			t.Fatalf("release while t5 is queued = %v, want %v", err, ErrNotStranded)
		}
		e.setState(t, replID, model.TaskRunning)
		e.setState(t, replID, model.TaskFailed)
		if err := e.svc.ReleaseTask(ctx, nextID, replID, ""); err != nil {
			t.Fatal(err)
		}
		if got := e.task(t, nextID).After; len(got) != 0 {
			t.Errorf("after of t2 = %v, want none", got)
		}
	})
}

func TestSupersedeRefused(t *testing.T) {
	ctx := context.Background()
	cancel := func(e *env, t *testing.T, id, repl model.TaskID) {
		t.Helper()
		if err := e.svc.Cancel(ctx, id, repl, cancelWhy); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name     string
		setup    func(e *env, t *testing.T)
		old, by  model.TaskID
		wantText string
	}{
		{"OA-48_old_equal_new", func(e *env, t *testing.T) { cancel(e, t, taskID, "") }, taskID, taskID, "itself"},
		{"OA-48_unknown_old", func(*env, *testing.T) {}, unknown, replID, "no task"},
		{"OA-48_unknown_new", func(e *env, t *testing.T) { cancel(e, t, taskID, "") }, taskID, unknown, "no task"},
		{"OA-48_old_done", func(e *env, t *testing.T) { e.finish(t, taskID) }, taskID, replID, string(model.TaskDone)},
		{"OA-48_old_still_open", func(*env, *testing.T) {}, replID, taskID, "failed or canceled"},
		{"OA-48_new_canceled", func(e *env, t *testing.T) {
			cancel(e, t, taskID, "")
			cancel(e, t, replID, "")
		}, taskID, replID, string(model.TaskCanceled)},
		{"OA-48_a_cycle", func(e *env, t *testing.T) {
			e.setState(t, taskID, model.TaskFailed)
			if err := e.svc.Supersede(ctx, taskID, replID, ""); err != nil {
				t.Fatal(err)
			}
			e.setState(t, replID, model.TaskRunning)
			e.setState(t, replID, model.TaskFailed)
		}, replID, taskID, "cycle"},
	} {
		t.Run(tc.name+"_is_refused_and_changes_nothing", func(t *testing.T) {
			e := newEnv(t)
			e.queue(t, map[model.TaskID][]model.TaskID{replID: nil})
			tc.setup(e, t)
			before, events := e.allTasks(t), len(e.events(t, model.EventTaskSuperseded))
			err := e.svc.Supersede(ctx, tc.old, tc.by, supersedeWhy)
			if !errors.Is(err, ErrBadReplacement) || !strings.Contains(err.Error(), tc.wantText) {
				t.Fatalf("err = %v, want %v naming %q", err, ErrBadReplacement, tc.wantText)
			}
			if d := cmp.Diff(before, e.allTasks(t)); d != "" {
				t.Errorf("tasks changed (-before +after):\n%s", d)
			}
			if n := len(e.events(t, model.EventTaskSuperseded)); n != events {
				t.Errorf("task_superseded events = %d, want %d", n, events)
			}
		})
	}
}

// supersedeTx runs SupersedeTx in its own transaction.
func (e *env) supersedeTx(old, by model.TaskID) error {
	return e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		return SupersedeTx(ctx, tx, old, by, "")
	})
}

func TestSupersedeTxIsTheSharedRule(t *testing.T) {
	t.Run("OA-49_the_creation_path_uses_the_same_rules", func(t *testing.T) {
		e := newEnv(t)
		e.queue(t, map[model.TaskID][]model.TaskID{replID: nil})
		if err := e.supersedeTx(taskID, replID); !errors.Is(err, ErrBadReplacement) {
			t.Errorf("supersede of the running t1 = %v, want %v", err, ErrBadReplacement)
		}
	})
}
