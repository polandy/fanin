package owner

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const (
	// fixTarget is the task the lane fix t1 fixes.
	fixTarget = model.TaskID("t9")
	// fixKey is the suspect-test key that ties fixTarget to its fix.
	fixKey = "fix-for:t9"
	// fixCauseKey is the red cause t1 fixes.
	fixCauseKey = "t9-red"
	// laneDup is a lane task queued behind t1.
	laneDup = model.TaskID("t8")
)

// laneFix makes t1 an expedited fix of t9 with priority p, a ci hold, a duplicate t8 and a queued replacement t5.
func (e *env) laneFix(t *testing.T, p model.Priority) string {
	t.Helper()
	var hold string
	if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		if _, err := tx.Task(ctx, taskID); errors.Is(err, store.ErrNotFound) {
			if err := tx.CreateTask(ctx, model.Task{ID: taskID, Project: proj, Title: "t1", Shape: model.ShapePR}); err != nil {
				return err
			}
		}
		if err := tx.SetTaskPriority(ctx, taskID, p); err != nil {
			return err
		}
		for _, task := range []model.Task{
			{ID: fixTarget, Project: proj, Title: "t9", Shape: model.ShapePR},
			{ID: laneDup, Project: proj, Title: "t8", Shape: model.ShapePR},
			{ID: replID, Project: proj, Title: "t5", Shape: model.ShapePR, Priority: model.PriorityLow},
		} {
			if err := tx.CreateTask(ctx, task); err != nil {
				return err
			}
		}
		if _, _, err := tx.EnterFixLane(ctx, taskID, true, model.FixCause{Key: fixCauseKey}, true); err != nil {
			return err
		}
		if _, _, err := tx.EnterFixLane(ctx, laneDup, false, model.FixCause{Key: fixCauseKey}, false); err != nil {
			return err
		}
		if err := tx.AddSuspectTest(ctx, model.SuspectTest{Project: proj, Test: fixKey, TaskID: fixTarget,
			FixTask: taskID}); err != nil {
			return err
		}
		var err error
		hold, err = tx.SetHold(ctx, model.Hold{Project: proj, Kind: model.HoldCI, FixTask: taskID, Reason: "red base"})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return hold
}

// see SCENARIOS OA-63
func TestReplacementInheritsTheFix(t *testing.T) {
	ctx := context.Background()
	t.Run("OA-63_cancel_with_a_replacement_hands_over_the_fix_lane_the_fix_for_links_and_the_priority", func(t *testing.T) {
		e := newEnv(t)
		holdID := e.laneFix(t, model.PriorityHigh)
		old := e.task(t, taskID)
		if err := e.svc.Cancel(ctx, taskID, replID, cancelWhy); err != nil {
			t.Fatal(err)
		}
		repl := e.task(t, replID)
		if !repl.FixLane || repl.FixLaneSeq != old.FixLaneSeq || !repl.OwnerTask {
			t.Errorf("replacement fix_lane %v seq %d owner %v, want the lane at seq %d as an owner task", repl.FixLane,
				repl.FixLaneSeq, repl.OwnerTask, old.FixLaneSeq)
		}
		if repl.Priority != model.PriorityHigh {
			t.Errorf("replacement priority = %s, want %s", repl.Priority, model.PriorityHigh)
		}
		if got := e.task(t, laneDup).DuplicateOf; got != replID {
			t.Errorf("t8 duplicate_of = %q, want %q", got, replID)
		}
		if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			tests, err := tx.SuspectTests(ctx, proj, fixKey)
			if err != nil {
				return err
			}
			if len(tests) != 1 || tests[0].FixTask != replID {
				t.Errorf("suspect tests %+v, want one fixed by %s", tests, replID)
			}
			c, ok, err := tx.FixCause(ctx, replID)
			if err != nil || !ok || c.Key != fixCauseKey {
				t.Errorf("replacement cause %+v %v %v, want %s", c, ok, err, fixCauseKey)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		holds, err := e.st.Holds(ctx, proj)
		if err != nil {
			t.Fatal(err)
		}
		if len(holds) != 1 || holds[0].ID != holdID || holds[0].FixTask != replID {
			t.Errorf("holds %+v, want hold %s fixed by %s", holds, holdID, replID)
		}
	})
	t.Run("OA-63_a_replacement_of_higher_priority_keeps_it_and_one_outside_the_lane_stays_out", func(t *testing.T) {
		e := newEnv(t)
		if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetTaskPriority(ctx, taskID, model.PriorityLow); err != nil {
				return err
			}
			return tx.CreateTask(ctx, model.Task{ID: replID, Project: proj, Title: "t5", Shape: model.ShapePR,
				Priority: model.PriorityHigh})
		}); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.Cancel(ctx, taskID, replID, cancelWhy); err != nil {
			t.Fatal(err)
		}
		if repl := e.task(t, replID); repl.FixLane || repl.Priority != model.PriorityHigh {
			t.Errorf("replacement fix_lane %v priority %s, want outside the lane at %s", repl.FixLane, repl.Priority,
				model.PriorityHigh)
		}
	})
	t.Run("OA-63_a_done_replacement_inherits_nothing", func(t *testing.T) {
		e := newEnv(t)
		e.laneFix(t, model.PriorityHigh)
		e.setState(t, replID, model.TaskRunning)
		e.finish(t, replID)
		e.setState(t, taskID, model.TaskFailed)
		if err := e.svc.Supersede(ctx, taskID, replID, supersedeWhy); err != nil {
			t.Fatal(err)
		}
		if repl := e.task(t, replID); repl.FixLane || repl.Priority != model.PriorityLow {
			t.Errorf("done replacement fix_lane %v priority %s, want it untouched", repl.FixLane, repl.Priority)
		}
	})
	t.Run("OA-63_a_store_failure_rolls_the_cancel_back", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "fanin.db")
		st, err := store.Open(ctx, path, clock.NewManual(time.Unix(0, 0)))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		e := &env{st: st, svc: New(st, &fakeDeliverer{}, nil)}
		e.laneFix(t, model.PriorityHigh)
		db, err := sql.Open("sqlite", "file:"+path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		if _, err := db.ExecContext(ctx, `CREATE TRIGGER fault_hold BEFORE UPDATE OF fix_task ON holds `+
			`BEGIN SELECT RAISE(ABORT, 'injected fault'); END`); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.Cancel(ctx, taskID, replID, cancelWhy); err == nil {
			t.Fatal("cancel = nil, want the injected fault")
		}
		if got := e.task(t, taskID); got.State == model.TaskCanceled || got.SupersededBy != "" {
			t.Errorf("t1 %s superseded by %q, want it open and unreplaced", got.State, got.SupersededBy)
		}
		if repl := e.task(t, replID); repl.FixLane {
			t.Errorf("replacement fix_lane = true, want the rollback")
		}
	})
}

// see SCENARIOS OA-103
func TestReplacementInheritsTheExpedite(t *testing.T) {
	ctx := context.Background()
	const why = "base is red"
	// failExpedited leaves t1 failed after an expedite with start now.
	failExpedited := func(t *testing.T, e *env) {
		t.Helper()
		e.laneFix(t, model.PriorityHigh)
		if e.task(t, taskID).State == model.TaskRunning {
			e.setState(t, taskID, model.TaskPaused)
		}
		if _, err := e.svc.ExpediteMatched(ctx, taskID, why, model.ExpediteOpts{Now: true}); err != nil {
			t.Fatal(err)
		}
		e.setState(t, taskID, model.TaskRunning)
		e.setState(t, taskID, model.TaskFailed)
	}
	t.Run("OA-103_the_replacement_takes_the_expedite_and_the_event_detail_names_both_tasks", func(t *testing.T) {
		e := newEnv(t)
		failExpedited(t, e)
		if err := e.svc.Supersede(ctx, taskID, replID, supersedeWhy); err != nil {
			t.Fatal(err)
		}
		ev, err := e.st.LastTaskEvent(ctx, replID, model.EventTaskExpedited)
		if err != nil {
			t.Fatal(err)
		}
		if want := model.ExpediteDetail + why + " from t1"; ev.Detail != want {
			t.Errorf("task_expedited detail = %q, want %q", ev.Detail, want)
		}
		if d := cmp.Diff(model.Attrs{model.AttrInheritedFrom: string(taskID)}, ev.Attrs); d != "" {
			t.Errorf("task_expedited attrs (-want +got):\n%s", d)
		}
		got := e.events(t, model.EventTaskSuperseded)
		if len(got) != 1 || !strings.Contains(got[0], "; t5 inherited the expedite of t1") {
			t.Errorf("task_superseded details = %q, want the inherited expedite of t1 by t5", got)
		}
	})
	t.Run("OA-103_a_done_replacement_inherits_nothing", func(t *testing.T) {
		e := newEnv(t)
		failExpedited(t, e)
		e.setState(t, replID, model.TaskRunning)
		e.finish(t, replID)
		if err := e.svc.Supersede(ctx, taskID, replID, supersedeWhy); err != nil {
			t.Fatal(err)
		}
		if _, err := e.st.LastTaskEvent(ctx, replID, model.EventTaskExpedited); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("task_expedited of the done replacement: %v, want none", err)
		}
		got := e.events(t, model.EventTaskSuperseded)
		if len(got) != 1 || strings.Contains(got[0], "expedite") {
			t.Errorf("task_superseded details = %q, want one without an expedite note", got)
		}
	})
	t.Run("OA-103_a_store_failure_rolls_the_supersede_back", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "fanin.db")
		st, err := store.Open(ctx, path, clock.NewManual(time.Unix(0, 0)))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := st.Close(); err != nil {
				t.Errorf("Close: %v", err)
			}
		})
		e := &env{st: st, svc: New(st, &fakeDeliverer{}, nil)}
		failExpedited(t, e)
		db, err := sql.Open("sqlite", "file:"+path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := db.Close(); err != nil {
				t.Errorf("Close: %v", err)
			}
		})
		if _, err := db.ExecContext(ctx, `CREATE TRIGGER fault_expedite BEFORE INSERT ON events WHEN NEW.type_id = `+
			`(SELECT id FROM event_types WHERE name = 'task_expedited') `+
			`BEGIN SELECT RAISE(ABORT, 'injected fault'); END`); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.Supersede(ctx, taskID, replID, supersedeWhy); err == nil {
			t.Fatal("supersede = nil, want the injected fault")
		}
		if got := e.task(t, taskID).SupersededBy; got != "" {
			t.Errorf("t1 superseded by %q, want the rollback", got)
		}
		if repl := e.task(t, replID); repl.FixLane {
			t.Errorf("replacement fix_lane = true, want the rollback")
		}
		if got := e.events(t, model.EventTaskSuperseded); len(got) != 0 {
			t.Errorf("task_superseded events = %q, want none", got)
		}
	})
}
