package sched

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/arbiter"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/verify"
)

// stepRig builds a merge rig whose loop is not started yet and returns it with the call that brings a1 to the
// state the swept step starts from.
type stepRig func(t *testing.T) (*mergeRig, func() model.Run)

// swept is a1 as the store held it before the swept step: its task, its runs and the run the rig returned.
type swept struct {
	task model.Task
	runs []model.Run
	run  model.Run
}

// loopStep is one call into the scheduler on its loop.
type loopStep func(r *mergeRig, ctx context.Context, a swept) error

// stepSweep runs step on the parked loop of a fresh rig once per store call step makes, with that call failing: the
// fault is step's error or a logged one, never lost. It returns the store calls of the step.
func stepSweep(t *testing.T, rig stepRig, step loopStep) int64 {
	t.Helper()
	for at := int64(1); ; at += faultStride(0) {
		r, begin := rig(t)
		f := newSkipFault(t, r.inWait.Load)
		r.storeOpts = append(r.storeOpts, store.WithReadHook(f.read), store.WithWriteHook(f.write))
		r.reopen()
		r.start()
		run := begin()
		r.quiet()
		r.unchecked.Store(true)
		r.noBackground()
		a := swept{task: r.task(run.TaskID), runs: r.runs(run.TaskID), run: r.run(run.ID)}
		var err error
		r.onLoop(func(ctx context.Context) {
			f.arm(at)
			err = step(r, ctx, a)
			f.armed.Store(false)
		})
		fired, logged := f.fired.Load(), strings.Contains(r.logs.String(), errStoreFault.Error())
		r.stop()
		if !fired {
			return at - 1
		}
		if !errors.Is(err, errStoreFault) && !logged {
			t.Errorf("fault at store call %d: step = %v and no log line names the fault, want it returned or logged", at, err)
		}
	}
}

// pushedStepRig is pushedRig before its start: a1's first head went red and its run works again.
func pushedStepRig(t *testing.T) (*mergeRig, func() model.Run) {
	cfg := mergeConfig()
	cfg.Projects[0].Gate = gateConfig().Projects[0].Gate
	r := prRig(t, cfg)
	return r, func() model.Run {
		run := r.startPR("a1", "")
		r.reviewRound(run, 1)
		return r.run(run.ID)
	}
}

// pendingStepRig is a PR rig whose reported PR has pending checks and whose gate waits for them, so a1 stays gating.
func pendingStepRig(t *testing.T) (*mergeRig, func() model.Run) {
	cfg := mergeConfig()
	cfg.Projects[0].Gate = gateConfig().Projects[0].Gate
	r := prRig(t, cfg, pendingPR())
	return r, func() model.Run {
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(func() bool { return r.loopOf("a1").Gate != nil })
		return r.run(run.ID)
	}
}

// fullStepRig is a PR rig with an owner, a reviewer, a verifier, an arbiter and scope checks; a1's first run works.
func fullStepRig(t *testing.T) (*mergeRig, func() model.Run) {
	cfg := widenConfig()
	cfg.Projects[0].Arbiter = arbiterMode
	cfg.Projects[0].ModelRules = config.ModelRules{Upgrade: modelOpus}
	r, _, _ := verifyRigWith(t, cfg, greenPR())
	r.arbiter, r.scopes = &fakeArbiter{rulings: []arbiter.Result{ruled(false, confirm("B1"))}}, newFakeScopes()
	r.withOwner()
	return r, func() model.Run { return r.startScoped("a1", widenBase) }
}

// queuedStepRig is a PR rig with one slot: a1's first run works and a2 waits for the slot.
func queuedStepRig(t *testing.T) (*mergeRig, func() model.Run) {
	cfg := mergeConfig()
	cfg.Projects[0].MaxParallel = 1
	r := prRig(t, cfg)
	return r, func() model.Run {
		run := r.startPR("a1", "")
		r.addTask(ownerTask("a2"))
		return run
	}
}

// readyStepRig is a merge rig whose analysis a1 has a green verdict and waits for the go.
func readyStepRig(t *testing.T) (*mergeRig, func() model.Run) {
	r := newMergeRig(t, mergeConfig())
	return r, func() model.Run { return r.ready("a1", prNumber) }
}

// waitingStepRig is a PR rig whose a1 is ready for go.
func waitingStepRig(t *testing.T) (*mergeRig, func() model.Run) {
	r := prRig(t, mergeConfig())
	r.guarded(true)
	r.gates = &fakeGates{forge: r.f, guard: []string{guardedMakefile}}
	return r, r.readyPR
}

// see SCENARIOS WD-8
func TestStepFaultSweep(t *testing.T) {
	parallel(t)
	const newHead = "head9"
	for i, c := range []struct {
		name string
		rig  stepRig
		step loopStep
	}{
		{"a_moved_head_of_a_working_run", pushedStepRig, func(r *mergeRig, ctx context.Context, _ swept) error {
			return r.s.headSeen(ctx, r.alpha(), "a1", prNumber, headed(greenPR(), newHead))
		}},
		{"a_moved_head_of_a_gating_task", pendingStepRig, func(r *mergeRig, ctx context.Context, _ swept) error {
			return r.s.headSeen(ctx, r.alpha(), "a1", prNumber, headed(greenPR(), newHead))
		}},
		{"a_red_review_of_a_working_run", pushedStepRig, func(r *mergeRig, ctx context.Context, a swept) error {
			return r.s.redPR(ctx, r.alpha(), a.run, prNumber, gate.Result{Verdict: gate.Red, Cause: gate.CauseReview, Head: newHead})
		}},
		{"a_broken_gate", pendingStepRig, func(r *mergeRig, ctx context.Context, a swept) error {
			return r.s.gateBroken(ctx, r.alpha(), a.run, prNumber, "unreadable")
		}},
		{"a_cancel_of_a_gating_task", pendingStepRig, func(r *mergeRig, ctx context.Context, _ swept) error {
			return r.s.cancelled(ctx, r.alpha(), "a1")
		}},
		{"a_reconcile_of_a_gating_task", pendingStepRig, func(r *mergeRig, ctx context.Context, _ swept) error {
			return r.s.reconcile(ctx, "a1")
		}},
		{"a_reconcile_of_a_working_run", pushedStepRig, func(r *mergeRig, ctx context.Context, _ swept) error {
			return r.s.reconcile(ctx, "a1")
		}},
		{"a_verify_start", fullStepRig, func(r *mergeRig, ctx context.Context, a swept) error {
			return r.s.verify(ctx, r.alpha(), a.run, prNumber, headFirst)
		}},
		{"a_broken_verify_skill", fullStepRig, func(r *mergeRig, ctx context.Context, a swept) error {
			return r.s.verifyEnded(ctx, r.alpha(), a.run, prNumber, VerifyOutcome{Head: headFirst,
				Verdict: verify.VerdictSkillBroken, Reasons: []string{"no browser"}})
		}},
		{"a_review_start", fullStepRig, func(r *mergeRig, ctx context.Context, a swept) error {
			return r.s.review(ctx, r.alpha(), a.run, prNumber, headFirst)
		}},
		{"a_review_end", fullStepRig, func(r *mergeRig, ctx context.Context, a swept) error {
			return r.s.reviewEnd(ctx, r.alpha(), a.run, model.EventReviewPosted, "not ready", r.clk.Now(),
				reviewResult{verdict: model.ReviewNotReady, head: headFirst, pr: prNumber},
				model.Finding{Rule: "wrap-errors", Layer: model.LayerCheck, Path: "a.go", Severity: model.SeverityMajor})
		}},
		{"an_arbiter_start", fullStepRig, func(r *mergeRig, ctx context.Context, a swept) error {
			return r.s.arbitrate(ctx, r.alpha(), a.run, arbiterCall{pr: prNumber, why: whyStuck, escalated: true})
		}},
		{"an_arbiter_answer", fullStepRig, func(r *mergeRig, ctx context.Context, a swept) error {
			return r.s.arbiterAnswered(ctx, r.alpha(), a.run, a.task, arbiterCall{pr: prNumber, why: whyStuck, escalated: true},
				ruled(false, confirm("B1")))
		}},
		{"a_scope_widening", fullStepRig, func(r *mergeRig, ctx context.Context, a swept) error {
			return r.s.widenOrAsk(ctx, r.alpha(), a.run, plainFiles, "", "outside", entryGate)
		}},
		{"a_scope_repost", fullStepRig, func(r *mergeRig, ctx context.Context, _ swept) error {
			return r.s.repostScope(ctx, r.alpha(), "a1")
		}},
		{"an_owner_question", fullStepRig, func(r *mergeRig, ctx context.Context, a swept) error {
			return r.s.askOwner(ctx, r.alpha(), a.run, model.StopOther, whyStuck)
		}},
		{"a_handover", fullStepRig, func(r *mergeRig, ctx context.Context, a swept) error {
			return r.s.handOver(ctx, r.alpha(), a.run, "context full", model.RolloverContextFull, model.TaskFailed)
		}},
		{"a_closed_PR", fullStepRig, func(r *mergeRig, ctx context.Context, a swept) error {
			return r.s.closedPR(ctx, r.alpha(), a.run, prNumber, "closed")
		}},
		{"spent_review_nudges", fullStepRig, func(r *mergeRig, ctx context.Context, a swept) error {
			return r.s.nudgesSpent(ctx, r.alpha(), a.run, prNumber, string(model.TaskPaused), ReviewNudges)
		}},
		{"a_green_PR_that_needs_the_go", fullStepRig, func(r *mergeRig, ctx context.Context, a swept) error {
			res := gate.Result{Verdict: gate.Red, Cause: gate.CauseOwner, Head: headFirst}
			return r.s.needsGo(ctx, r.alpha(), a.run, model.GateVerdict{State: model.VerdictGreen, PR: prNumber, Head: headFirst}, res)
		}},
		{"an_expired_merge", fullStepRig, func(r *mergeRig, ctx context.Context, a swept) error {
			return r.s.mergeExpired(ctx, mergeJob{p: r.alpha(), run: a.run, pr: prNumber})
		}},
		{"a_merge_conflict", fullStepRig, func(r *mergeRig, ctx context.Context, a swept) error {
			return r.s.conflictRun(ctx, mergeJob{p: r.alpha(), run: a.run, pr: prNumber}, "conflict")
		}},
		{"a_merge_start", pendingStepRig, func(r *mergeRig, ctx context.Context, _ swept) error {
			return r.s.startMerge(ctx, r.alpha(), "a1", false)
		}},
		{"a_report_blocked_on_its_predecessor", fullStepRig, func(r *mergeRig, ctx context.Context, a swept) error {
			_, err := r.s.parkOnPredecessor(ctx, r.alpha(), a.task, a.run, model.Result{Kind: model.ResultBlocked,
				Reason: model.ReasonNeedsDecision, Text: PredecessorMarker})
			return err
		}},
		{"a_replaced_scope_owner", fullStepRig, func(r *mergeRig, ctx context.Context, a swept) error {
			_, err := r.s.replaceOwned(ctx, r.alpha(), a.run, plainFiles, nil)
			return err
		}},
		{"a_merge_error_repair", pendingStepRig, func(r *mergeRig, ctx context.Context, a swept) error {
			return r.s.driveMergeError(ctx, r.alpha(), a.task, a.runs)
		}},
		{"the_gaps_of_a_working_run", fullStepRig, func(r *mergeRig, ctx context.Context, a swept) error {
			return r.s.reconcileGaps(ctx, r.alpha(), a.task, a.runs, nil, false, false)
		}},
		{"a_repeated_red_CI", pushedStepRig, func(r *mergeRig, ctx context.Context, a swept) error {
			_, _, err := r.s.repeatRed(ctx, r.alpha(), a.run, prNumber, gate.Result{Verdict: gate.Red, Cause: gate.CauseCI,
				Head: "head1", Failed: []string{checkBuild}})
			return err
		}},
		{"the_end_of_a_merged_task", pendingStepRig, func(r *mergeRig, ctx context.Context, a swept) error {
			return r.s.mergeDone(ctx, mergeJob{p: r.alpha(), run: a.run, pr: prNumber}, "merged")
		}},
		{"a_first_head_of_a_task_gated_without_one", pushedStepRig, func(r *mergeRig, ctx context.Context, _ swept) error {
			delete(r.s.heads.gated, "a1")
			return r.s.headSeen(ctx, r.alpha(), "a1", prNumber, headed(greenPR(), newHead))
		}},
		{"a_red_CI_answer", pushedStepRig, func(r *mergeRig, ctx context.Context, a swept) error {
			return r.s.gatedPR(ctx, r.alpha(), a.run, a.task, model.GateVerdict{PR: prNumber, Head: newHead},
				gate.Result{Verdict: gate.Red, Cause: gate.CauseCI, Head: newHead, Failed: []string{checkBuild}}, nil, nil)
		}},
		{"a_timer_repair_that_escalates", fullStepRig, func(r *mergeRig, ctx context.Context, a swept) error {
			r.s.repairs["a1"] = []store.Repair{{Reason: ReconcileNoTimers, N: ReconcileMaxRepairs}}
			return r.s.reconcileGaps(ctx, r.alpha(), a.task, a.runs, nil, false, false)
		}},
		{"a_changed_queue_wait", queuedStepRig, func(r *mergeRig, ctx context.Context, _ swept) error {
			r.s.stopped[projAlpha] = true
			return r.s.liveness(ctx, r.alpha())
		}},
		{"a_conflict_of_a_PR_that_waits_for_the_go", waitingStepRig, func(r *mergeRig, ctx context.Context, a swept) error {
			r.s.goHead["a1"] = greenPR().HeadSHA
			return r.s.conflictFound(ctx, r.alpha(), a.run, prNumber, conflictPR())
		}},
		{"a_conflicting_read_of_a_PR_that_waits_for_the_go", waitingStepRig, func(r *mergeRig, ctx context.Context, _ swept) error {
			return r.s.headSeen(ctx, r.alpha(), "a1", prNumber, conflictPR())
		}},
		{"a_read_of_the_PRs_that_wait_for_the_go", waitingStepRig, func(r *mergeRig, ctx context.Context, _ swept) error {
			return r.s.readWaiting(ctx, r.alpha())
		}},
		{"a_go_of_a_PR_that_waits", waitingStepRig, func(r *mergeRig, ctx context.Context, _ swept) error {
			return r.s.ownerGo(ctx, r.alpha(), "a1", greenPR().HeadSHA)
		}},
		{"a_merge_start_of_a_green_task", readyStepRig, func(r *mergeRig, ctx context.Context, _ swept) error {
			return r.s.startMerge(ctx, r.alpha(), "a1", false)
		}},
	} {
		if racedOut(i) {
			continue
		}
		t.Run("WD-8_each_unreadable_or_unwritable_store_call_of_"+c.name+"_fails_the_step", func(t *testing.T) {
			if n := stepSweep(t, c.rig, c.step); n == 0 {
				t.Fatal("the step made no store call")
			}
		})
	}
}

// see SCENARIOS MG-8
func TestRenewCIFixUnreadableStore(t *testing.T) {
	parallel(t)
	t.Run("MG-8_an_unreadable_adoption_is_an_error_and_renews_nothing", func(t *testing.T) {
		h := newHarness(t, mergeConfig())
		base := &fakeBaseCI{answers: []forge.BranchHead{redBase()}}
		s := &Scheduler{d: Deps{Store: h.st, Clock: h.clk, BaseCI: base}}
		if err := h.st.Close(); err != nil {
			t.Fatal(err)
		}
		out, readErr, err := s.renewCIFix(t.Context(), h.cfg.Projects[0], model.Hold{ID: "h1", FixTask: "a1"}, true)
		if out != renewNone || readErr != nil || err == nil || !strings.Contains(err.Error(), "events of a1") {
			t.Errorf("renewCIFix = %v, %v, %v; want the failed read of the events of a1", out, readErr, err)
		}
		if base.reads != 0 {
			t.Errorf("base reads = %d, want none before the adoption is known", base.reads)
		}
	})
}
