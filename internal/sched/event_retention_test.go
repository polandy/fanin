package sched

import (
	"context"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// retentionTask is the finished task the event retention tests prune.
const retentionTask = model.TaskID("r1")

// finishedTask stores a task of alpha that ran and is done, in one transaction, and moves the stats watermark past it.
func (h *harness) finishedTask(id model.TaskID) {
	h.t.Helper()
	err := h.st.Transition(h.t.Context(), func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: id, Project: projAlpha, Title: string(id), Shape: model.ShapePR}); err != nil {
			return err
		}
		for _, st := range []model.TaskState{model.TaskRunning, model.TaskGating, model.TaskDone} {
			if err := tx.SetTaskState(ctx, id, st, ""); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		h.t.Fatal(err)
	}
	if _, err := h.st.UpdateStats(h.t.Context()); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) taskEvents(id model.TaskID) int {
	h.t.Helper()
	evs, err := h.st.Events(h.t.Context(), id)
	if err != nil {
		h.t.Fatal(err)
	}
	return len(evs)
}

// see SCENARIOS OB-38
func TestEventRetentionPass(t *testing.T) {
	parallel(t)
	window := model.DefaultEventRetention
	t.Run("OB-38_the_daily_pass_prunes_a_finished_task_past_the_window_and_logs_the_rows", func(t *testing.T) {
		cfg := testConfig()
		cfg.EventRetention = config.Duration(window)
		h := newHarness(t, cfg)
		h.finishedTask(retentionTask)
		h.start()
		h.until(h.logged(eventsPruned))
		if h.taskEvents(retentionTask) == 0 {
			t.Fatal("events pruned inside the window, want them kept")
		}
		h.advance(window + RetentionEvery)
		h.until(func() bool { return h.taskEvents(retentionTask) == 0 })
		h.until(func() bool { return strings.Contains(h.logs.String(), " tasks=1 ") })
		if _, ok, err := h.st.PrunedEvents(t.Context(), retentionTask); err != nil || !ok {
			t.Errorf("PrunedEvents = %v, %v; want the task marked", ok, err)
		}
	})
	t.Run("OB-38_zero_turns_the_pass_off", func(t *testing.T) {
		cfg := testConfig()
		h := newHarness(t, cfg)
		h.finishedTask(retentionTask)
		h.start()
		h.advance(window + RetentionEvery)
		h.until(func() bool { return strings.Count(h.logs.String(), storageMaintained) >= 2 })
		if h.taskEvents(retentionTask) == 0 || strings.Contains(h.logs.String(), eventsPruned) {
			t.Errorf("event retention 0 pruned events or logged %q, want the pass off", eventsPruned)
		}
	})
	t.Run("OB-38_a_failing_batch_logs_keeps_the_task_and_runs_again", func(t *testing.T) {
		cfg := testConfig()
		cfg.EventRetention = config.Duration(window)
		h := newHarness(t, cfg)
		h.finishedTask(retentionTask)
		h.start()
		h.until(h.logged(eventsPruned))
		h.fault("pruned_tasks", "INSERT")
		h.advance(window + RetentionEvery)
		h.until(h.logged(eventRetentionFailed))
		if h.taskEvents(retentionTask) == 0 {
			t.Error("events gone after a failed batch, want the batch rolled back")
		}
		if strings.Contains(h.logs.String(), stepFailed) {
			t.Errorf("logs carry %q: a failed retention pass is no step failure", stepFailed)
		}
		h.clearFault("pruned_tasks", "INSERT")
		h.advance(RetentionRetry)
		h.until(func() bool { return h.taskEvents(retentionTask) == 0 })
	})
	t.Run("OB-38_batches_run_until_one_is_not_full", func(t *testing.T) {
		b := store.EventPrune{Tasks: store.EventPruneTasks, Daemon: store.EventPruneDaemon}
		answers := []store.EventsPruned{{Tasks: b.Tasks, TaskEvents: 3 * b.Tasks}, {DaemonEvents: b.Daemon}, {Tasks: 1, TaskEvents: 2}}
		calls := 0
		total, batches, err := pruneBatches(t.Context(), b, func(context.Context, store.EventPrune) (store.EventsPruned, error) {
			calls++
			return answers[calls-1], nil
		})
		want := store.EventsPruned{Tasks: b.Tasks + 1, TaskEvents: 3*b.Tasks + 2, DaemonEvents: b.Daemon}
		if err != nil || batches != 3 || total != want {
			t.Errorf("pruneBatches = %+v, %d, %v; want %+v in three batches", total, batches, err, want)
		}
	})
	t.Run("OB-38_a_canceled_context_stops_between_batches", func(t *testing.T) {
		b := store.EventPrune{Tasks: 1, Daemon: 1}
		ctx, cancel := context.WithCancel(t.Context())
		_, batches, err := pruneBatches(ctx, b, func(context.Context, store.EventPrune) (store.EventsPruned, error) {
			cancel()
			return store.EventsPruned{Tasks: 1}, nil
		})
		if err == nil || batches != 1 {
			t.Errorf("pruneBatches after a cancel = %d, %v; want one batch and the context error", batches, err)
		}
	})
}
