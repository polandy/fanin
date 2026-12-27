package sched

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

const (
	ownerFinding = "the rate limit guard got looser; add the failure test"
	backHead     = "head2"
)

// gatedBackRig is a guard-loosening PR task a1 whose green PR waits for the go with its gated question open.
func gatedBackRig(t *testing.T, cfg config.Config, prep ...func(*mergeRig)) (*mergeRig, model.Run, *owner.Service) {
	t.Helper()
	r := prRig(t, cfg)
	for _, f := range prep {
		f(r)
	}
	svc := r.withOwner()
	r.f.files = []string{guardedMakefile}
	r.f.patches = []forge.FilePatch{{Path: guardedMakefile, Patch: looseningPatch}}
	r.gates = &fakeGates{forge: r.f, guard: []string{guardedMakefile}}
	r.start()
	run := r.startPR("a1", "")
	r.withContext(run.ID, bigContext)
	r.report(run, donePR)
	r.until(func() bool { return len(r.gatedQuestions()) == 1 })
	return r, run, svc
}

// sendBack answers the open gated question of a1 with Send it back and ownerFinding.
func (r *mergeRig) sendBack(svc *owner.Service) {
	r.t.Helper()
	if _, err := svc.AnswerText(r.ctx(), "a1", "3", ownerFinding, owner.Ref{}); err != nil {
		r.t.Fatal(err)
	}
}

// see SCENARIOS MG-51
func TestGatedSendBackResumesWorker(t *testing.T) {
	parallel(t)
	t.Run("MG-51_the_gated_question_offers_send_it_back_as_a_free_text_option", func(t *testing.T) {
		r, _, _ := gatedBackRig(t, mergeConfig())
		q := r.gatedQuestions()[0]
		if len(q.Options) != 3 || q.Options[2].Label != model.GatedSendBack || !q.Options[2].FreeText ||
			q.Options[0].Label != model.GatedGo || q.Recommended != 0 {
			t.Errorf("options = %+v, want Go (recommended), Leave it and a free-text %q", q.Options, model.GatedSendBack)
		}
	})
	t.Run("MG-51_send_it_back_resumes_the_worker_with_the_owner_finding_and_merges_nothing", func(t *testing.T) {
		r, run, svc := gatedBackRig(t, mergeConfig())
		r.sendBack(svc)
		text := r.backAtWork(run, 1)
		if !strings.Contains(text, ownerFinding) || !strings.Contains(text, OwnerFindingLead) {
			t.Errorf("nudge = %q, want the owner's finding %q", text, ownerFinding)
		}
		r.noMerge()
		if n := len(r.gatedQuestions()); n != 0 {
			t.Errorf("open gated questions = %d, want none", n)
		}
		if n := len(r.events("a1", model.EventOwnerGo)); n != 0 {
			t.Errorf("owner_go events = %d, want none: sending back is no go", n)
		}
	})
	t.Run("MG-51_the_new_head_is_gated_in_the_normal_way_and_asks_again", func(t *testing.T) {
		r, run, svc := gatedBackRig(t, mergeConfig())
		r.sendBack(svc)
		r.backAtWork(run, 1)
		r.f.answer(headed(greenPR(), backHead))
		r.report(run, donePR)
		r.until(func() bool { qs := r.gatedQuestions(); return len(qs) == 1 && qs[0].Head == backHead })
		r.noMerge()
	})
	t.Run("MG-51_a_cold_worker_is_handed_over_to_a_fresh_run_with_the_owner_finding", func(t *testing.T) {
		r, run, svc := gatedBackRig(t, coldConfig())
		r.noBackground()
		r.advance(pastTTL)
		r.sendBack(svc)
		fresh := RunID("a1", 2)
		r.until(r.runIn(fresh, model.RunWorking))
		if got := r.run(run.ID).State; got != model.RunRolledOver {
			t.Errorf("run 1 = %s, want rolled_over", got)
		}
		starts := r.rt.starts()
		if got := starts[len(starts)-1].Prompt; !strings.Contains(got, ownerFinding) {
			t.Errorf("fresh run prompt = %q, want the owner's finding", got)
		}
		r.noMerge()
	})
}

// see SCENARIOS MG-52
func TestSentBackHeadNeverMerges(t *testing.T) {
	parallel(t)
	t.Run("MG-52_a_done_pr_on_the_head_the_owner_sent_back_goes_to_the_owner_and_merges_nothing", func(t *testing.T) {
		r, run, svc := gatedBackRig(t, mergeConfig())
		r.sendBack(svc)
		r.backAtWork(run, 1)
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		r.noMerge()
		if n := len(r.gatedQuestions()); n != 0 {
			t.Errorf("open gated questions = %d, want none for the sent back head", n)
		}
		if err := svc.Go(r.ctx(), "a1"); err == nil {
			t.Error("Go on the sent back head = nil, want it refused")
		}
	})
	t.Run("MG-52_a_send_back_the_loop_left_alone_applies_at_the_next_gate_turn_on_that_head", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.withOwner()
		r.f.files = []string{guardedMakefile}
		r.f.patches = []forge.FilePatch{{Path: guardedMakefile, Patch: looseningPatch}}
		r.gates = &fakeGates{forge: r.f, guard: []string{guardedMakefile}}
		r.start()
		run := r.startPR("a1", "")
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventOwnerSentBack, Project: projAlpha, TaskID: "a1",
				Detail: ownerFinding, Attrs: model.Attrs{model.AttrHead: greenPR().HeadSHA}})
			return err
		})
		r.quiet()
		if n := len(r.rt.sent(run.Worker.Agent)); n != 0 {
			t.Fatalf("nudges = %d, want none while the task runs", n)
		}
		r.report(run, donePR)
		text := r.backAtWork(run, 1)
		if !strings.Contains(text, ownerFinding) {
			t.Errorf("nudge = %q, want the owner's finding", text)
		}
		r.noMerge()
		if n := len(r.gatedQuestions()); n != 0 {
			t.Errorf("open gated questions = %d, want none for the sent back head", n)
		}
	})
	t.Run("MG-52_a_deferred_send_back_on_a_head_that_turned_red_still_gives_the_worker_the_owner_finding", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.withOwner()
		r.start()
		run := r.startPR("a1", "")
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventOwnerSentBack, Project: projAlpha, TaskID: "a1",
				Detail: ownerFinding, Attrs: model.Attrs{model.AttrHead: redPR().HeadSHA}})
			return err
		})
		r.quiet()
		r.f.answer(redPR())
		r.report(run, donePR)
		text := r.backAtWork(run, 1)
		if !strings.Contains(text, ownerFinding) || !strings.Contains(text, SentBackRedLead) {
			t.Errorf("nudge = %q, want the owner's finding %q and the red after %q", text, ownerFinding, SentBackRedLead)
		}
		r.noMerge()
	})
	t.Run("MG-52_a_deferred_send_back_on_a_head_that_conflicts_with_its_base_still_gives_the_worker_the_owner_finding", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.withOwner()
		r.start()
		run := r.startPR("a1", "")
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventOwnerSentBack, Project: projAlpha, TaskID: "a1",
				Detail: ownerFinding, Attrs: model.Attrs{model.AttrHead: conflictPR().HeadSHA}})
			return err
		})
		r.quiet()
		r.f.answer(conflictPR())
		r.report(run, donePR)
		text := r.backAtWork(run, 1)
		if !strings.Contains(text, ownerFinding) || !strings.Contains(text, SentBackRedLead) {
			t.Errorf("nudge = %q, want the owner's finding %q and the red after %q", text, ownerFinding, SentBackRedLead)
		}
		r.noMerge()
	})
	t.Run("MG-52_a_deferred_send_back_on_a_pr_merged_elsewhere_settles_the_task_and_nudges_no_worker", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.withOwner()
		r.ciFixes = &fakeCIFixes{merged: map[int]bool{prNumber: true}}
		r.start()
		run := r.startPR("a1", "")
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventOwnerSentBack, Project: projAlpha, TaskID: "a1",
				Detail: ownerFinding, Attrs: model.Attrs{model.AttrHead: mergedPR().HeadSHA}})
			return err
		})
		r.quiet()
		r.f.answer(mergedPR())
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if got := r.lastDetail("a1"); !strings.HasPrefix(got, MergedOutsideDetail) {
			t.Errorf("task detail = %q, want %q...", got, MergedOutsideDetail)
		}
		if n := len(r.rt.sent(run.Worker.Agent)); n != 0 {
			t.Errorf("nudges = %d, want none for a PR merged elsewhere", n)
		}
	})
	t.Run("MG-52_a_delivered_send_back_on_a_head_reported_red_again_takes_the_red_path", func(t *testing.T) {
		r, run, svc := gatedBackRig(t, mergeConfig())
		r.sendBack(svc)
		r.backAtWork(run, 1)
		r.f.answer(redPR())
		r.report(run, donePR)
		text := r.backAtWork(run, 2)
		if strings.Contains(text, ownerFinding) {
			t.Errorf("nudge = %q, want the red nudge without the delivered finding", text)
		}
		r.noMerge()
	})
}

// toldFinding reports whether a message to run's worker carried the owner's finding.
func (r *mergeRig) toldFinding(run model.Run) bool {
	for _, text := range r.rt.sent(run.Worker.Agent) {
		if strings.Contains(text, ownerFinding) {
			return true
		}
	}
	return false
}

// see SCENARIOS MG-52
func TestSentBackHeadNeverMergesOnItsOwn(t *testing.T) {
	parallel(t)
	t.Run("MG-52_a_send_back_while_the_merge_of_that_head_waits_for_the_base_ci_merges_nothing", func(t *testing.T) {
		r := prRig(t, mergeConfig(), draftPR())
		svc := r.withOwner()
		base := &fakeBaseCI{answers: []forge.BranchHead{greenBase()}, started: make(chan struct{}, 8), release: make(chan struct{})}
		r.baseCI = base
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(func() bool { return len(r.gatedQuestions()) == 1 })
		r.f.answer(greenPR())
		r.armGateTimer("a1")
		r.await(base.started)
		r.sendBack(svc)
		r.nudgedWith(run, 1)
		close(base.release)
		r.noBackground()
		if heads := r.m.boundHeads(); len(heads) != 0 {
			t.Errorf("merged heads = %v, want none after the send back", heads)
		}
	})
	t.Run("MG-52_an_older_head_the_owner_sent_back_never_merges", func(t *testing.T) {
		r := prRig(t, mergeConfig(), draftPR())
		svc := r.withOwner()
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(func() bool { return len(r.gatedQuestions()) == 1 })
		r.sendBack(svc)
		r.backAtWork(run, 1)
		r.f.answer(headed(draftPR(), backHead))
		r.report(run, donePR)
		r.until(func() bool { qs := r.gatedQuestions(); return len(qs) == 1 && qs[0].Head == backHead })
		r.sendBack(svc)
		r.backAtWork(run, 2)
		r.f.answer(greenPR())
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if heads := r.m.boundHeads(); slices.Contains(heads, greenPR().HeadSHA) {
			t.Errorf("merged heads = %v, want the older sent back head %s never merged", heads, greenPR().HeadSHA)
		}
	})
}

// see SCENARIOS MG-52
func TestSentBackFindingIsDelivered(t *testing.T) {
	parallel(t)
	slotRig := func(t *testing.T) (*mergeRig, model.Run, *owner.Service) {
		cfg := mergeConfig()
		cfg.Projects[0].MaxParallel, cfg.Projects[0].MaxActivePRs = 1, 4
		r, run, svc := gatedBackRig(t, cfg)
		r.addTask(ownerTask("a2"))
		r.until(r.runIn(RunID("a2", 1), model.RunWorking))
		r.sendBack(svc)
		r.until(func() bool { return len(r.events("a1", model.EventSlotWaitStarted)) == 1 })
		return r, run, svc
	}
	readHead := func(r *mergeRig, run model.Run) {
		r.onLoop(func(ctx context.Context) {
			p, _ := r.s.project(projAlpha)
			r.s.readHead(ctx, p, "a1", r.run(run.ID), prNumber)
		})
	}
	t.Run("MG-52_a_head_that_moves_during_the_slot_wait_still_gives_the_worker_the_finding", func(t *testing.T) {
		r, run, _ := slotRig(t)
		r.f.answer(headed(greenPR(), backHead))
		readHead(r, run)
		r.report(r.run(RunID("a2", 1)), model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision, Text: "x"})
		r.noBackground()
		r.advance(2 * SlotRepoll)
		r.until(func() bool { return r.toldFinding(run) })
		if n := len(r.gatedQuestions()); n != 0 {
			t.Errorf("open gated questions = %d, want none before the worker read the finding", n)
		}
		r.noMerge()
	})
	t.Run("MG-52_a_new_head_that_needs_no_go_never_merges_before_the_worker_read_the_finding", func(t *testing.T) {
		cfg := mergeConfig()
		cfg.Projects[0].MaxParallel, cfg.Projects[0].MaxActivePRs = 1, 4
		r := prRig(t, cfg, draftPR())
		svc := r.withOwner()
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(func() bool { return len(r.gatedQuestions()) == 1 })
		r.addTask(ownerTask("a2"))
		r.until(r.runIn(RunID("a2", 1), model.RunWorking))
		r.sendBack(svc)
		r.until(func() bool { return len(r.events("a1", model.EventSlotWaitStarted)) == 1 })
		r.f.answer(headed(greenPR(), backHead))
		readHead(r, run)
		r.noBackground()
		if heads := r.m.boundHeads(); len(heads) != 0 {
			t.Errorf("merged heads = %v, want none before the worker read the finding", heads)
		}
	})
	t.Run("MG-52_a_failed_nudge_record_delivers_the_finding_again", func(t *testing.T) {
		r, run, svc := gatedBackRig(t, mergeConfig())
		r.sqlOnLoop("CREATE TRIGGER fault_nudge BEFORE INSERT ON events WHEN NEW.type_id = " +
			"(SELECT id FROM event_types WHERE name = 'worker_nudged') BEGIN SELECT RAISE(ABORT, 'injected fault'); END")
		r.sendBack(svc)
		r.until(r.logged("record the nudge of run"))
		r.sqlOnLoop("DROP TRIGGER fault_nudge")
		r.noBackground()
		r.advance(RetryAfter)
		r.until(func() bool { return r.toldFinding(run) })
		r.until(func() bool { return len(r.events("a1", model.EventSentBackDelivered)) == 1 })
		r.noMerge()
	})
}

// see SCENARIOS MG-52
func TestSentBackDeliveredOnlyWhenSent(t *testing.T) {
	parallel(t)
	delivered := func(r *mergeRig) int { return len(r.events("a1", model.EventSentBackDelivered)) }
	t.Run("MG-52_a_send_back_the_quota_backoff_holds_reaches_the_worker_after_a_restart", func(t *testing.T) {
		cfg := mergeConfig()
		cfg.Projects[0].MaxParallel, cfg.Projects[0].MaxActivePRs = 3, 4
		r, run, svc := gatedBackRig(t, cfg)
		other := r.startOwner("a2")
		r.send(other.Worker.Agent, limitedIdle(r.clk.Now().Add(quotaWait)))
		r.quiet()
		r.sendBack(svc)
		r.until(r.logged(QuotaNudgeDeferred))
		r.quiet()
		if n := delivered(r); n != 0 || r.toldFinding(run) {
			t.Fatalf("sent_back_delivered = %d during the backoff, want none: the finding is not sent yet", n)
		}
		r.restart()
		r.advance(quotaWait)
		r.until(func() bool { return r.toldFinding(run) })
		r.until(func() bool { return delivered(r) == 1 })
		r.noMerge()
	})
	t.Run("MG-52_a_send_back_held_for_a_down_host_reaches_the_worker_after_a_restart", func(t *testing.T) {
		r, run, svc := gatedBackRig(t, mergeConfig(), func(r *mergeRig) { r.far = &fakeHosts{state: model.HostUp} })
		r.setFar(model.HostTunnelDown)
		r.sendBack(svc)
		r.until(func() bool { return len(r.events("a1", model.EventHostHeld)) > 0 })
		r.quiet()
		if n := delivered(r); n != 0 || r.toldFinding(run) {
			t.Fatalf("sent_back_delivered = %d while the host is down, want none: the finding is not sent yet", n)
		}
		r.restart()
		r.setFar(model.HostUp)
		r.until(func() bool { return r.toldFinding(run) })
		r.until(func() bool { return delivered(r) == 1 })
		r.noMerge()
	})
	t.Run("MG-52_a_send_back_to_a_cold_worker_on_a_down_host_reaches_a_fresh_run_after_a_restart", func(t *testing.T) {
		r, _, svc := gatedBackRig(t, coldConfig(), func(r *mergeRig) { r.far = &fakeHosts{state: model.HostUp} })
		r.noBackground()
		r.advance(pastTTL)
		r.setFar(model.HostTunnelDown)
		r.sendBack(svc)
		r.until(func() bool { return len(r.events("a1", model.EventHostHeld)) > 0 })
		r.quiet()
		if n := delivered(r); n != 0 {
			t.Fatalf("sent_back_delivered = %d while the handover waits for the host, want none", n)
		}
		r.restart()
		r.setFar(model.HostUp)
		fresh := RunID("a1", 2)
		r.until(r.runIn(fresh, model.RunWorking))
		starts := r.rt.starts()
		if got := starts[len(starts)-1].Prompt; !strings.Contains(got, ownerFinding) {
			t.Errorf("fresh run prompt = %q, want the owner's finding", got)
		}
		r.until(func() bool { return delivered(r) == 1 })
		r.noMerge()
	})
	t.Run("MG-52_a_failed_forge_merge_call_records_its_end", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.m.err = errMerge
		r.start()
		r.ready("a1", prNumber)
		r.goMerge("a1")
		r.until(func() bool { return len(r.eventsOf("a1", model.EventMergeCallFailed)) == 1 })
		ev := r.eventsOf("a1", model.EventMergeCallFailed)[0]
		if ev.Attrs[model.AttrHead] != headFirst {
			t.Errorf("merge_call_failed head = %q, want %q", ev.Attrs[model.AttrHead], headFirst)
		}
	})
}

// see SCENARIOS MG-53
func TestLoopTransitionStaysOnTheLoop(t *testing.T) {
	parallel(t)
	t.Run("MG-53_a_loop_state_transition_on_a_background_goroutine_is_refused_and_writes_nothing", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		errs := make(chan error, 1)
		ran := false
		h.onLoop(func(ctx context.Context) {
			h.s.goCounted(ctx, h.s.d.Log, func(ctx context.Context) {
				errs <- h.s.transition(ctx, func(context.Context, *store.Tx) error {
					ran = true
					return nil
				})
			})
		})
		if err := <-errs; !errors.Is(err, ErrOffLoop) || ran {
			t.Errorf("transition off the loop = %v (ran %v), want ErrOffLoop and nothing run", err, ran)
		}
	})
	t.Run("MG-53_a_plain_merge_checks_the_send_backs_off_the_loop_while_the_loop_works_on", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		in, release := make(chan struct{}, 1), make(chan struct{})
		r.m.during = func() {
			in <- struct{}{}
			<-release
		}
		r.start()
		r.ready("a1", prNumber)
		r.goMerge("a1")
		r.until(func() bool { return len(r.m.boundHeads()) == 1 })
		<-in
		r.armGateTimer("a1")
		r.advance(time.Second)
		close(release)
		r.until(r.taskIn("a1", model.TaskDone))
		if n := len(r.eventsOf("a1", model.EventMergeCalled)); n != 1 {
			t.Errorf("merge_called = %d events, want one", n)
		}
	})
}
