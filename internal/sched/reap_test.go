package sched

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// stopsOf counts the close calls the fake runtime recorded for agent.
func (h *harness) stopsOf(agent string) int {
	n := 0
	for _, a := range h.rt.stops() {
		if a == agent {
			n++
		}
	}
	return n
}

// leak puts run in state while its task is done, as a run left behind before WD-22 did.
func leak(id model.TaskID, run model.RunID, state model.RunState) string {
	return fmt.Sprintf(`UPDATE runs SET state = '%s' WHERE id = '%s'; UPDATE tasks SET state = '%s' WHERE id = '%s'`,
		state, run, model.TaskDone, id)
}

func TestTaskEndClosesEveryRun(t *testing.T) {
	t.Run("WD-22_a_cancel_ends_and_closes_every_open_run_of_the_task", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		first := h.startOwner("a1")
		second := model.Run{ID: RunID("a1", 2), TaskID: "a1", Number: 2, State: model.RunWorking,
			Worker: model.Worker{Agent: AgentName("a1", 2), Pane: "w1:p2"}}
		h.tx(func(ctx context.Context, tx *store.Tx) error { return tx.CreateRun(ctx, second) })
		h.cancelTask("a1")
		h.until(h.stopped(first.Worker.Agent))
		h.until(h.stopped(second.Worker.Agent))
		h.advance(ReconcileEvery)
		for _, id := range []model.RunID{first.ID, second.ID} {
			if got := h.run(id).State; got != model.RunCanceled {
				t.Errorf("run %s state = %s, want %s", id, got, model.RunCanceled)
			}
		}
		if got := len(h.rt.stops()); got != 2 {
			t.Errorf("close calls = %v, want one per run", h.rt.stops())
		}
	})
}

func TestWorkerReaper(t *testing.T) {
	t.Run("WD-23_a_reported_run_of_a_done_task_is_ended_and_closed_on_the_next_pass", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		leaked := h.startOwner("a1")
		active := h.startOwner("a2")
		h.sqlOnLoop(leak("a1", leaked.ID, model.RunReported))
		h.advance(ReconcileEvery)
		h.until(h.stopped(leaked.Worker.Agent))
		h.advance(ReconcileEvery)
		if n := h.stopsOf(active.Worker.Agent); n != 0 {
			t.Errorf("close calls of the active run = %d, want 0", n)
		}
		if n := h.stopsOf(leaked.Worker.Agent); n != 1 {
			t.Errorf("close calls of the leaked run = %d, want 1", n)
		}
		if got := h.run(leaked.ID).State; got != model.RunCanceled {
			t.Errorf("leaked run state = %s, want %s", got, model.RunCanceled)
		}
		if got := h.run(active.ID).State; got != model.RunWorking {
			t.Errorf("active run state = %s, want %s", got, model.RunWorking)
		}
	})

	t.Run("WD-23_a_leaked_worker_is_closed_at_start", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		leaked := h.startOwner("a1")
		h.stop()
		if err := h.exec(t.Context(), leak("a1", leaked.ID, model.RunWorking)); err != nil {
			t.Fatal(err)
		}
		h.restart()
		h.until(h.stopped(leaked.Worker.Agent))
		if got := h.run(leaked.ID).State; got != model.RunCanceled {
			t.Errorf("leaked run state = %s, want %s", got, model.RunCanceled)
		}
	})

	t.Run("WD-23_a_failed_close_is_logged_and_retried_on_the_next_pass", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.rt.stopErr = errPaneGone
		h.start()
		run := h.startOwner("a1")
		h.cancelTask("a1")
		h.until(h.logged(closeByHnd))
		h.until(func() bool { return h.stopsOf(run.Worker.Agent) == 1 })
		h.advance(ReconcileEvery)
		h.until(func() bool { return h.stopsOf(run.Worker.Agent) >= 2 })
		if got := h.task("a1").State; got != model.TaskCanceled {
			t.Errorf("task state = %s, want %s", got, model.TaskCanceled)
		}
		if !h.logged("run_id=" + string(run.ID))() {
			t.Errorf("log = %q, want the run id on the failed close", h.logs.String())
		}
		if _, err := os.Stat(filepath.Join(h.files.(Files).Dir, string(run.ID), ClosedName)); !os.IsNotExist(err) {
			t.Errorf("closed marker stat = %v, want none after a failed close", err)
		}
	})

	t.Run("WD-23_a_closed_worker_is_marked_and_not_closed_again", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.cancelTask("a1")
		marker := filepath.Join(h.files.(Files).Dir, string(run.ID), ClosedName)
		h.until(func() bool { _, err := os.Stat(marker); return err == nil })
		h.advance(ReconcileEvery)
		h.advance(ReconcileEvery)
		if got := h.rt.stops(); !slices.Equal(got, []string{run.Worker.Agent}) {
			t.Errorf("close calls = %v, want one of %s", got, run.Worker.Agent)
		}
	})
}

func TestReapEndsOnlyAnOpenRun(t *testing.T) {
	t.Run("WD-23_a_run_the_owner_ended_meanwhile_is_left_alone", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.cancelTask("a1")
		h.stop()
		before := h.lastSeq()
		h.tx(func(ctx context.Context, tx *store.Tx) error { return endRun(ctx, tx, run.ID, model.TaskCanceled) })
		if got := h.run(run.ID).State; got != model.RunCanceled {
			t.Errorf("run state = %s, want %s", got, model.RunCanceled)
		}
		if got := h.lastSeq(); got != before {
			t.Errorf("last event seq = %d, want %d: an ended run gets no second run_state", got, before)
		}
	})
}

func (h *harness) lastSeq() int64 {
	h.t.Helper()
	seq, err := h.st.LastEventSeq(h.t.Context())
	if err != nil {
		h.t.Fatal(err)
	}
	return seq
}
