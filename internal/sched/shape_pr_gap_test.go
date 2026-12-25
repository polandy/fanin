package sched

import (
	"context"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

func TestHeadRetryTimerOfAReportedRun(t *testing.T) {
	parallel(t)
	t.Run("GH-28_the_retry_timer_of_a_reported_run_is_not_a_stale_timer", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.f.errs = []error{forge.ErrNetwork}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.untilHeadRetry(1)
		task, err := r.st.Task(t.Context(), "a1")
		if err != nil {
			t.Fatal(err)
		}
		runs, err := r.st.Runs(t.Context(), "a1")
		if err != nil {
			t.Fatal(err)
		}
		armed, err := r.st.ArmedTimers(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		var stale []string
		r.onLoop(func(context.Context) {
			for _, tm := range r.s.gapsOf(task, runs, armed, false, false).stale {
				stale = append(stale, tm.Kind)
			}
		})
		for _, kind := range stale {
			if kind == TimerHeadRetry {
				t.Errorf("stale timers = %q, want %s kept: it reads the reported PR's head again", stale, TimerHeadRetry)
			}
		}
	})

	t.Run("GH-28_a_task_that_moved_on_loses_its_retry_timer_without_a_read", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.f.errs = []error{forge.ErrNetwork}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.untilHeadRetry(1)
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskState(ctx, "a1", model.TaskDone, "by hand")
		})
		r.advance(gate.RetryInterval)
		if _, ok := r.timers("a1")[TimerHeadRetry]; ok {
			t.Errorf("timers = %v, want the retry timer gone", r.timers("a1"))
		}
		if got := r.f.prReads(); got != 1 {
			t.Errorf("PR reads = %d, want 1: no read for a task that moved on", got)
		}
	})
}
