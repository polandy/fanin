package sched

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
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
		var err error
		h.onLoop(func(ctx context.Context) { // no step sees the unobserved run of a task not yet canceled (WD-8)
			err = h.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error { return tx.CreateRun(ctx, second) })
			svc := owner.New(h.st, owner.NoDeliverer{}, slog.New(slog.DiscardHandler))
			err = errors.Join(err, svc.Cancel(ctx, "a1", "", cancelReason))
		})
		if err != nil {
			t.Fatal(err)
		}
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

	t.Run("WD-23_ending_a_run_a_cancel_already_ended_is_not_an_error", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.cancelTask("a1")
		var err error
		h.onLoop(func(ctx context.Context) { err = h.s.endRun(ctx, run.ID, model.TaskCanceled) })
		if err != nil {
			t.Errorf("endRun of a canceled run = %v, want nil", err)
		}
		if got := h.run(run.ID).State; got != model.RunCanceled {
			t.Errorf("run state = %s, want %s", got, model.RunCanceled)
		}
	})

	t.Run("WD-23_an_unreadable_run_fails_the_reap", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		var err error
		h.onLoop(func(ctx context.Context) {
			ended, cancel := context.WithCancel(ctx)
			cancel()
			err = h.s.reapWorker(ended, run.ID, false)
		})
		if !errors.Is(err, context.Canceled) {
			t.Errorf("reapWorker with an unreadable store = %v, want %v", err, context.Canceled)
		}
		if n := h.stopsOf(run.Worker.Agent); n != 0 {
			t.Errorf("close calls of the run = %d, want 0", n)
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

	t.Run("WD-23_an_unreadable_run_fails_the_pass", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		var err error
		h.onLoop(func(ctx context.Context) {
			cut, cancel := context.WithCancel(ctx)
			cancel()
			err = h.s.reapWorker(cut, run.ID, false)
		})
		if !errors.Is(err, context.Canceled) {
			t.Errorf("reapWorker with a cancelled read = %v, want %v", err, context.Canceled)
		}
		if n := h.stopsOf(run.Worker.Agent); n != 0 {
			t.Errorf("close calls = %d, want 0", n)
		}
	})

	t.Run("WD-23_an_unreadable_task_fails_the_pass_and_closes_nothing", func(t *testing.T) {
		h, q := queryFaulted(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.quiet()
		err := h.failedOn(q, "FROM tasks WHERE id", 0, func(ctx context.Context) error {
			return h.s.reapWorkers(ctx)
		})
		if want := "reap run " + string(run.ID); !errors.Is(err, errStoreFault) || !strings.Contains(err.Error(), want) {
			t.Errorf("reapWorkers with an unreadable task = %v, want the store fault under %q", err, want)
		}
		if n := h.stopsOf(run.Worker.Agent); n != 0 {
			t.Errorf("close calls = %d, want 0", n)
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
