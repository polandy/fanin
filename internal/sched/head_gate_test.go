package sched

import (
	"context"
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
)

// pushedRig is a PR task whose first head went red and whose run works again, so no report is due; a pending
// head keeps the task gating.
func pushedRig(t *testing.T) (*mergeRig, model.Run) {
	t.Helper()
	cfg := mergeConfig()
	cfg.Projects[0].Gate = gateConfig().Projects[0].Gate
	r := prRig(t, cfg)
	r.start()
	run := r.startPR("a1", "")
	r.reviewRound(run, 1)
	if got := len(r.events("a1", model.EventGateStarted)); got != 1 {
		t.Fatalf("gate starts after the red round = %d, want 1", got)
	}
	return r, run
}

// gateStarts waits until the task has n gate_started events.
func (r *mergeRig) gateStarts(n int) {
	r.t.Helper()
	r.until(func() bool { return len(r.events("a1", model.EventGateStarted)) >= n })
}

// headSeen hands a push of branch in project to the scheduler as the webhook does and waits until the loop took it.
func (h *harness) headSeen(project, branch string) {
	h.t.Helper()
	errc := make(chan error, 1)
	go func() { errc <- h.s.HeadSeen(h.t.Context(), project, branch) }()
	for {
		select {
		case err := <-errc:
			if err != nil {
				h.t.Fatalf("HeadSeen = %v, want nil", err)
			}
			return
		case <-h.waiting:
		case err := <-h.done:
			h.t.Fatalf("Run returned early: %v", err)
		}
	}
}

// wantGateStarts checks, once the loop is quiet, that the task has n gate_started events.
func (r *mergeRig) wantGateStarts(n int) {
	r.t.Helper()
	r.quiet()
	if got := r.events("a1", model.EventGateStarted); len(got) != n {
		r.t.Errorf("gate starts = %v, want %d", got, n)
	}
}

func TestHeadGate(t *testing.T) {
	parallel(t)
	t.Run("GH-39_a_push_without_a_report_starts_the_gate_within_one_reconcile_pass", func(t *testing.T) {
		r, run := pushedRig(t)
		r.f.answer(headed(greenPR(), headSecond))
		r.advance(ReconcileEvery)
		r.gateStarts(2)
		r.until(r.taskIn("a1", model.TaskDone))
		r.wantGateStarts(2)
		if got := r.loopOf("a1").GatedHead; got != "" {
			t.Errorf("gated head of a done task = %q, want dropped", got)
		}
		if got := r.run(run.ID).State; got != model.RunSucceeded {
			t.Errorf("run = %s, want %s", got, model.RunSucceeded)
		}
	})

	t.Run("GH-39_the_gate_start_records_the_gated_head", func(t *testing.T) {
		r, _ := pushedRig(t)
		r.f.answer(headed(pendingPR(), headSecond))
		r.advance(ReconcileEvery)
		r.gateStarts(2)
		r.until(func() bool { return r.loopOf("a1").Gate != nil })
		if got := r.loopOf("a1").GatedHead; got != headSecond {
			t.Errorf("gated head = %q, want head2", got)
		}
	})

	t.Run("GH-39_the_same_head_on_a_running_task_starts_nothing", func(t *testing.T) {
		r, run := pushedRig(t)
		r.advance(ReconcileEvery)
		r.wantGateStarts(1)
		if got := r.run(run.ID).State; got != model.RunWorking {
			t.Errorf("run = %s, want %s", got, model.RunWorking)
		}
	})

	t.Run("GH-61_a_fix_push_after_a_nudge_gates_again_without_a_report", func(t *testing.T) {
		r, _ := pushedRig(t)
		before := len(r.events("a1", model.EventResultReported))
		r.f.answer(headed(greenPR(), headSecond))
		r.advance(ReconcileEvery)
		r.gateStarts(2)
		r.until(r.taskIn("a1", model.TaskDone))
		if got := len(r.events("a1", model.EventResultReported)); got != before {
			t.Errorf("result_reported events = %d, want %d: the re-gate needs no report", got, before)
		}
	})

	t.Run("GH-40_webhook_and_reconcile_on_the_same_head_start_one_gate_turn", func(t *testing.T) {
		r, _ := pushedRig(t)
		r.f.answer(headed(pendingPR(), headSecond))
		r.headSeen(projAlpha, headBranch)
		r.gateStarts(2)
		r.advance(ReconcileEvery)
		r.headSeen(projAlpha, headBranch)
		r.wantGateStarts(2)
	})

	t.Run("GH-40_a_push_during_a_head_read_in_flight_is_read_again", func(t *testing.T) {
		r, _ := pushedRig(t)
		before := r.f.prReads()
		r.f.mu.Lock()
		r.advance(ReconcileEvery)
		r.headSeen(projAlpha, headBranch)
		r.f.mu.Unlock()
		r.until(func() bool { return r.f.prReads()-before >= 2 })
		r.quiet()
		if got := r.f.prReads() - before; got != 2 {
			t.Errorf("forge reads = %d, want 2: the poll and the read of the push that came during it", got)
		}
	})

	t.Run("GH-40_a_second_gate_start_of_the_gated_head_starts_no_turn", func(t *testing.T) {
		r, run := pushedRig(t)
		r.f.answer(headed(pendingPR(), headSecond))
		r.headSeen(projAlpha, headBranch)
		r.gateStarts(2)
		r.until(func() bool { return r.loopOf("a1").Gate != nil })
		head := headed(pendingPR(), headSecond)
		var err error
		r.onLoop(func(ctx context.Context) { err = r.s.startGate(ctx, r.alpha(), run, prNumber, &head) })
		if err != nil {
			t.Fatalf("startGate = %v, want nil", err)
		}
		r.wantGateStarts(2)
	})

	t.Run("GH-40_a_push_of_another_branch_starts_nothing", func(t *testing.T) {
		r, _ := pushedRig(t)
		r.f.answer(headed(pendingPR(), headSecond))
		r.headSeen(projAlpha, "feat/other")
		r.wantGateStarts(1)
	})

	t.Run("GH-40_a_new_head_on_a_gating_task_starts_a_new_gate_turn", func(t *testing.T) {
		r, _ := pushedRig(t)
		r.f.answer(headed(pendingPR(), headSecond))
		r.headSeen(projAlpha, headBranch)
		r.gateStarts(2)
		r.until(func() bool { return r.loopOf("a1").Gate != nil })
		r.f.answer(headed(greenPR(), "head3"))
		r.headSeen(projAlpha, headBranch)
		r.gateStarts(3)
		r.until(r.taskIn("a1", model.TaskDone))
		r.wantGateStarts(3)
	})

	t.Run("GH-40_a_new_head_on_a_held_gating_task_starts_no_turn", func(t *testing.T) {
		r, _ := pushedRig(t)
		r.f.answer(headed(pendingPR(), headSecond))
		r.headSeen(projAlpha, headBranch)
		r.gateStarts(2)
		r.until(func() bool { return r.loopOf("a1").Gate != nil })
		// The push is read only by an idle task, so the held check is what refuses the turn.
		r.onLoopUntil(func() bool { return r.s.busy["a1"] == turnIdle })
		r.onLoop(func(context.Context) { r.s.held["a1"] = mergeJob{} })
		r.f.answer(headed(greenPR(), "head3"))
		reads := r.f.prReads()
		r.headSeen(projAlpha, headBranch)
		r.until(func() bool { return r.f.prReads() > reads })
		r.noBackground()
		r.wantGateStarts(2)
	})

	t.Run("GH-41_done_pr_after_the_head_gate_starts_no_second_turn", func(t *testing.T) {
		r, run := pushedRig(t)
		r.f.answer(headed(pendingPR(), headSecond))
		r.advance(ReconcileEvery)
		r.gateStarts(2)
		r.until(func() bool { return r.loopOf("a1").Gate != nil })
		r.report(run, donePR)
		r.wantGateStarts(2)
		if !r.taskIn("a1", model.TaskGating)() {
			t.Errorf("task = %s, want %s", r.task("a1").State, model.TaskGating)
		}
	})

	t.Run("GH-42_an_unreadable_head_starts_nothing_and_logs_an_error", func(t *testing.T) {
		r, run := pushedRig(t)
		r.f.mu.Lock()
		r.f.prs, r.f.errs, r.f.reads = []forge.PR{{}}, []error{errors.New("forge down")}, 0
		r.f.mu.Unlock()
		r.advance(ReconcileEvery)
		r.until(r.logged(HeadUnreadableLog))
		r.wantGateStarts(1)
		if got := r.task("a1").State; got != model.TaskRunning {
			t.Errorf("task = %s, want %s", got, model.TaskRunning)
		}
		if got := r.run(run.ID).State; got != model.RunWorking {
			t.Errorf("run = %s, want %s", got, model.RunWorking)
		}
		if got := len(r.events("a1", model.EventGateVerdict)); got != 1 {
			t.Errorf("gate verdicts = %d, want only the red one", got)
		}
	})

	t.Run("GH-42_a_head_read_in_flight_counts_as_background_work", func(t *testing.T) {
		r, _ := pushedRig(t)
		r.f.mu.Lock()
		r.advance(ReconcileEvery)
		inFlight := r.s.background.Load()
		r.f.mu.Unlock()
		if inFlight == 0 {
			t.Error("background = 0 while the head read waits on the forge, want it counted")
		}
		r.quiet()
	})

	t.Run("GH-42_an_unreadable_gate_starts_nothing_and_logs_an_error", func(t *testing.T) {
		r, _ := pushedRig(t)
		r.gates.(*fakeGates).err = errors.New("no forge")
		r.advance(ReconcileEvery)
		r.until(r.logged(HeadUnreadableLog))
		r.wantGateStarts(1)
	})

	t.Run("GH-43_gated_head_survives_a_restart_and_no_turn_starts_twice", func(t *testing.T) {
		r, _ := pushedRig(t)
		r.f.answer(headed(pendingPR(), headSecond))
		r.advance(ReconcileEvery)
		r.gateStarts(2)
		r.until(func() bool { return r.loopOf("a1").Gate != nil })
		r.restart()
		if got := r.loopOf("a1").GatedHead; got != headSecond {
			t.Errorf("gated head after restart = %q, want head2", got)
		}
		r.advance(ReconcileEvery)
		r.headSeen(projAlpha, headBranch)
		r.wantGateStarts(2)
	})

	t.Run("GH-43_a_running_task_keeps_its_gated_head_over_a_restart", func(t *testing.T) {
		r, _ := pushedRig(t)
		r.restart()
		r.advance(ReconcileEvery)
		r.wantGateStarts(1)
	})
}

func TestHeadSeenUnknownProject(t *testing.T) {
	r := prRig(t, mergeConfig())
	r.start()
	r.headSeen("nope", headBranch)
	r.quiet()
}
