package sched

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

// olderPR is the PR an earlier run of a1 reported and no gate of a1 ever read.
const olderPR = 7

// standingBlocks are the blocked reports a green gate does not disprove.
var standingBlocks = []model.BlockedReason{model.ReasonNeedsDecision, model.ReasonNeedsSecret, model.ReasonEnvBroken}

// blockedFor is a blocked report with reason.
func blockedFor(reason model.BlockedReason) model.Result {
	return model.Result{Kind: model.ResultBlocked, Reason: reason, Text: "which database? do not merge before this is decided"}
}

// nextRun ends run first and starts a second working run of a1; edit, when set, writes in the same transaction.
func (r *mergeRig) nextRun(first model.Run, edit func(ctx context.Context, tx *store.Tx) error) model.Run {
	r.t.Helper()
	next := model.Run{ID: RunID("a1", 2), TaskID: "a1", Number: 2, Slot: first.Slot, Branch: first.Branch, Token: "t2",
		State: model.RunWorking, Worker: first.Worker}
	var err error
	r.onLoop(func(ctx context.Context) {
		err = r.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			if edit != nil {
				if err := edit(ctx, tx); err != nil {
					return err
				}
			}
			if err := tx.SetRunState(ctx, first.ID, model.RunRolledOver, ""); err != nil {
				return err
			}
			if err := tx.CreateRun(ctx, next); err != nil {
				return err
			}
			return armTimers(ctx, tx, r.alpha(), "a1", r.clk.Now(), TimerStall, TimerTimeout)
		})
		r.s.watch(ctx, projAlpha, next)
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return next
}

// asksForBlock lets a1 settle, then asserts that it went to the owner once with the worker's text and never merged.
func (r *mergeRig) asksForBlock(res model.Result) {
	r.t.Helper()
	r.quiet()
	r.noBackground()
	if got := r.log.all(); len(got) != 0 {
		r.t.Errorf("merges = %v, want none while the block stands", got)
	}
	if got := r.task("a1").State; got != model.TaskNeedsOwner {
		r.t.Fatalf("a1 = %s, want %s", got, model.TaskNeedsOwner)
	}
	if got := r.lastDetail("a1"); !strings.HasPrefix(got, BlockedDetail) || !strings.Contains(got, res.Text) {
		r.t.Errorf("task detail = %q, want the worker's blocked text", got)
	}
	if q := r.stuckQuestion("a1"); q.Cause != blockedCause(res.Reason) {
		r.t.Errorf("question cause = %q, want %q", q.Cause, blockedCause(res.Reason))
	}
	if got := r.events("a1", model.EventQuestionAsked); len(got) != 1 {
		r.t.Errorf("questions asked = %q, want one", got)
	}
}

// blockAfterRed has run 1 of a1 report its PR, sends it back on a red gate and has the same run report res.
func blockAfterRed(t *testing.T, res model.Result) *mergeRig {
	t.Helper()
	r := prRig(t, guardedGate())
	r.withOwner()
	r.f.answer(redPR())
	r.start()
	run := r.startPR("a1", "")
	r.report(run, donePR)
	r.until(r.hasEvent("a1", model.EventWorkerNudged))
	r.noBackground()
	if got := r.run(run.ID).State; got != model.RunWorking {
		t.Fatalf("run 1 = %s after the red gate, want %s", got, model.RunWorking)
	}
	r.report(run, res)
	r.asksForBlock(res)
	return r
}

// guardedGate is a merge config whose gate waits on pending checks.
func guardedGate() config.Config {
	cfg := mergeConfig()
	cfg.Projects[0].Gate = gateConfig().Projects[0].Gate
	cfg.Projects[0].LoopStallAfter = config.Duration(20 * time.Minute)
	return cfg
}

// see SCENARIOS MG-41
func TestStandingBlockNeverMerges(t *testing.T) {
	parallel(t)
	for _, reason := range standingBlocks {
		t.Run("MG-41_"+string(reason)+"_after_a_head_move_asks_the_owner_and_never_merges", func(t *testing.T) {
			r := prRig(t, guardedGate())
			r.withOwner()
			r.start()
			run := r.startPR("a1", "")
			r.reviewRound(run, 1)
			next := r.nextRun(run, nil)
			r.f.answer(headed(pendingPR(), headSecond))
			r.advance(ReconcileEvery)
			r.gateStarts(2)
			r.until(func() bool { return r.loopOf("a1").Gate != nil })
			r.noBackground()
			res := blockedFor(reason)
			r.report(next, res)
			r.asksForBlock(res)
			r.f.answer(headed(greenPR(), headSecond))
			r.advance(ReconcileEvery)
			r.asksForBlock(res)
		})
	}

	t.Run("MG-41_a_block_after_the_run_s_own_done_pr_never_merges_on_a_green_head", func(t *testing.T) {
		r := prRig(t, guardedGate())
		r.withOwner()
		r.f.answer(redPR())
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.hasEvent("a1", model.EventWorkerNudged))
		r.noBackground()
		r.f.answer(headed(pendingPR(), headSecond))
		r.advance(ReconcileEvery)
		r.gateStarts(2)
		r.until(func() bool { return r.loopOf("a1").Gate != nil })
		r.noBackground()
		res := blockedFor(model.ReasonNeedsDecision)
		r.report(run, res)
		r.asksForBlock(res)
		r.f.answer(headed(greenPR(), headSecond))
		r.advance(ReconcileEvery)
		r.asksForBlock(res)
	})

	t.Run("MG-41_a_block_reported_during_a_gate_read_asks_once_the_read_is_green", func(t *testing.T) {
		r := prRig(t, guardedGate())
		r.withOwner()
		r.f.answer(pendingPR())
		r.start()
		first := r.startPR("a1", "")
		r.report(first, donePR)
		r.until(func() bool { return r.loopOf("a1").Gate != nil })
		next := r.nextRun(first, nil)
		r.f.answer(greenPR())
		held, release := r.f.holdRead(func(forge.PR) bool { return true })
		r.armGateTimer("a1")
		r.await(held)
		res := blockedFor(model.ReasonNeedsDecision)
		r.tx(func(ctx context.Context, tx *store.Tx) error { return tx.SetRunResult(ctx, next.ID, res) })
		r.until(r.runIn(next.ID, model.RunReported))
		r.quiet()
		if got := r.task("a1").State; got != model.TaskGating {
			t.Errorf("a1 = %s during the read, want %s", got, model.TaskGating)
		}
		release()
		r.asksForBlock(res)
	})

	t.Run("MG-41_a_merge_start_asks_instead_also_on_a_go", func(t *testing.T) {
		for name, start := range map[string]func(r *mergeRig, ctx context.Context) error{
			"merge_retry": func(r *mergeRig, ctx context.Context) error { return r.s.startMerge(ctx, r.alpha(), "a1", true) },
			"go":          func(r *mergeRig, ctx context.Context) error { return r.s.ownerGo(ctx, r.alpha(), "a1", "") },
		} {
			t.Run(name, func(t *testing.T) {
				r := prRig(t, guardedGate())
				r.withOwner()
				r.f.answer(pendingPR())
				r.start()
				first := r.startPR("a1", "")
				r.report(first, donePR)
				r.until(func() bool { return r.loopOf("a1").Gate != nil })
				next := r.nextRun(first, nil)
				res := blockedFor(model.ReasonNeedsSecret)
				var err error
				r.onLoop(func(ctx context.Context) {
					// In one step: the loop has not read the report's own event yet.
					if err = r.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
						return tx.SetRunResult(ctx, next.ID, res)
					}); err == nil {
						err = start(r, ctx)
					}
				})
				if err != nil {
					t.Fatal(err)
				}
				r.asksForBlock(res)
			})
		}
	})
}

// waitingMerge gates a1 green while its second run still works and holds the merge on the project lock; it returns
// that run.
func (r *mergeRig) waitingMerge() model.Run {
	r.t.Helper()
	r.f.answer(pendingPR())
	r.start()
	first := r.startPR("a1", "")
	r.report(first, donePR)
	r.until(func() bool { return r.loopOf("a1").Gate != nil })
	next := r.nextRun(first, nil)
	r.ghostLock()
	r.f.answer(greenPR())
	r.armGateTimer("a1")
	r.await(r.waits)
	return next
}

// blockInMerge reports res for run next while the merge of a1 is in flight, which asks nobody yet.
func (r *mergeRig) blockInMerge(next model.Run, res model.Result) {
	r.t.Helper()
	r.tx(func(ctx context.Context, tx *store.Tx) error { return tx.SetRunResult(ctx, next.ID, res) })
	r.until(r.runIn(next.ID, model.RunReported))
	r.quiet()
	if got := r.task("a1").State; got != model.TaskGating {
		r.t.Errorf("a1 = %s while the merge is in flight, want %s", got, model.TaskGating)
	}
}

// see SCENARIOS MG-41
func TestBlockDuringMerge(t *testing.T) {
	parallel(t)
	res := blockedFor(model.ReasonNeedsDecision)

	t.Run("MG-41_a_block_reported_while_the_merge_waits_for_the_lock_asks_once_and_never_merges", func(t *testing.T) {
		r := prRig(t, guardedGate())
		r.withOwner()
		next := r.waitingMerge()
		r.blockInMerge(next, res)
		r.releaseGhost()
		r.until(func() bool { return r.task("a1").State != model.TaskGating })
		r.asksForBlock(res)
	})

	t.Run("MG-41_a_block_reported_during_the_re-gate_under_the_lock_asks_once_and_never_merges", func(t *testing.T) {
		r := prRig(t, guardedGate())
		r.withOwner()
		next := r.waitingMerge()
		held, release := r.f.holdRead(func(forge.PR) bool { return true })
		r.releaseGhost()
		r.await(held)
		r.blockInMerge(next, res)
		release()
		r.until(func() bool { return r.task("a1").State != model.TaskGating })
		r.asksForBlock(res)
	})

	t.Run("MG-41_a_block_reported_in_a_merge_that_ends_held_asks_without_waiting_for_the_lift", func(t *testing.T) {
		r := prRig(t, guardedGate())
		r.withOwner()
		next := r.waitingMerge()
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldMerge, Reason: "held by the test"})
			return err
		})
		r.blockInMerge(next, res)
		r.releaseGhost()
		r.until(r.hasEvent("a1", model.EventMergeHeld))
		r.noBackground()
		r.asksForBlock(res)
	})

	t.Run("MG-41_unreadable_runs_right_before_the_forge_call_stop_the_merge_with_an_error", func(t *testing.T) {
		q, _ := newUnitQueue(t, Deps{Merger: unitMerger{}, Store: closedStore(t, clock.NewManual(epoch))})
		j := mergeJob{run: model.Run{ID: "r1", TaskID: "a1"}, pr: prNumber, shape: model.ShapePR}
		if end, stop := q.mergeBlocked(t.Context(), j); !stop || end.err == nil || end.blocked {
			t.Errorf("mergeBlocked = %+v, %t; want the merge stopped with the read error", end, stop)
		}
	})

	t.Run("MG-41_a_red_check_outside_the_diff_reported_during_the_merge_still_merges", func(t *testing.T) {
		r := prRig(t, guardedGate())
		next := r.waitingMerge()
		red := blockedFor(model.ReasonVerifyRedOutsideDiff)
		red.Test = "internal/sched/other_test.go"
		r.blockInMerge(next, red)
		r.releaseGhost()
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
	})
}

// blockHandedOver reports res for run 2 of a1 while a gate read is in flight that ends red after the cache went cold;
// it returns the run the handover started.
func (r *mergeRig) blockHandedOver(res model.Result) model.Run {
	r.t.Helper()
	r.f.answer(pendingPR())
	r.start()
	first := r.startPR("a1", "")
	r.report(first, donePR)
	r.until(func() bool { return r.loopOf("a1").Gate != nil })
	next := r.nextRun(first, nil)
	r.withContext(next.ID, bigContext)
	r.noBackground()
	r.f.answer(redPR())
	// The hold is for the gate's read: a head read of the same pass must not take it.
	r.onLoop(func(context.Context) { r.s.heads.polls["a1"] = true })
	held, release := r.f.holdRead(func(forge.PR) bool { return true })
	r.clk.Advance(pastTTL)
	r.await(held)
	r.quiet()
	r.onLoop(func(context.Context) {
		delete(r.s.heads.polls, "a1")
		delete(r.s.heads.again, "a1")
	})
	r.tx(func(ctx context.Context, tx *store.Tx) error { return tx.SetRunResult(ctx, next.ID, res) })
	r.until(r.runIn(next.ID, model.RunReported))
	r.quiet()
	release()
	r.until(r.runIn(RunID("a1", 3), model.RunWorking))
	r.noBackground()
	return r.run(RunID("a1", 3))
}

// see SCENARIOS MG-41
func TestBlockOutlivesHandover(t *testing.T) {
	parallel(t)
	res := blockedFor(model.ReasonNeedsDecision)
	rig := func(t *testing.T) (*mergeRig, model.Run) {
		t.Helper()
		r := prRig(t, coldConfig())
		r.withOwner()
		return r, r.blockHandedOver(res)
	}
	asked := func(t *testing.T) *mergeRig {
		t.Helper()
		r, _ := rig(t)
		r.f.answer(headed(greenPR(), headSecond))
		r.advance(ReconcileEvery)
		r.until(func() bool { return r.task("a1").State != model.TaskRunning && r.task("a1").State != model.TaskGating })
		r.asksForBlock(res)
		return r
	}
	mergedAfter := func(t *testing.T, r *mergeRig, questions int) {
		t.Helper()
		r.until(func() bool {
			return r.taskIn("a1", model.TaskDone)() || len(r.events("a1", model.EventQuestionAsked)) > questions
		})
		if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
		if got := r.events("a1", model.EventQuestionAsked); len(got) != questions {
			t.Errorf("questions asked = %q, want %d", got, questions)
		}
	}

	t.Run("MG-41_a_green_head_of_the_new_run_without_a_report_asks_once_and_never_merges", func(t *testing.T) {
		r := asked(t)
		r.advance(ReconcileEvery)
		r.asksForBlock(res)
	})

	t.Run("MG-41_a_report_of_the_new_run_ends_the_block", func(t *testing.T) {
		r, next := rig(t)
		r.f.answer(headed(greenPR(), headSecond))
		r.report(next, donePR)
		mergedAfter(t, r, 0)
	})

	t.Run("MG-41_a_resume_by_the_owner_ends_the_block", func(t *testing.T) {
		r := asked(t)
		if err := r.owner().ResumeTask(t.Context(), "a1", "use sqlite"); err != nil {
			t.Fatal(err)
		}
		r.until(r.runIn(RunID("a1", 4), model.RunWorking))
		r.f.answer(headed(greenPR(), movedHead))
		r.advance(ReconcileEvery)
		mergedAfter(t, r, 1)
	})

	t.Run("MG-41_a_gate_retry_by_the_owner_gates_the_same_head_and_ends_the_block", func(t *testing.T) {
		r := asked(t)
		r.retryGate()
		mergedAfter(t, r, 1)
	})

	t.Run("MG-41_a_gate_retry_reads_the_head_again_after_a_transient_error", func(t *testing.T) {
		r := asked(t)
		green := headed(greenPR(), headSecond)
		r.f.mu.Lock()
		r.f.prs, r.f.errs, r.f.reads = []forge.PR{green, green}, []error{forge.ErrNetwork}, 0
		r.f.mu.Unlock()
		r.retryGate()
		r.until(func() bool { _, ok := r.timers("a1")[TimerHeadRetry]; return ok })
		r.advance(gate.RetryInterval)
		mergedAfter(t, r, 1)
	})

	t.Run("MG-41_a_gate_retry_whose_head_read_a_stop_cut_off_is_taken_again_on_the_start", func(t *testing.T) {
		r := asked(t)
		r.retryCutOff()
		mergedAfter(t, r, 1)
	})
}

// retryGate answers the open stuck question of a1 with retry gate.
func (r *mergeRig) retryGate() {
	r.t.Helper()
	r.retryGateOf("a1")
}

func (r *mergeRig) retryGateOf(id model.TaskID) {
	r.t.Helper()
	q := r.stuckQuestion(id)
	i := slices.IndexFunc(q.Options, func(o model.Option) bool { return o.Label == owner.StuckRetryGate })
	if i < 0 {
		r.t.Fatalf("options = %+v, want %q", q.Options, owner.StuckRetryGate)
	}
	answer(r.t, r.owner(), id, q, strconv.Itoa(i+1))
}

// see SCENARIOS MG-41
func TestGateRetryOfTheBlock(t *testing.T) {
	parallel(t)
	res := blockedFor(model.ReasonNeedsDecision)
	// gating starts a1 and leaves its first run's PR in a gate with pending checks.
	gating := func(t *testing.T) (*mergeRig, model.Run) {
		t.Helper()
		r := prRig(t, guardedGate())
		r.withOwner()
		r.f.answer(pendingPR())
		r.start()
		first := r.startPR("a1", "")
		r.report(first, donePR)
		r.until(func() bool { return r.loopOf("a1").Gate != nil })
		r.noBackground()
		return r, first
	}
	merges := func(t *testing.T, r *mergeRig) {
		t.Helper()
		r.until(func() bool {
			return r.taskIn("a1", model.TaskDone)() || len(r.events("a1", model.EventQuestionAsked)) > 1
		})
		if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
		if got := r.events("a1", model.EventQuestionAsked); len(got) != 1 {
			t.Errorf("questions asked = %q, want one", got)
		}
	}

	t.Run("MG-41_the_run_that_reported_the_block_is_gated_not_asked_about_again", func(t *testing.T) {
		r, first := gating(t)
		r.report(r.nextRun(first, nil), res)
		r.asksForBlock(res)
		r.f.answer(greenPR())
		r.retryGate()
		merges(t, r)
	})

	t.Run("MG-41_the_run_that_reported_the_block_is_gated_after_a_stop_cut_the_head_read_off", func(t *testing.T) {
		r, first := gating(t)
		r.report(r.nextRun(first, nil), res)
		r.asksForBlock(res)
		r.f.answer(greenPR())
		r.retryCutOff()
		merges(t, r)
	})

	t.Run("MG-41_the_run_that_reported_the_pr_and_then_the_block_is_gated_not_asked_about_again", func(t *testing.T) {
		r := blockAfterRed(t, res)
		r.f.answer(headed(greenPR(), headSecond))
		r.retryGate()
		merges(t, r)
	})

	t.Run("MG-41_a_newer_run_still_at_work_without_a_report_is_gated", func(t *testing.T) {
		r, first := gating(t)
		next := r.nextRun(first, func(ctx context.Context, tx *store.Tx) error { return tx.SetRunResult(ctx, first.ID, res) })
		r.asksForBlock(res)
		if got := r.run(next.ID).State; got != model.RunWorking {
			t.Fatalf("run 2 = %s before the retry, want %s", got, model.RunWorking)
		}
		r.f.answer(greenPR())
		r.retryGate()
		merges(t, r)
	})
}

// retryCutOff retries the gate of a1 and restarts the scheduler while the head read is in flight.
func (r *mergeRig) retryCutOff() {
	r.t.Helper()
	held, _ := r.f.holdRead(func(forge.PR) bool { return true })
	r.f.mu.Lock()
	r.f.hold = released(r.t)
	r.f.mu.Unlock()
	r.retryGate()
	r.await(held)
	r.quiet()
	r.stop()
	r.reopen()
	r.withOwner()
	r.start()
}

// see SCENARIOS MG-41
func TestBlockOutlivesOtherAnswers(t *testing.T) {
	parallel(t)
	res := blockedFor(model.ReasonEnvBroken)
	// paused reports the block for run 2, whose pause asks the owner about it.
	paused := func(t *testing.T) *mergeRig {
		t.Helper()
		r := prRig(t, coldConfig())
		r.withOwner()
		r.f.answer(pendingPR())
		r.start()
		first := r.startPR("a1", "")
		r.withContext(first.ID, bigContext)
		r.redAfter(first, pastTTL)
		r.until(r.runIn(RunID("a1", 2), model.RunWorking))
		r.report(r.run(RunID("a1", 2)), res)
		r.until(r.taskIn("a1", model.TaskPaused))
		return r
	}
	// asksAgain turns the head green while the newest run has no report.
	asksAgain := func(t *testing.T, r *mergeRig) {
		t.Helper()
		r.f.answer(headed(greenPR(), headSecond))
		r.advance(ReconcileEvery)
		r.until(func() bool { return r.task("a1").State != model.TaskRunning && r.task("a1").State != model.TaskGating })
		r.quiet()
		r.noBackground()
		if got := r.log.all(); len(got) != 0 {
			t.Errorf("merges = %v, want none while the block stands", got)
		}
		if got := r.task("a1").State; got != model.TaskNeedsOwner {
			t.Errorf("a1 = %s, want %s", got, model.TaskNeedsOwner)
		}
		if got := r.lastDetail("a1"); !strings.HasPrefix(got, BlockedDetail) || !strings.Contains(got, res.Text) {
			t.Errorf("task detail = %q, want the worker's blocked text", got)
		}
	}

	t.Run("MG-41_a_resume_of_another_pause_after_fanind_moved_the_task_on_keeps_the_block", func(t *testing.T) {
		r := paused(t)
		r.addTask(model.Task{ID: "f1", Title: "fix(test): x", State: model.TaskCanceled})
		var err error
		r.onLoop(func(ctx context.Context) {
			if err = r.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
				if err := tx.AddSuspectTest(ctx, model.SuspectTest{Project: projAlpha, Test: redTest, TaskID: "a1",
					RunID: RunID("a1", 1), FixTask: "f1"}); err != nil {
					return err
				}
				return tx.AddSuspectWait(ctx, projAlpha, redTest, "a1")
			}); err == nil {
				err = r.s.resumeFixWaiters(ctx, projAlpha, "f1")
			}
		})
		if err != nil {
			t.Fatal(err)
		}
		r.until(r.runIn(RunID("a1", 3), model.RunWorking))
		r.pauseOnBudget(r.run(RunID("a1", 3)))
		r.resumeTask("a1")
		r.until(r.runIn(RunID("a1", 4), model.RunWorking))
		asksAgain(t, r)
	})

	t.Run("MG-41_fanind_s_own_answer_to_the_question_keeps_the_block", func(t *testing.T) {
		r := paused(t)
		if err := r.owner().AutoAnswer(t.Context(), r.stuckQuestion("a1").ID, owner.BuiltinAutonomy().Limits); err != nil {
			t.Fatal(err)
		}
		r.until(r.runIn(RunID("a1", 3), model.RunWorking))
		asksAgain(t, r)
	})
}

// see SCENARIOS MG-41
func TestStandingBlock(t *testing.T) {
	blocked := func(reason model.BlockedReason) *model.Result {
		return &model.Result{Kind: model.ResultBlocked, Reason: reason}
	}
	for _, c := range []struct {
		name string
		runs []model.Run
		want bool
	}{
		{"MG-41_no_run", nil, false},
		{"MG-41_no_result", []model.Run{{ID: "r1"}}, false},
		{"MG-41_a_red_check_outside_the_diff_is_answered_by_green", []model.Run{{ID: "r1", Result: blocked(model.ReasonVerifyRedOutsideDiff)}}, false},
		{"MG-41_a_block_without_a_reason_stands", []model.Run{{ID: "r1", Result: blocked("")}}, true},
		{"MG-41_a_newer_run_without_a_result_keeps_the_block", []model.Run{{ID: "r1", Result: blocked(model.ReasonNeedsSecret)}, {ID: "r2"}, {ID: "r3"}}, true},
		{"MG-41_a_newer_red_check_outside_the_diff_ends_the_block", []model.Run{{ID: "r1", Result: blocked(model.ReasonNeedsSecret)}, {ID: "r2", Result: blocked(model.ReasonVerifyRedOutsideDiff)}, {ID: "r3"}}, false},
		{"MG-41_a_newer_done_pr_ends_the_block", []model.Run{{ID: "r1", Result: blocked(model.ReasonNeedsSecret)}, {ID: "r2", Result: &donePR}}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			if _, got := standingBlock(c.runs); got != c.want {
				t.Errorf("standingBlock = %t, want %t", got, c.want)
			}
		})
	}
}

// see SCENARIOS MG-41
func TestBlockAnswered(t *testing.T) {
	res := blockedFor(model.ReasonEnvBroken)
	agent := "a1-1"
	blocked, paused := BlockedDetail+agent+": "+res.Text, PausedDetail+agent+": "
	envPause := paused + string(model.ReasonEnvBroken) + ": " + res.Text
	resumed, retried := owner.ResumeDetail+": go on", owner.RetryGateDetail+": go on"
	auto := ": " + owner.AutoAnswerReason + "q1"
	ownRed := BlockedDetail + agent + ": " + OwnRedDetail + "test; head h2, merge base b1: " + res.Text
	for _, c := range []struct {
		name          string
		before, after []string
		want          bool
	}{
		{"nobody_asked", nil, nil, false},
		{"asked_only", nil, []string{blocked}, false},
		{"asked_and_resumed", nil, []string{blocked, resumed}, true},
		{"asked_and_gate_retried", nil, []string{blocked, retried}, true},
		{"an_env_pause_resumed", nil, []string{envPause, resumed}, true},
		{"a_repeated_env_pause_resumed", nil, []string{paused + RepeatedEnvDetail + res.Text, resumed}, true},
		{"an_own_red_question_resumed", nil, []string{ownRed, resumed}, true},
		{"an_own_red_question_retried", nil, []string{ownRed, retried}, true},
		{"an_own_red_question_after_which_fanind_moved_the_task_on", nil, []string{ownRed, HoldRequeueDetail, paused + "budget spent", resumed}, false},
		{"a_resume_by_fanind_itself", nil, []string{envPause, RestartResumeDetail + agent + ": " + res.Text}, false},
		{"another_question_resumed", nil, []string{paused + "#42 RED", resumed}, false},
		{"a_resume_before_the_question", nil, []string{resumed, blocked}, false},
		{"another_question_resumed_after_fanind_moved_the_task_on", nil, []string{envPause, HoldRequeueDetail, paused + "budget spent", resumed}, false},
		{"another_question_retried_after_fanind_moved_the_task_on", nil, []string{blocked, HoldRequeueDetail, paused + "#42 RED", retried}, false},
		{"a_resume_after_fanind_moved_the_task_on", nil, []string{envPause, HoldRequeueDetail, resumed}, false},
		{"fanind_answered_with_resume", nil, []string{envPause, owner.ResumeDetail + auto}, false},
		{"fanind_answered_with_retry_gate", nil, []string{blocked, owner.RetryGateDetail + auto}, false},
		{"asked_again_and_resumed", nil, []string{envPause, owner.ResumeDetail + auto, blocked, resumed}, true},
		{"answered_before_another_question", nil, []string{blocked, resumed, paused + "budget spent", HoldRequeueDetail}, true},
		{"the_same_question_before_this_report", []string{blocked, resumed}, nil, false},
	} {
		t.Run("MG-41_"+c.name, func(t *testing.T) {
			st := storetest.Open(t, clock.NewManual(epoch))
			run := model.Run{ID: "r1", TaskID: "a1", Number: 1, Slot: 1, Token: "t1", State: model.RunWorking,
				Worker: model.Worker{Agent: agent}}
			moves := func(ctx context.Context, tx *store.Tx, details []string) error {
				for _, d := range details {
					task, err := tx.Task(ctx, "a1")
					if err != nil {
						return err
					}
					next := model.TaskNeedsOwner
					if task.State == next {
						next = model.TaskRunning
					}
					if err := tx.SetTaskState(ctx, "a1", next, d); err != nil {
						return err
					}
				}
				return nil
			}
			if err := st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
				if err := tx.CreateTask(ctx, model.Task{ID: "a1", Project: projAlpha, Title: titleLoop, State: model.TaskRunning, Shape: model.ShapePR}); err != nil {
					return err
				}
				if err := tx.CreateRun(ctx, run); err != nil {
					return err
				}
				if err := moves(ctx, tx, c.before); err != nil {
					return err
				}
				if err := tx.SetRunResult(ctx, run.ID, res); err != nil {
					return err
				}
				return moves(ctx, tx, c.after)
			}); err != nil {
				t.Fatal(err)
			}
			run.Result = &res
			got, err := blockAnswered(t.Context(), st, run)
			if err != nil || got != c.want {
				t.Errorf("blockAnswered = %t, %v; want %t", got, err, c.want)
			}
		})
	}
}

// see SCENARIOS MG-42
func TestMergesTheGatedPR(t *testing.T) {
	parallel(t)
	pushed := model.Result{Kind: model.ResultPushed, Branch: headBranch}
	older := func(first model.Run) func(ctx context.Context, tx *store.Tx) error {
		return func(ctx context.Context, tx *store.Tx) error {
			return tx.SetRunResult(ctx, first.ID, model.Result{Kind: model.ResultDonePR, PR: olderPR})
		}
	}
	rig := func(t *testing.T) *mergeRig {
		t.Helper()
		return giteaPushRig(t, newGiteaOpener(t, http.StatusOK, nil, []string{firstCommit}))
	}
	merged := func(t *testing.T, r *mergeRig) {
		t.Helper()
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
	}

	t.Run("MG-42_an_older_done_pr_never_merges_in_place_of_the_gated_PR", func(t *testing.T) {
		r := rig(t)
		r.start()
		first := r.startPR("a1", "")
		r.uncheck() // the seeded result disarms the timers of the run that follows it
		r.report(r.nextRun(first, older(first)), pushed)
		merged(t, r)
	})

	t.Run("MG-42_the_gate_timer_reads_the_gated_PR_not_the_older_one", func(t *testing.T) {
		r := rig(t)
		r.cfg.Projects[0].Gate.Gitea = config.GiteaGate{PollInterval: config.Duration(time.Minute), NociAfterPolls: 5, MaxPolls: 40}
		r.f.answer(pendingPR())
		r.start()
		first := r.startPR("a1", "")
		r.uncheck() // the seeded result disarms the timers of the run that follows it
		r.report(r.nextRun(first, older(first)), pushed)
		r.until(func() bool { return r.loopOf("a1").Gate != nil })
		r.f.answer(greenPR())
		r.armGateTimer("a1")
		merged(t, r)
		if got := r.events("a1", model.EventGateVerdict); len(got) != 1 || !strings.Contains(got[0], "#42") {
			t.Errorf("verdicts = %q, want one, on #42", got)
		}
	})
}

// see SCENARIOS MG-41, MG-42
func TestMergeGuardFaults(t *testing.T) {
	parallel(t)
	// report stores the block in the swept step itself, so no earlier step has asked about it.
	report := func(r *mergeRig, ctx context.Context, a swept) error {
		return r.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			return tx.SetRunResult(ctx, a.run.ID, blockedFor(model.ReasonNeedsSecret))
		})
	}
	// retried is the block of a.run whose question the owner answered with retry gate, read by no earlier step.
	retried := func(r *mergeRig, ctx context.Context, a swept) error {
		run, res := a.run, blockedFor(model.ReasonNeedsDecision)
		run.Result = &res
		return r.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetRunResult(ctx, run.ID, res); err != nil {
				return err
			}
			if err := tx.SetTaskState(ctx, "a1", model.TaskNeedsOwner, blockedDetail(run)); err != nil {
				return err
			}
			return tx.SetTaskState(ctx, "a1", model.TaskRunning, owner.RetryGateDetail)
		})
	}
	// noReport starts a second run of a1 that has no result, whose question the owner answered with retry gate.
	noReport := func(r *mergeRig, ctx context.Context, a swept) (model.Run, error) {
		next := model.Run{ID: RunID("a1", 2), TaskID: "a1", Number: 2, Slot: a.run.Slot, Branch: a.run.Branch, Token: "t2",
			State: model.RunWorking, Worker: a.run.Worker}
		return next, r.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetRunState(ctx, a.run.ID, model.RunRolledOver, ""); err != nil {
				return err
			}
			if err := tx.CreateRun(ctx, next); err != nil {
				return err
			}
			if err := tx.SetTaskState(ctx, "a1", model.TaskNeedsOwner, "asked"); err != nil {
				return err
			}
			return tx.SetTaskState(ctx, "a1", model.TaskRunning, owner.RetryGateDetail)
		})
	}
	retry := func(run model.Run) model.Event {
		return model.Event{Type: model.EventGateRetried, TaskID: "a1", RunID: run.ID}
	}
	for _, c := range []struct {
		name string
		step loopStep
	}{
		{"MG-41_a_gate_retry_of_the_blocked_run", func(r *mergeRig, ctx context.Context, a swept) error {
			if err := retried(r, ctx, a); err != nil {
				return err
			}
			return r.s.finishPR(ctx, r.alpha(), retry(a.run))
		}},
		{"MG-41_a_head_retry_after_a_gate_retry", func(r *mergeRig, ctx context.Context, a swept) error {
			if err := retried(r, ctx, a); err != nil {
				return err
			}
			task, err := r.st.Task(ctx, "a1")
			if err != nil {
				return err
			}
			runs, err := r.st.Runs(ctx, "a1")
			if err != nil {
				return err
			}
			return r.s.fireHeadRetry(ctx, r.alpha(), store.Timer{TaskID: "a1", Kind: TimerHeadRetry}, task, runs)
		}},
		{"MG-41_a_gate_retry_of_a_run_at_work", func(r *mergeRig, ctx context.Context, a swept) error {
			next, err := noReport(r, ctx, a)
			if err != nil {
				return err
			}
			return r.s.finishPR(ctx, r.alpha(), retry(next))
		}},
		{"MG-41_a_restart_after_a_gate_retry", func(r *mergeRig, ctx context.Context, a swept) error {
			next, err := noReport(r, ctx, a)
			if err != nil {
				return err
			}
			if err := r.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
				return tx.SetRunState(ctx, next.ID, model.RunReported, HeadDetail)
			}); err != nil {
				return err
			}
			return r.s.resumeResult(ctx, r.alpha(), a.task)
		}},
		{"MG-41_a_report_during_the_gate", func(r *mergeRig, ctx context.Context, a swept) error {
			if err := report(r, ctx, a); err != nil {
				return err
			}
			return r.s.finishPR(ctx, r.alpha(), model.Event{TaskID: "a1", RunID: a.run.ID})
		}},
		{"MG-41_a_merge_start", func(r *mergeRig, ctx context.Context, a swept) error {
			if err := report(r, ctx, a); err != nil {
				return err
			}
			return r.s.startMerge(ctx, r.alpha(), "a1", false)
		}},
		{"MG-41_a_green_gate", func(r *mergeRig, ctx context.Context, a swept) error {
			if err := report(r, ctx, a); err != nil {
				return err
			}
			return r.s.gatedPR(ctx, r.alpha(), a.run, a.task, model.GateVerdict{PR: prNumber, Head: headFirst},
				gate.Result{Verdict: gate.Green, Head: headFirst}, nil, nil)
		}},
		{"MG-41_a_merge_that_ended_held", func(r *mergeRig, ctx context.Context, a swept) error {
			if err := r.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
				_, err := tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldMerge, Reason: "held by the test"})
				return err
			}); err != nil {
				return err
			}
			if err := report(r, ctx, a); err != nil {
				return err
			}
			return r.s.heldStill(ctx, mergeJob{p: r.alpha(), run: a.run, pr: prNumber, shape: model.ShapePR})
		}},
		{"MG-40_a_ready_verdict_after_a_merge_without_a_go", func(r *mergeRig, ctx context.Context, a swept) error {
			r.s.goAgain["a1"] = true
			return r.s.mergeOrReady(ctx, r.alpha(), a.run, model.GateVerdict{PR: prNumber, Head: headFirst},
				gate.Result{Verdict: gate.GreenCode, Head: headFirst}, false, GateCodeNote)
		}},
		{"MG-42_a_second_read_of_the_gate", func(r *mergeRig, ctx context.Context, a swept) error {
			return r.s.readAgain(ctx, r.alpha(), a.run, prNumber, false)
		}},
		{"MG-42_a_recheck_of_a_stuck_green", func(r *mergeRig, ctx context.Context, _ swept) error {
			return r.s.recheckGreen(ctx, r.alpha(), "a1", model.GateVerdict{PR: prNumber, Head: headFirst})
		}},
		{"MG-42_a_review_pause", func(r *mergeRig, ctx context.Context, a swept) error {
			return r.s.pauseReview(ctx, r.alpha(), a.run, model.StopOther, "paused by the test")
		}},
	} {
		t.Run(c.name+"_fails_on_each_unreadable_or_unwritable_store_call", func(t *testing.T) {
			if n := stepSweep(t, pendingStepRig, c.step); n == 0 {
				t.Fatal("the step made no store call")
			}
		})
	}
}

// see SCENARIOS MG-41
func TestGateRetryFaults(t *testing.T) {
	p := config.Project{Name: projAlpha}
	task := model.Task{ID: "a1", Project: projAlpha, Title: titleLoop, State: model.TaskRunning, Shape: model.ShapePR, PR: prNumber}
	res := blockedFor(model.ReasonNeedsDecision)
	older := model.Run{ID: RunID("a1", 1), TaskID: "a1", Number: 1, State: model.RunRolledOver, Result: &donePR}
	blocked := model.Run{ID: RunID("a1", 2), TaskID: "a1", Number: 2, State: model.RunReported, Result: &res}

	t.Run("MG-41_an_unreadable_answer_to_the_block_fails_the_head_retry_and_reads_no_head", func(t *testing.T) {
		g, _ := newUnitGate(t, Deps{Store: closedStore(t, clock.NewManual(epoch))})
		err := g.fireHeadRetry(t.Context(), p, store.Timer{TaskID: "a1", Kind: TimerHeadRetry}, task, []model.Run{older, blocked})
		if err == nil || !strings.Contains(err.Error(), "read the owner's answer to the block of "+string(blocked.ID)) {
			t.Errorf("fireHeadRetry = %v, want the unreadable answer named with its run", err)
		}
	})

	t.Run("MG-41_unreadable_facts_on_a_restart_after_a_gate_retry_are_an_error", func(t *testing.T) {
		rc, _ := newUnitReconciler(t, Deps{Store: closedStore(t, clock.NewManual(epoch))})
		if err := rc.resumeRetry(t.Context(), p, older); err == nil || !strings.Contains(err.Error(), "read the facts") {
			t.Errorf("resumeRetry = %v, want the read error", err)
		}
	})

	t.Run("MG-41_a_restart_leaves_a_gate_retry_past_the_cursor_to_the_first_step", func(t *testing.T) {
		st := storetest.Open(t, clock.NewManual(epoch))
		rc, host := newUnitReconciler(t, Deps{Store: st})
		if err := st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error { return tx.CreateTask(ctx, task) }); err != nil {
			t.Fatal(err)
		}
		if err := rc.resumeRetry(t.Context(), p, older); err != nil || len(host.events) != 1 {
			t.Fatalf("resumeRetry without a retry = %v, events %v; want one event", err, host.events)
		}
		if err := st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventGateRetried, Project: projAlpha, TaskID: "a1"})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if err := rc.resumeRetry(t.Context(), p, older); err != nil || len(host.events) != 1 {
			t.Errorf("resumeRetry = %v, events %v; want the retry left to the first step", err, host.events)
		}
	})

	for _, c := range []struct {
		name  string
		state model.RunState
		event model.EventType
		want  error
	}{
		{"a_run_at_work_that_cannot_be_marked_reported_fails_the_step", model.RunWorking, model.EventGateRetried, errStoreFault},
		{"a_run_that_ended_without_a_result_is_not_gated", model.RunFailed, model.EventGateRetried, nil},
		{"a_run_at_work_is_not_gated_without_a_gate_retry", model.RunWorking, model.EventResultReported, nil},
	} {
		t.Run("MG-41_"+c.name, func(t *testing.T) {
			st := storetest.Open(t, clock.NewManual(epoch))
			run := model.Run{ID: RunID("a1", 1), TaskID: "a1", Number: 1, Slot: 1, Token: "t1", State: model.RunWorking}
			if err := st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
				if err := tx.CreateTask(ctx, task); err != nil {
					return err
				}
				if err := tx.CreateRun(ctx, run); err != nil || c.state == model.RunWorking {
					return err
				}
				return tx.SetRunState(ctx, run.ID, c.state, "ended by the test")
			}); err != nil {
				t.Fatal(err)
			}
			g, host := newUnitGate(t, Deps{Store: st})
			host.reportErr = errStoreFault
			gated, err := g.gateRetried(t.Context(), p, task, model.Event{Type: c.event, TaskID: "a1", RunID: run.ID})
			if gated || !errors.Is(err, c.want) {
				t.Errorf("gateRetried = %t, %v; want false, %v", gated, err, c.want)
			}
		})
	}
}
