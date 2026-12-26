package sched

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

func idle() runtime.RunEvent { return runtime.RunEvent{Type: runtime.RunEventIdle} }

// alive checks that the run was not ended and that its timeout looks again after now.
func (h *harness) alive(run model.Run) {
	h.t.Helper()
	if got := h.run(run.ID).State; got.Terminal() {
		h.t.Fatalf("run %s = %s, want it alive", run.ID, got)
	}
	if due, ok := h.timers(run.TaskID)[TimerTimeout]; !ok || !due.After(h.clk.Now()) {
		h.t.Fatalf("timeout timer of %s = %v (armed %t), want one after %v", run.TaskID, due, ok, h.clk.Now())
	}
}

func TestTimeout(t *testing.T) {
	parallel(t)
	t.Run("WD-1_no_heartbeat_or_result_for_worker_timeout_ends_the_run", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].Budgets.MaxRunsPerTask = 1
		h := newHarness(t, cfg)
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, idle())
		h.advance(stallAfter)
		if got := h.run(run.ID).State; got != model.RunStalled {
			t.Fatalf("run after %v = %s, want stalled", stallAfter, got)
		}
		h.advance(workerTimeout - stallAfter)
		if got := h.run(run.ID).State; got != model.RunTimedOut {
			t.Fatalf("run after %v = %s, want timed_out", workerTimeout, got)
		}
		if got := h.task("a1").State; got != model.TaskFailed {
			t.Errorf("task = %s, want failed", got)
		}
		if got := h.events("a1", model.EventRunState); !strings.HasPrefix(got[len(got)-1], TimeoutDetail) {
			t.Errorf("run detail = %q, want the %q detail", got[len(got)-1], TimeoutDetail)
		}
		if got := h.timers("a1"); len(got) != 0 {
			t.Errorf("timers = %v, want none", got)
		}
		if !strings.Contains(h.logs.String(), "timed out") {
			t.Errorf("logs lack the timeout line:\n%s", h.logs)
		}
	})

	t.Run("WD-1_heartbeat_moves_the_timeout", func(t *testing.T) {
		// A stall_after past half the timeout keeps the second stall (AW-10) out of this test.
		stall := workerTimeout/2 + 5*time.Minute
		cfg := testConfig()
		cfg.Projects[0].StallAfter = config.Duration(stall)
		h := newHarness(t, cfg)
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, idle())
		h.advance(stall)
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventProgress, Project: projAlpha, TaskID: "a1",
				RunID: run.ID, Detail: "tests green"})
			return err
		})
		h.quiet()
		if got := h.run(run.ID).State; got != model.RunWorking {
			t.Fatalf("run after progress = %s, want working", got)
		}
		h.advance(workerTimeout - stall)
		h.alive(run)
		if due := h.timers("a1")[TimerTimeout]; !due.Equal(epoch.Add(stall + workerTimeout)) {
			t.Errorf("timeout due %v, want one timeout after the progress", due)
		}
	})

	t.Run("WD-1_result_disarms_the_timers", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventStalled, Reason: runtime.StallQuiet})
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetRunResult(ctx, run.ID, model.Result{Kind: model.ResultDonePR, PR: prNumber})
		})
		h.until(h.taskIn("a1", model.TaskGating))
		h.quiet()
		if got := h.timers("a1"); len(got) != 0 {
			t.Errorf("timers = %v, want none after the result", got)
		}
		h.advance(2 * workerTimeout)
		if got := h.run(run.ID).State; got != model.RunReported {
			t.Errorf("run = %s, want reported", got)
		}
	})
}

func TestTimeoutSpared(t *testing.T) {
	parallel(t)
	for _, tc := range []struct {
		name  string
		setup func(h *harness, run model.Run)
	}{
		{"WD-2_working_worker", func(h *harness, run model.Run) {
			h.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventWorking})
		}},
		{"WD-2_worker_blocked_on_a_dialog", func(h *harness, run model.Run) {
			h.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventDialog, Dialog: "trust?"})
		}},
		{"WD-2_held_merge_lock", func(h *harness, run model.Run) {
			h.send(run.Worker.Agent, idle())
			err := h.st.AcquireLock(h.t.Context(), store.LockRequest{Project: projAlpha, Holder: string(run.TaskID),
				Lease: 3 * workerTimeout})
			if err != nil {
				h.t.Fatal(err)
			}
		}},
		{"WD-3_FP-6_unreachable_runtime", func(h *harness, run model.Run) {
			h.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventUnreachable, Err: runtime.ErrUnreachable})
		}},
		{"WD-3_FP-6_event_stream_ended_without_gone", func(h *harness, run model.Run) {
			h.send(run.Worker.Agent, idle())
			h.closeFeed(run.Worker.Agent)
		}},
		{"WD-3_FP-6_no_event_yet", func(*harness, model.Run) {}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, testConfig())
			h.start()
			run := h.startOwner("a1")
			tc.setup(h, run)
			h.advance(workerTimeout)
			h.alive(run)
			if !strings.Contains(h.logs.String(), "worker timeout spared") {
				t.Errorf("logs lack the spared line:\n%s", h.logs)
			}
		})
	}
}

func TestTimeoutSparesTheBackgroundFooter(t *testing.T) {
	parallel(t)
	t.Run("WD-2_own_bg_footer_up_to_180_min", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].Budgets.MaxRunsPerTask = 1
		h := newHarness(t, cfg)
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventStalled, Reason: runtime.StallBGShell})
		h.advance(workerTimeout)
		h.alive(run)
		h.advance(BGFooterMax - workerTimeout - time.Minute)
		h.alive(run)
		h.advance(time.Minute)
		if got := h.run(run.ID).State; got != model.RunTimedOut {
			t.Errorf("run after %v of footer = %s, want timed_out", BGFooterMax, got)
		}
	})

	t.Run("WD-2_footer_gone_ends_the_spare", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].Budgets.MaxRunsPerTask = 1
		h := newHarness(t, cfg)
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventStalled, Reason: runtime.StallBGShell})
		h.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventStalled, Reason: runtime.StallQuiet})
		h.advance(workerTimeout)
		if got := h.run(run.ID).State; got != model.RunTimedOut {
			t.Errorf("run = %s, want timed_out once the footer is gone", got)
		}
	})
}

func TestSpawnFailed(t *testing.T) {
	parallel(t)
	t.Run("SP-8_failed_spawn_is_a_run_row_and_the_next_number_skips_it", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.rt.startErr = errors.New("herdr: no pane")
		h.start()
		h.addTask(ownerTask("a1"))
		h.until(h.runIn(RunID("a1", 1), model.RunFailed))
		if got := h.task("a1").State; got != model.TaskFailed {
			t.Errorf("task = %s, want failed", got)
		}
		want := SpawnFailedDetail + AgentName("a1", 1)
		if got := h.events("a1", model.EventRunState); !strings.HasPrefix(got[len(got)-1], want) {
			t.Errorf("run detail = %q, want it to start with %q", got[len(got)-1], want)
		}
		if !strings.Contains(h.logs.String(), "spawn failed") {
			t.Errorf("logs lack the spawn failed line:\n%s", h.logs)
		}
		h.rt.mu.Lock()
		h.rt.startErr = nil
		h.rt.mu.Unlock()
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskState(ctx, "a1", model.TaskQueued, "retry")
		})
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
		if got := h.run(RunID("a1", 2)); got.Number != 2 || got.Worker.Agent != AgentName("a1", 2) {
			t.Errorf("second run = number %d agent %q, want 2 and %q", got.Number, got.Worker.Agent, AgentName("a1", 2))
		}
	})
}

func TestStopIsNoFailure(t *testing.T) {
	parallel(t)
	t.Run("stop_during_the_pick_leaves_the_task_queued", func(t *testing.T) {
		h := newHarness(t, testConfig())
		in := blockedPick(h)
		h.start()
		h.addTask(model.Task{ID: "a1", Title: titleLoop})
		h.await(in)
		h.stop()
		if got := h.task("a1").State; got != model.TaskQueued {
			t.Errorf("task = %s, want queued", got)
		}
	})

	t.Run("stop_during_the_start_fails_nothing", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.rt.block = true
		h.start()
		h.addTask(ownerTask("a1"))
		h.awaitStart(AgentName("a1", 1))
		h.stop()
		if got := h.run(RunID("a1", 1)).State; got != model.RunStarting {
			t.Errorf("run = %s, want starting", got)
		}
		if got := h.task("a1").State; got != model.TaskRunning {
			t.Errorf("task = %s, want running", got)
		}
	})
}

func background() runtime.RunEvent { return runtime.RunEvent{Type: runtime.RunEventBackground} }

// grewBackground is the event of a background hold whose pane output changed.
func grewBackground() runtime.RunEvent {
	return runtime.RunEvent{Type: runtime.RunEventBackground, Grew: true}
}

func TestStallSparesOwnBackgroundWork(t *testing.T) {
	parallel(t)
	t.Run("AW-29_growing_background_output_keeps_the_run_alive_past_180_min", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].WorkerTimeout = config.Duration(4 * BGFooterMax)
		cfg.Projects[0].WorkerMaxWall = config.Duration(4 * BGFooterMax)
		h := newHarness(t, cfg)
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventWorking})
		h.send(run.Worker.Agent, background())
		for range 4 * int(BGFooterMax/stallAfter) {
			h.advance(stallAfter / 2)
			h.send(run.Worker.Agent, grewBackground())
		}
		if got := h.run(run.ID); got.State != model.RunWorking || got.Budget.Stalls != 0 {
			t.Fatalf("run = %s with %d stalls, want working with none", got.State, got.Budget.Stalls)
		}
		if got := h.rt.sent(run.Worker.Agent); len(got) != 0 {
			t.Errorf("prompts = %q, want no nudge while its background output grows", got)
		}
	})

	t.Run("AW-29_a_spared_stall_is_one_progress_event_with_the_reason", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].StallAfter = config.Duration(30 * time.Minute)
		h := newHarness(t, cfg)
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventWorking})
		h.send(run.Worker.Agent, background())
		h.advance(15 * time.Minute)
		h.send(run.Worker.Agent, grewBackground())
		h.advance(15 * time.Minute)
		if got := h.run(run.ID); got.State != model.RunWorking || got.Budget.Stalls != 0 {
			t.Fatalf("run = %s with %d stalls at 30 min, want working with none", got.State, got.Budget.Stalls)
		}
		if diff := cmp.Diff([]string{model.ProgressStallSparedBG}, h.events("a1", model.EventProgress)); diff != "" {
			t.Errorf("progress events at 30 min (-want +got):\n%s", diff)
		}
		h.advance(30 * time.Minute)
		if got := h.run(run.ID); got.State != model.RunStalled || got.Budget.Stalls != 1 {
			t.Errorf("run = %s with %d stalls after silent output past a second stall_after, want stalled with one",
				got.State, got.Budget.Stalls)
		}
	})

	t.Run("AW-29_silent_background_output_stalls_after_stall_after_and_names_what_it_saw", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventWorking})
		h.send(run.Worker.Agent, background())
		h.advance(stallAfter - time.Second)
		if got := h.run(run.ID); got.Budget.Stalls != 0 {
			t.Fatalf("run before stall_after = %s with %d stalls, want none", got.State, got.Budget.Stalls)
		}
		h.advance(time.Second)
		got := h.run(run.ID)
		if got.State != model.RunStalled || got.Budget.Stalls != 1 {
			t.Fatalf("run = %s with %d stalls, want stalled with one", got.State, got.Budget.Stalls)
		}
		want := "stalled: no heartbeat for 10m0s; background work held it, its pane output did not change for 10m0s"
		if d := h.events("a1", model.EventRunState); !slices.Contains(d, want) {
			t.Errorf("run_state details = %q, want one %q", d, want)
		}
		if got := h.nudged(run.Worker.Agent, 1); !cmp.Equal(got, []string{nudgeText(t, prompt.NudgeStall)}) {
			t.Errorf("prompts = %q, want the stall nudge", got)
		}
	})

	t.Run("AW-29_a_project_stall_after_sets_the_silent_window", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].StallAfter = config.Duration(2 * stallAfter)
		h := newHarness(t, cfg)
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, background())
		h.advance(2*stallAfter - time.Second)
		if got := h.run(run.ID); got.Budget.Stalls != 0 {
			t.Fatalf("run before 2 stall_after = %s with %d stalls, want none", got.State, got.Budget.Stalls)
		}
		h.advance(time.Second)
		if got := h.run(run.ID); got.Budget.Stalls != 1 {
			t.Errorf("run after 2 stall_after has %d stalls, want 1", got.Budget.Stalls)
		}
	})

	t.Run("AW-29_background_work_ended_stalls_after_stall_after", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, background())
		h.advance(stallAfter / 2)
		h.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventWorking})
		h.advance(stallAfter)
		if got := h.run(run.ID); got.State != model.RunStalled || got.Budget.Stalls != 1 {
			t.Errorf("run = %s with %d stalls, want stalled with one", got.State, got.Budget.Stalls)
		}
	})

	t.Run("AW-29_timeout_spares_own_background_work", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, background())
		h.advance(workerTimeout)
		h.alive(run)
		if !strings.Contains(h.logs.String(), "worker timeout spared") {
			t.Errorf("logs lack the spared line:\n%s", h.logs)
		}
	})
}

func TestStallSparesTheOwnerWait(t *testing.T) {
	parallel(t)
	t.Run("AW-10_dialog_open_past_stall_after_is_not_stalled", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, pushDialogEvent())
		h.advance(2 * stallAfter)
		if got := h.run(run.ID); got.State != model.RunWorking || got.Budget.Stalls != 0 {
			t.Fatalf("run = %s with %d stalls, want working with none", got.State, got.Budget.Stalls)
		}
		if got := h.rt.sent(run.Worker.Agent); len(got) != 0 {
			t.Errorf("prompts = %q, want no nudge while the owner is asked", got)
		}
		if due, ok := h.timers("a1")[TimerStall]; !ok || !due.After(h.clk.Now()) {
			t.Errorf("stall timer = %v (armed %t), want one after %v", due, ok, h.clk.Now())
		}
		if !strings.Contains(h.logs.String(), "stall spared") {
			t.Errorf("logs lack the spared line:\n%s", h.logs)
		}
	})

	t.Run("AW-10_open_question_past_stall_after_is_not_stalled", func(t *testing.T) {
		h := newHarness(t, testConfig())
		svc := h.withOwner()
		h.start()
		run := h.startOwner("a1")
		if _, err := svc.Ask(h.t.Context(), model.OwnerQuestion{Cause: model.StopOther, TaskID: "a1", RunID: run.ID,
			Question: "ship now?", Options: []model.Option{{Label: "now"}, {Label: "later"}}}); err != nil {
			t.Fatal(err)
		}
		h.advance(2 * stallAfter)
		if got := h.run(run.ID); got.Budget.Stalls != 0 {
			t.Errorf("run = %s with %d stalls, want none", got.State, got.Budget.Stalls)
		}
		if got := h.rt.sent(run.Worker.Agent); len(got) != 0 {
			t.Errorf("prompts = %q, want no nudge while the owner is asked", got)
		}
		if !strings.Contains(h.logs.String(), "stall spared") {
			t.Errorf("logs lack the spared line:\n%s", h.logs)
		}
	})

	t.Run("AW-10_answered_dialog_then_progress_is_not_stalled", func(t *testing.T) {
		h := newHarness(t, testConfig())
		svc := h.withOwner()
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, pushDialogEvent())
		h.advance(stallAfter)
		if _, err := svc.Answer(h.t.Context(), "a1", "1", owner.Ref{}); err != nil {
			t.Fatal(err)
		}
		h.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventWorking})
		h.advance(stallAfter / 2)
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventProgress, Project: projAlpha, TaskID: "a1",
				RunID: run.ID, Detail: "pushed"})
			return err
		})
		h.advance(stallAfter - time.Minute)
		if got := h.run(run.ID); got.State != model.RunWorking || got.Budget.Stalls != 0 {
			t.Errorf("run = %s with %d stalls, want working with none", got.State, got.Budget.Stalls)
		}
		if got := h.rt.sent(run.Worker.Agent); len(got) != 0 {
			t.Errorf("prompts = %q, want none", got)
		}
	})

	t.Run("AW-10_answered_dialog_then_a_real_stall_is_nudged", func(t *testing.T) {
		h := newHarness(t, testConfig())
		svc := h.withOwner()
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, pushDialogEvent())
		h.advance(stallAfter + time.Minute)
		if _, err := svc.Answer(h.t.Context(), "a1", "1", owner.Ref{}); err != nil {
			t.Fatal(err)
		}
		h.quiet() // the loop applied the answer before the clock moves
		h.advance(stallAfter - time.Minute)
		if got := h.rt.sent(run.Worker.Agent); len(got) != 0 {
			t.Fatalf("prompts %v after the answer = %q, want none yet", stallAfter-time.Minute, got)
		}
		h.advance(time.Minute)
		if got := h.nudged(run.Worker.Agent, 1); !cmp.Equal(got, []string{nudgeText(t, prompt.NudgeStall)}) {
			t.Errorf("prompts one stall_after after the answer = %q, want one stall nudge", got)
		}
		if got := h.run(run.ID); got.State != model.RunStalled || got.Budget.Stalls != 1 {
			t.Errorf("run = %s with %d stalls, want stalled with 1", got.State, got.Budget.Stalls)
		}
	})

	t.Run("AW-10_unreadable_question_never_stalls", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		h.start()
		run := h.startOwner("a1")
		h.advance(stallAfter - time.Minute)
		h.sql(`DROP TABLE owner_questions`)
		h.clk.Advance(time.Minute)
		h.until(h.logged(stepFailed))
		if got := h.run(run.ID); got.State != model.RunWorking || got.Budget.Stalls != 0 {
			t.Errorf("run = %s with %d stalls, want working with none", got.State, got.Budget.Stalls)
		}
		if got := h.rt.sent(run.Worker.Agent); len(got) != 0 {
			t.Errorf("prompts = %q, want no nudge on an unreadable store", got)
		}
	})
}
