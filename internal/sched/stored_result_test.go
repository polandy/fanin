package sched

import (
	"context"
	"testing"

	"github.com/polandy/fanin/internal/clock"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// fixRound reports the PR, lets a red gate send the run back to work and returns the run: it works with its first
// result still stored and the task runs, as in a fix round (AW-57).
func fixRound(t *testing.T) (*mergeRig, model.Run) {
	t.Helper()
	r := policyRig(t, config.MergePolicyGo, nil, forge.KindGitHub, codeFile)
	r.drainSw = drain.New()
	r.start()
	run := r.readyPR()
	r.f.answer(redPR())
	r.goMerge("a1")
	r.until(r.taskIn("a1", model.TaskRunning))
	run = r.run(run.ID)
	if run.Result == nil || run.State.Terminal() {
		t.Fatalf("run = %s result %v, want a live run holding its result", run.State, run.Result)
	}
	// the red-gate fix prompt is sent in the background; count it before a test takes its baseline
	r.until(func() bool { return len(r.rt.sent(run.Worker.Agent)) > 0 })
	return r, run
}

// blockedNoStatus is the task detail of a worker judged to have stopped without a result.
func blockedNoStatus(agent string) string {
	return BlockedDetail + agent + ": " + NoStatus + "; unpushed: none; tail: "
}

func TestStoredResultIsGated(t *testing.T) {
	parallel(t)
	t.Run("AW-57_a_stop_with_a_stored_result_is_gated_not_blocked", func(t *testing.T) {
		r, run := fixRound(t)
		before := len(r.rt.sent(run.Worker.Agent))
		r.f.answer(movedPR())
		r.send(run.Worker.Agent, idle())
		r.verdicts(2)
		if got := r.task("a1").State; got == model.TaskNeedsOwner {
			t.Errorf("task = %s, want it gated again", got)
		}
		if got := len(r.rt.sent(run.Worker.Agent)); got != before {
			t.Errorf("prompts = %d, want %d: a reported run gets no nudge", got, before)
		}
	})

	t.Run("AW-57_a_report_during_the_stop_hook_then_idle_is_gated", func(t *testing.T) {
		r, run := fixRound(t)
		end, err := r.drainSw.BeginVerify(string(run.ID))
		if err != nil {
			t.Fatal(err)
		}
		r.f.answer(movedPR())
		r.send(run.Worker.Agent, idle())
		end()
		r.advance(FooterWait(r.cfg.Projects[0]))
		r.verdicts(2)
		if got := r.task("a1").State; got == model.TaskNeedsOwner {
			t.Errorf("task = %s, want it gated again", got)
		}
	})

	t.Run("AW-57_a_stored_result_then_two_stop_hooks_is_gated", func(t *testing.T) {
		r, run := fixRound(t)
		before := len(r.rt.sent(run.Worker.Agent))
		r.f.answer(movedPR())
		r.send(run.Worker.Agent, idle())
		r.verdicts(2)
		r.send(run.Worker.Agent, idle())
		r.quiet()
		if got := r.task("a1").State; got == model.TaskNeedsOwner {
			t.Errorf("task = %s after the second stop, want it left gated", got)
		}
		if got := len(r.rt.sent(run.Worker.Agent)); got != before {
			t.Errorf("prompts = %d, want %d: a reported run gets no nudge", got, before)
		}
	})

	t.Run("AW-57_a_stop_without_a_stored_result_still_blocks", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.silentStop(h.startOwner("a1"))
	})

	t.Run("AW-57_a_blocked_task_whose_run_holds_a_result_is_gated_on_start", func(t *testing.T) {
		r, run := fixRound(t)
		r.stop()
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskState(ctx, "a1", model.TaskNeedsOwner, blockedNoStatus(run.Worker.Agent))
		})
		r.f.answer(movedPR())
		r.restartWith(func(*fakeRuntime) {})
		r.verdicts(2)
		if got := r.task("a1").State; got == model.TaskNeedsOwner {
			t.Errorf("task = %s, want it gated again after the start", got)
		}
	})

	t.Run("AW-57_a_blocked_task_without_a_stored_result_stays_blocked_on_start", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.silentStop(h.startOwner("a1"))
		h.stop()
		h.restartWith(func(*fakeRuntime) {})
		h.quiet()
		if got := h.task("a1").State; got != model.TaskNeedsOwner {
			t.Errorf("task = %s, want %s", got, model.TaskNeedsOwner)
		}
	})
}

func TestResumeBlockedFails(t *testing.T) {
	t.Run("AW-57_an_unreadable_store_fails_the_recovery", func(t *testing.T) {
		clk := clock.NewManual(epoch)
		s := loopSched(t, closedStore(t, clk), clk)
		if err := s.resumeBlocked(t.Context(), mergeConfig().Projects[0], model.Task{ID: "a1"}); err == nil {
			t.Error("resumeBlocked on a closed store = nil, want an error")
		}
	})
}
