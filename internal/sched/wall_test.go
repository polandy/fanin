package sched

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

// wallMax is the worker_max_wall of wallConfig, past one worker_timeout.
const wallMax = 90 * time.Minute

// wallReason is the handover reason of a run that reached wallMax.
const wallReason = "wall time spent: running for 1h30m0s, limit 1h30m0s"

// wallConfig sets alpha's worker_max_wall to wallMax; a stall_after past it keeps the stall ladder out.
func wallConfig() config.Config {
	cfg := testConfig()
	cfg.Projects[0].WorkerMaxWall = config.Duration(wallMax)
	cfg.Projects[0].StallAfter = config.Duration(2 * wallMax)
	return cfg
}

func (h *harness) progress(run model.Run) {
	h.t.Helper()
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventProgress, Project: projAlpha, TaskID: run.TaskID,
			RunID: run.ID, Detail: "still going"})
		return err
	})
	h.quiet()
}

func TestWorkerMaxWall(t *testing.T) {
	parallel(t)
	for _, tc := range []struct {
		name string
		keep func(h *harness, run model.Run)
	}{
		{"working_status", func(h *harness, run model.Run) {
			h.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventWorking})
		}},
		{"steady_progress", func(h *harness, run model.Run) {
			h.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventWorking})
			h.advance(50 * time.Minute)
			h.progress(run)
		}},
	} {
		t.Run("WD-5_"+tc.name+"_past_worker_max_wall_hands_over", func(t *testing.T) {
			h := newHarness(t, wallConfig())
			h.start()
			run := h.startOwner("a1")
			h.tx(func(ctx context.Context, tx *store.Tx) error { return tx.SetRunBranch(ctx, run.ID, branchA1) })
			tc.keep(h, run)
			h.advance(workerTimeout - (h.clk.Now().Sub(epoch)))
			h.alive(run)
			if due := h.timers("a1")[TimerTimeout]; due.After(epoch.Add(wallMax)) {
				t.Errorf("timeout due %v, want it at the wall %v at the latest", due, epoch.Add(wallMax))
			}
			h.advance(epoch.Add(wallMax).Sub(h.clk.Now()))
			next := RunID("a1", 2)
			h.until(h.runIn(next, model.RunWorking))
			if got := h.run(run.ID).State; got != model.RunRolledOver {
				t.Errorf("spent run = %s, want rolled_over", got)
			}
			if got := h.events("a1", model.EventRunState); !slices.Contains(got, RolledOverDetail+wallReason) {
				t.Errorf("run details = %q, want %q", got, RolledOverDetail+wallReason)
			}
			got := h.startSpec(AgentName("a1", 2)).Prompt
			for _, want := range []string{"Run 1 of this task ended: " + wallReason, "### Branch\n\n`feat/a1`"} {
				if !strings.Contains(got, want) {
					t.Errorf("next prompt lacks %q:\n%s", want, got)
				}
			}
		})
	}

	t.Run("WD-5_wall_counts_from_the_run_start", func(t *testing.T) {
		h := newHarness(t, wallConfig())
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventWorking})
		h.advance(workerTimeout)
		h.alive(run)
		h.advance(wallMax - workerTimeout)
		next := RunID("a1", 2)
		h.until(h.runIn(next, model.RunWorking))
		if due := h.timers("a1")[TimerTimeout]; !due.Equal(h.clk.Now().Add(workerTimeout)) {
			t.Errorf("next run's timeout due %v, want one timeout after its start", due)
		}
	})

	t.Run("WD-5_after_max_runs_per_task_the_task_pauses", func(t *testing.T) {
		cfg := wallConfig()
		cfg.Projects[0].Budgets.MaxRunsPerTask = 1
		h := newHarness(t, cfg)
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventWorking})
		h.advance(workerTimeout)
		h.advance(wallMax - workerTimeout)
		h.until(h.taskIn("a1", model.TaskPaused))
		want := "paused a1-1: " + wallReason + "; 1 of 1 runs used"
		if got := h.lastTaskDetail("a1"); got != want {
			t.Errorf("task detail = %q, want %q", got, want)
		}
		if got := h.run(run.ID).State; got != model.RunCanceled {
			t.Errorf("run = %s, want %s (AW-16)", got, model.RunCanceled)
		}
		h.until(h.stopped(run.Worker.Agent))
	})

	for _, tc := range []struct {
		name  string
		setup func(h *harness, run model.Run)
	}{
		{"dialog", func(h *harness, run model.Run) {
			h.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventDialog, Dialog: "trust?"})
		}},
		{"merge_lock", func(h *harness, run model.Run) {
			h.send(run.Worker.Agent, idle())
			if err := h.st.AcquireLock(h.t.Context(), store.LockRequest{Project: projAlpha,
				Holder: string(run.TaskID), Lease: 3 * wallMax}); err != nil {
				h.t.Fatal(err)
			}
			h.progress(run)
		}},
		{"unknown_status", func(h *harness, run model.Run) {
			h.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventUnreachable, Err: runtime.ErrUnreachable})
		}},
	} {
		t.Run("WD-5_wall_spares_a_run_with_"+tc.name, func(t *testing.T) {
			h := newHarness(t, wallConfig())
			h.start()
			run := h.startOwner("a1")
			tc.setup(h, run)
			h.advance(workerTimeout)
			h.advance(wallMax - workerTimeout)
			h.alive(run)
			if got := len(h.runs("a1")); got != 1 {
				t.Errorf("runs = %d, want no second run", got)
			}
		})
	}
}

func TestWorkerMaxWallFaults(t *testing.T) {
	parallel(t)
	t.Run("WD-5_unwritable_next_run_keeps_the_spent_run", func(t *testing.T) {
		h := newHarness(t, wallConfig())
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventWorking})
		h.advance(workerTimeout)
		h.fault("runs", "INSERT")
		h.clk.Advance(wallMax - workerTimeout)
		h.until(h.logged("hand run " + string(run.ID) + " over"))
		if got := h.run(run.ID).State; got != model.RunWorking {
			t.Errorf("run = %s, want working", got)
		}
		if got := len(h.runs("a1")); got != 1 {
			t.Errorf("runs = %d, want no second run", got)
		}
	})

	t.Run("WD-5_unreadable_lock_never_hands_over", func(t *testing.T) {
		h := newHarness(t, wallConfig())
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, idle())
		h.advance(50 * time.Minute)
		h.progress(run)
		h.advance(workerTimeout - 50*time.Minute)
		h.sql(`DROP TABLE project_locks`)
		h.clk.Advance(wallMax - workerTimeout)
		h.until(h.logged(stepFailed))
		if got := h.run(run.ID).State; got != model.RunWorking {
			t.Errorf("run = %s, want working", got)
		}
		if got := len(h.runs("a1")); got != 1 {
			t.Errorf("runs = %d, want no second run", got)
		}
	})
}

// timeoutReason is the handover reason of a run without a sign of work for workerTimeout.
var timeoutReason = TimeoutDetail + workerTimeout.String()

// idleOut lets run sit idle until its worker_timeout fires, past one stall.
func (h *harness) idleOut(run model.Run) {
	h.t.Helper()
	h.send(run.Worker.Agent, idle())
	h.advance(stallAfter)
	h.advance(workerTimeout - stallAfter)
}

func TestTimeoutHandOver(t *testing.T) {
	parallel(t)
	t.Run("WD-7_a_timeout_without_result_hands_over_while_runs_remain", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.idleOut(run)
		next := RunID("a1", 2)
		h.until(h.runIn(next, model.RunWorking))
		if got := h.run(run.ID).State; got != model.RunRolledOver {
			t.Errorf("timed out run = %s, want %s", got, model.RunRolledOver)
		}
		if got := h.task("a1").State; got != model.TaskRunning {
			t.Errorf("task = %s, want %s", got, model.TaskRunning)
		}
		if got := h.startSpec(AgentName("a1", 2)).Prompt; !strings.Contains(got, "Run 1 of this task ended: "+timeoutReason) {
			t.Errorf("next prompt lacks the timeout handover:\n%s", got)
		}
	})

	t.Run("WD-7_the_last_runs_timeout_fails_the_task", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].Budgets.MaxRunsPerTask = 2
		h := newHarness(t, cfg)
		h.start()
		run := h.startOwner("a1")
		h.idleOut(run)
		next := RunID("a1", 2)
		h.until(h.runIn(next, model.RunWorking))
		h.idleOut(h.run(next))
		h.until(h.taskIn("a1", model.TaskFailed))
		if got := h.run(next).State; got != model.RunTimedOut {
			t.Errorf("last run = %s, want %s", got, model.RunTimedOut)
		}
		if n := len(h.runs("a1")); n != 2 {
			t.Errorf("runs = %d, want 2", n)
		}
	})

	t.Run("WD-6_a_timeout_after_a_reported_done_pr_gates_the_pr", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetRunResult(ctx, run.ID, model.Result{Kind: model.ResultDonePR, PR: prNumber})
		})
		h.until(h.taskIn("a1", model.TaskGating))
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetRunState(ctx, run.ID, model.RunWorking, "fix nudge"); err != nil {
				return err
			}
			if err := tx.SetTaskState(ctx, "a1", model.TaskRunning, "fix nudge"); err != nil {
				return err
			}
			return armTimers(ctx, tx, h.cfg.Projects[0], "a1", h.clk.Now(), TimerStall, TimerTimeout)
		})
		h.quiet()
		h.idleOut(run)
		h.until(h.taskIn("a1", model.TaskGating))
		if got := h.run(run.ID).State; got != model.RunReported {
			t.Errorf("run = %s, want %s", got, model.RunReported)
		}
		if n := len(h.runs("a1")); n != 1 {
			t.Errorf("runs = %d, want the reported run only", n)
		}
		if got := h.events("a1", model.EventRunState); slices.ContainsFunc(got, func(d string) bool {
			return strings.HasPrefix(d, TimeoutDetail)
		}) {
			t.Errorf("run details = %q, want no timeout", got)
		}
	})
}

// wallRig is a harness of wallConfig whose one task a1 has the run each case brings to its wall.
type wallRig struct {
	*harness
	run model.Run
}

// to moves the clock to d after epoch.
func (r *wallRig) to(d time.Duration) {
	r.t.Helper()
	r.advance(epoch.Add(d).Sub(r.clk.Now()))
}

// work starts the run and lets its worker work.
func (r *wallRig) work() {
	r.t.Helper()
	r.run = r.startOwner("a1")
	r.working()
}

func (r *wallRig) working() {
	r.t.Helper()
	r.send(r.run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventWorking})
}

// beginHold starts a drain in the verify hold and lets the loop see it; end ends the verify it waits for.
func (r *wallRig) beginHold() (end func()) {
	r.t.Helper()
	end = r.hold()
	r.quiet()
	return end
}

// untilDrained waits until the full drain is recorded.
func (r *wallRig) untilDrained() {
	r.t.Helper()
	r.until(func() bool { return len(r.daemonEvents(model.EventDrainStarted)) == 1 })
}

func (r *wallRig) cancelDrain() {
	r.t.Helper()
	if _, err := r.drainSw.Cancel(); err != nil {
		r.t.Fatal(err)
	}
	r.quiet()
}

// newProcess restarts the daemon after down on the same store, with a fresh drain switch.
func (r *wallRig) newProcess(down time.Duration) {
	r.t.Helper()
	r.stop()
	r.clk.Advance(down)
	r.drainSw = drain.New()
	r.restartWith(func(*fakeRuntime) {})
	r.working()
}

// see SCENARIOS WD-39
func TestWallDrainCredit(t *testing.T) {
	parallel(t)
	for _, tc := range []struct {
		name string
		do   func(r *wallRig)
		// end is when the run reaches its wall, from epoch.
		end time.Duration
	}{
		{"a_35_minute_hold_and_drain_move_the_limit_by_35_minutes", func(r *wallRig) {
			r.work()
			r.to(20 * time.Minute)
			end := r.beginHold()
			r.to(40 * time.Minute)
			end()
			r.untilDrained()
			r.to(55 * time.Minute)
			r.cancelDrain()
		}, wallMax + 35*time.Minute},
		{"a_drain_over_the_limit_is_credited_to_its_end", func(r *wallRig) {
			r.work()
			r.to(wallMax - 5*time.Minute)
			r.beginHold()
			r.to(wallMax)
			r.alive(r.run)
			r.to(wallMax + 15*time.Minute)
			r.cancelDrain()
		}, wallMax + 20*time.Minute},
		{"a_restart_reads_the_credit_from_the_store", func(r *wallRig) {
			r.work()
			r.to(20 * time.Minute)
			end := r.beginHold()
			r.to(40 * time.Minute)
			end()
			r.untilDrained()
			r.to(50 * time.Minute)
			r.newProcess(5 * time.Minute)
		}, wallMax + 35*time.Minute},
		{"a_restart_out_of_the_hold_ends_the_credit", func(r *wallRig) {
			r.work()
			r.to(20 * time.Minute)
			r.beginHold()
			r.to(50 * time.Minute)
			r.newProcess(5 * time.Minute)
		}, wallMax + 35*time.Minute},
		{"a_stop_in_the_hold_keeps_the_credit_for_the_new_process", func(r *wallRig) {
			r.work()
			r.to(20 * time.Minute)
			r.beginHold()
			r.to(50 * time.Minute)
			r.drainSw.Stop()
			if err := r.loopEnded(); err != nil {
				r.t.Fatal(err)
			}
			r.newProcess(5 * time.Minute)
		}, wallMax + 35*time.Minute},
		{"a_run_started_after_the_drain_gets_nothing", func(r *wallRig) {
			r.beginHold()
			r.to(35 * time.Minute)
			r.cancelDrain()
			r.work()
		}, 35*time.Minute + wallMax},
		{"a_run_started_in_the_hold_gets_the_overlap", func(r *wallRig) {
			r.beginHold()
			r.to(10 * time.Minute)
			r.work()
			r.to(35 * time.Minute)
			r.cancelDrain()
		}, 10*time.Minute + wallMax + 25*time.Minute},
		{"overlapping_quota_and_drain_time_counts_once", func(r *wallRig) {
			r.work()
			r.to(20 * time.Minute)
			r.send(r.run.Worker.Agent, limitedIdle(r.clk.Now().Add(quotaWait)))
			r.to(30 * time.Minute)
			r.beginHold()
			r.to(20*time.Minute + quotaWait)
			r.nudged(r.run.Worker.Agent, 1)
			r.working()
			r.to(30*time.Minute + quotaWait)
			r.cancelDrain()
		}, wallMax + 10*time.Minute + quotaWait},
		{"a_canceled_hold_credits_until_the_cancel", func(r *wallRig) {
			r.work()
			r.to(20 * time.Minute)
			r.beginHold()
			r.to(30 * time.Minute)
			r.cancelDrain()
		}, wallMax + 10*time.Minute},
		{"a_canceled_drain_credits_until_the_cancel", func(r *wallRig) {
			r.work()
			r.to(20 * time.Minute)
			r.drainSw.Start()
			r.untilDrained()
			r.to(30 * time.Minute)
			r.cancelDrain()
		}, wallMax + 10*time.Minute},
		{"a_deploy_drain_refuses_no_push_and_credits_nothing", func(r *wallRig) {
			r.work()
			r.tx(func(ctx context.Context, tx *store.Tx) error {
				_, err := tx.StartDeployDrain(ctx, 35*time.Minute)
				return err
			})
			r.quiet()
			r.to(36 * time.Minute)
		}, wallMax},
	} {
		t.Run("WD-39_"+tc.name, func(t *testing.T) {
			r := &wallRig{harness: newHarness(t, wallConfig())}
			r.drainSw = drain.New()
			r.unchecked.Store(true)
			r.start()
			tc.do(r)
			r.to(tc.end - time.Second)
			r.alive(r.run)
			r.to(tc.end)
			r.until(r.runIn(RunID("a1", 2), model.RunWorking))
			want := fmt.Sprintf(wallFormat, epoch.Add(tc.end).Sub(r.run.StartedAt), wallMax)
			if got := r.events("a1", model.EventRunState); !slices.Contains(got, RolledOverDetail+want) {
				t.Errorf("run details = %q, want %q", got, RolledOverDetail+want)
			}
		})
	}
}

// holdEvents counts the recorded starts and ends of a verify hold.
func (h *harness) holdEvents() (started, ended int) {
	h.t.Helper()
	for _, ev := range h.daemonEvents(model.EventDrainEnded) {
		if ev.Detail == verifyHoldOver {
			ended++
		}
	}
	return len(h.daemonEvents(model.EventVerifyHoldStarted)), ended
}

// see SCENARIOS WD-39
func TestVerifyHoldEvents(t *testing.T) {
	parallel(t)
	recorded := func(h *harness, started, ended int) func() bool {
		return func() bool {
			s, e := h.holdEvents()
			return s == started && e == ended
		}
	}

	t.Run("WD-39_a_hold_and_its_cancel_wake_the_loop_and_are_recorded_once", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.drainSw = drain.New()
		h.start()
		h.quiet()
		h.hold()
		h.until(recorded(h, 1, 0))
		if _, err := h.drainSw.Cancel(); err != nil {
			t.Fatal(err)
		}
		h.until(recorded(h, 1, 1))
		h.quiet()
		if s, e := h.holdEvents(); s != 1 || e != 1 {
			t.Errorf("hold events = %d started, %d ended; want 1 each", s, e)
		}
	})

	t.Run("WD-39_a_drain_just_before_the_limit_looks_again_after_SlotRepoll", func(t *testing.T) {
		r := &wallRig{harness: newHarness(t, wallConfig())}
		r.drainSw = drain.New()
		r.start()
		r.work()
		r.to(wallMax - time.Second)
		r.beginHold()
		r.to(wallMax)
		if due, want := r.timers("a1")[TimerTimeout], epoch.Add(wallMax+SlotRepoll); !due.Equal(want) {
			t.Errorf("timeout due %v, want %v", due, want)
		}
	})

	t.Run("WD-39_a_canceled_hold_moves_no_state_budget", func(t *testing.T) {
		r := newHoldRig(t)
		end, err := r.sw.BeginVerify(heldRun)
		if err != nil {
			t.Fatal(err)
		}
		defer end()
		r.reported()
		r.sw.Start()
		r.syncDrains()
		r.silentAt(time.Minute)
		r.cancelDrain()
		r.notesAt(2 * time.Minute)
	})

	t.Run("WD-39_a_drain_canceled_before_a_step_saw_it_ends", func(t *testing.T) {
		r := newHoldRig(t)
		r.sw.Start()
		r.s.startDrain(t.Context())
		r.cancelDrain()
		r.h.clk.Advance(time.Hour)
		got, _, err := r.s.wallCredit(t.Context(), model.Run{StartedAt: epoch})
		if err != nil || got != 0 {
			t.Errorf("wallCredit = %v, %v; want 0, the drain ended at once", got, err)
		}
	})

	t.Run("WD-39_an_unwritable_hold_start_is_tried_again", func(t *testing.T) {
		r := newHoldRig(t)
		if _, err := r.sw.BeginVerify(heldRun); err != nil {
			t.Fatal(err)
		}
		r.sw.Start()
		r.h.fault("events", "INSERT")
		if err := r.s.syncDrain(t.Context()); err == nil {
			t.Fatal("syncDrain = nil, want the failed write")
		}
		r.h.clearFault("events", "INSERT")
		r.syncDrains()
		if s, _ := r.h.holdEvents(); s != 1 {
			t.Errorf("verify_hold_started = %d, want 1", s)
		}
	})

	t.Run("WD-39_an_unreadable_event_log_is_an_error_not_a_spent_wall", func(t *testing.T) {
		r := newHoldRig(t)
		r.runTo(model.RunWorking)
		r.h.clk.Advance(2 * wallMax)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		task, run := r.h.task(budgetTask), r.h.runs(budgetTask)[0]
		err := r.s.fireTimeout(ctx, r.h.cfg.Projects[0], store.Timer{Kind: TimerTimeout}, task, run, r.h.clk.Now())
		if err == nil || !strings.Contains(err.Error(), "events for the wall time") {
			t.Errorf("fireTimeout = %v, want the read error of the drain events", err)
		}
		if got := r.h.run(run.ID).State; got != model.RunWorking {
			t.Errorf("run = %s, want it still working", got)
		}
	})
}
