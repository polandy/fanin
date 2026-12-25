package sched

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// addStartWait queues an owner task of project that waits for the start of on and for the merge of merged.
func (h *harness) addStartWait(id model.TaskID, project string, on model.TaskID, merged ...model.TaskID) {
	h.t.Helper()
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		task := ownerTask(id)
		task.Project, task.Shape = project, model.ShapePR
		task.After, task.AfterStarted = append([]model.TaskID{on}, merged...), []model.TaskID{on}
		return tx.CreateTask(ctx, task)
	})
}

func (h *harness) setState(id model.TaskID, state model.TaskState) {
	h.t.Helper()
	h.tx(func(ctx context.Context, tx *store.Tx) error { return tx.SetTaskState(ctx, id, state, "test") })
}

// see SCENARIOS CH-95, CH-96
func TestCH_95_a_task_starts_in_the_step_after_its_predecessor_started(t *testing.T) {
	h := newHarness(t, crossConfig(t))
	h.start()
	h.addWaiting("a1", projQuill, model.TaskBacklog, nil, nil)
	h.addStartWait("b1", projQuill, "a1")
	h.quiet()
	h.wantWait("b1", model.WaitPlanned, "after a1 (waits for its start)")
	if got := h.runs("b1"); len(got) != 0 {
		t.Fatalf("runs of b1 = %v while a1 is in the backlog; want none", got)
	}
	h.setState("a1", model.TaskQueued)
	h.until(h.runIn(RunID("b1", 1), model.RunWorking))
	evs, err := h.st.LatestEventsOf(t.Context(), model.EventRunStarted, []model.TaskID{"a1", "b1"})
	if err != nil || evs["a1"].Seq == 0 || evs["a1"].Seq >= evs["b1"].Seq {
		t.Errorf("run_started = %+v, %v; want a1 before b1", evs, err)
	}
	if st := h.task("a1").State; st == model.TaskDone {
		t.Errorf("a1 is %s; want b1 started before the end of a1", st)
	}
}

// see SCENARIOS CH-98
func TestCH_98_the_merged_wait_beside_a_started_one_still_binds(t *testing.T) {
	h := newHarness(t, crossConfig(t))
	h.start()
	h.addWaiting("c1", projHarbor, model.TaskBacklog, nil, nil)
	h.addWaiting("a1", projQuill, model.TaskBacklog, nil, nil)
	h.addStartWait("b1", projQuill, "a1", "c1")
	h.setState("a1", model.TaskQueued)
	h.until(h.runIn(RunID("a1", 1), model.RunWorking))
	h.quiet()
	if got := h.task("b1").After; !slices.Equal(got, []model.TaskID{"c1"}) {
		t.Errorf("waits of b1 = %v; want only c1", got)
	}
	h.wantWait("b1", model.WaitStuck, "waits for c1 in harbor: it is in the backlog")
	if got := h.runs("b1"); len(got) != 0 {
		t.Errorf("runs of b1 = %v while c1 is not merged; want none", got)
	}
}

// see SCENARIOS XP-50
func TestXP_50_a_wait_for_a_start_in_another_project(t *testing.T) {
	h := newHarness(t, crossConfig(t))
	h.start()
	h.addWaiting("f1", projFanin, model.TaskBacklog, nil, nil)
	h.addStartWait("q1", projQuill, "f1")
	h.quiet()
	h.wantWait("q1", model.WaitPlanned, "after f1 in fanin (waits for its start)")
	h.setState("f1", model.TaskQueued)
	h.until(h.runIn(RunID("q1", 1), model.RunWorking))
}

// see SCENARIOS CH-101
func TestCH_101_an_unreadable_predecessor_fails_the_step_and_frees_nothing(t *testing.T) {
	h, q := queryFaulted(t, crossConfig(t))
	h.start()
	h.addWaiting("f1", projFanin, model.TaskBacklog, nil, nil)
	h.addStartWait("q1", projQuill, "f1")
	h.quiet()
	err := h.failedOn(q, "FROM tasks WHERE id", 0, func(ctx context.Context) error {
		p, _ := h.s.project(projQuill)
		_, err := h.st.Ready(ctx, p.Name)
		return err
	})
	if !errors.Is(err, errStoreFault) {
		t.Fatalf("Ready = %v; want the store fault", err)
	}
	if got := h.task("q1").AfterStarted; !slices.Equal(got, []model.TaskID{"f1"}) || len(h.runs("q1")) != 0 {
		t.Errorf("q1 waits for the start of %v with runs %v; want f1 and no run", got, h.runs("q1"))
	}
}
