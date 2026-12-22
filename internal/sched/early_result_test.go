package sched

import (
	"context"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

// see SCENARIOS SP-38
func TestResultBeforeTheStartIsRecorded(t *testing.T) {
	cases := []struct {
		name string
		res  model.Result
		want model.TaskState
	}{
		{"done_pr_is_gated_and_merged", donePR, model.TaskDone},
		{"blocked_asks_the_owner", model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsSecret, Text: "token"},
			model.TaskNeedsOwner},
	}
	for _, tc := range cases {
		t.Run("SP-38_"+tc.name, func(t *testing.T) {
			r := prRig(t, mergeConfig())
			hold := make(chan struct{})
			r.rt.hold = hold
			r.start()
			r.addTask(ownerTask("a1"))
			r.awaitStart(AgentName("a1", 1))
			r.report(r.run(RunID("a1", 1)), tc.res)
			r.quiet() // the loop read the result while the run is still starting
			if got := r.run(RunID("a1", 1)).State; got != model.RunStarting {
				t.Fatalf("run = %s, want %s until the start is recorded", got, model.RunStarting)
			}
			close(hold)
			r.noBackground()
			if got := r.task("a1").State; got != tc.want {
				t.Errorf("task = %s with run %s, want %s", got, r.run(RunID("a1", 1)).State, tc.want)
			}
		})
	}

	t.Run("SP-38_a_result_the_loop_has_not_read_yet_is_taken_once", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		hold := make(chan struct{})
		r.rt.hold = hold
		r.start()
		r.addTask(ownerTask("a1"))
		r.awaitStart(AgentName("a1", 1))
		run := r.run(RunID("a1", 1))
		r.onLoop(func(ctx context.Context) {
			err := r.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
				return tx.SetRunResult(ctx, run.ID, donePR)
			})
			if err != nil {
				t.Error(err)
			}
			r.s.started(ctx, r.alpha(), run, runtime.RunHandle{Agent: run.Worker.Agent, Pane: "pane-" + run.Worker.Agent}, nil)
			if got := r.run(run.ID).State; got != model.RunWorking {
				t.Errorf("run = %s after the start, want %s: the next step reads the result", got, model.RunWorking)
			}
		})
		close(hold)
		r.noBackground()
		if got := r.task("a1").State; got != model.TaskDone {
			t.Errorf("task = %s, want %s", got, model.TaskDone)
		}
		if got := r.events("a1", model.EventGateStarted); len(got) != 1 {
			t.Errorf("gate_started = %q, want one", got)
		}
	})

	blocked := model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsSecret, Text: "token"}
	// failedTake is a rig whose loop failed to take an early blocked result after the start was recorded.
	failedTake := func(t *testing.T) *mergeRig {
		t.Helper()
		r := prRig(t, mergeConfig())
		hold := make(chan struct{})
		r.rt.hold = hold
		r.start()
		r.addTask(ownerTask("a1"))
		r.awaitStart(AgentName("a1", 1))
		r.report(r.run(RunID("a1", 1)), blocked)
		r.quiet()
		r.sqlOnLoop(`CREATE TRIGGER fault_take BEFORE UPDATE OF state ON runs WHEN NEW.state = 'reported'
			BEGIN SELECT RAISE(ABORT, 'injected fault'); END`)
		close(hold)
		r.noBackground()
		if got := r.run(RunID("a1", 1)).State; got != model.RunWorking || r.harness.failures() == 0 {
			t.Fatalf("run = %s with %d failed steps, want %s and a failed take", got, r.harness.failures(), model.RunWorking)
		}
		r.sqlOnLoop(`DROP TRIGGER fault_take`)
		return r
	}
	asked := func(t *testing.T, r *mergeRig) {
		t.Helper()
		r.noBackground()
		if got := r.task("a1").State; got != model.TaskNeedsOwner {
			t.Errorf("task = %s with run %s, want %s", got, r.run(RunID("a1", 1)).State, model.TaskNeedsOwner)
		}
	}

	t.Run("SP-38_a_failed_take_is_retried", func(t *testing.T) {
		r := failedTake(t)
		r.advance(RetryAfter)
		asked(t, r)
	})

	t.Run("SP-38_a_restart_before_the_take_still_takes_it", func(t *testing.T) {
		r := failedTake(t)
		r.restart()
		asked(t, r)
	})
}
