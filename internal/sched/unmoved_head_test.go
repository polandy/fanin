package sched

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/scope"
	"github.com/polandy/fanin/internal/store"
)

const (
	noPushNudge = "nudge-no-push"
	lastOutput  = "nothing left to fix"
)

// redOnce is a run back at work after one fix nudge for the red build check of head h1.
func redOnce(t *testing.T, before ...func(*mergeRig)) (*mergeRig, model.Run) {
	t.Helper()
	r := prRig(t, mergeConfig(), buildRedPR("h1"))
	for _, f := range before {
		f(r)
	}
	r.start()
	run := r.startPR("a1", "")
	r.redRound(run, 1)
	return r, run
}

// notReadyOnce is a run back at work after one review nudge for blocker M1 on head h1.
func notReadyOnce(t *testing.T, before ...func(*mergeRig)) (*mergeRig, model.Run) {
	t.Helper()
	m1 := []model.Blocker{openBlocker("M1", model.BlockerMustFix)}
	r, rv := blockerRig(t, m1, m1)
	rv.desc = review.Fingerprint(forge.PR{Title: prTitle, Body: editedBody(1)})
	r.prs = forgeText{r.f}
	for _, f := range before {
		f(r)
	}
	r.start()
	run := r.startPR("a1", "")
	r.blockerRound(run, 1)
	return r, run
}

// forgeText is the live PR text of f, the one its answers carry.
type forgeText struct{ f *fakeForge }

func (v forgeText) PRView(context.Context, config.Project, int) (forge.PR, error) {
	v.f.mu.Lock()
	defer v.f.mu.Unlock()
	return forge.PR{Title: prTitle, Body: editedBody(v.f.edits)}, nil
}

// heldFailLog holds the first failed log read after it was armed until its hold is released.
type heldFailLog struct {
	armed atomic.Bool
	hold  *stepHold
}

func (l *heldFailLog) FailedLog(context.Context, config.Project, int) (string, error) {
	if l.armed.Load() {
		l.hold.first()
	}
	return "", nil
}

// reached reports whether a call entered h.
func (h *stepHold) reached() bool {
	select {
	case <-h.entered:
		return true
	default:
		return false
	}
}

// sendOff is send while one background step is held: it waits until the loop is done with ev and only that step is left.
func (r *mergeRig) sendOff(agent string, ev runtime.RunEvent) {
	r.t.Helper()
	n := r.s.applied.Load()
	r.rt.mu.Lock()
	feed := r.rt.feed(agent)
	r.rt.mu.Unlock()
	go func() { feed <- ev }()
	r.untilOff(func() bool { return r.s.applied.Load() > n && r.s.background.Load() == 1 })
	r.onLoop(func(context.Context) {})
}

// asksOwner wires the owner service, so a stop asks its stuck question.
func asksOwner(r *mergeRig) { r.withOwner() }

// neverAnswered asserts that a1 got no nudge-no-push.
func (r *mergeRig) neverAnswered() {
	r.t.Helper()
	for _, n := range r.events("a1", model.EventWorkerNudged) {
		if n == noPushNudge {
			r.t.Errorf("worker_nudged has %s, want the report to go to the gate", n)
		}
	}
}

// answeredOnce reports a1's unmoved head and asserts the one answer naming each of want, without a gate turn.
func (r *mergeRig) answeredOnce(run model.Run, first string, want ...string) {
	r.t.Helper()
	text := r.unmovedRound(run, 2)
	r.quiet()
	for _, w := range append(want, "h1") {
		if !strings.Contains(text, w) {
			r.t.Errorf("answer lacks %q:\n%s", w, text)
		}
	}
	if diff := cmp.Diff([]string{first, noPushNudge}, r.events("a1", model.EventWorkerNudged)); diff != "" {
		r.t.Errorf("nudges (-want +got):\n%s", diff)
	}
	if got := len(r.events("a1", model.EventGateStarted)); got != 1 {
		r.t.Errorf("gate starts = %d, want 1: the same head is not gated again", got)
	}
	if got := r.run(run.ID).State; got != model.RunWorking {
		r.t.Errorf("run = %s, want %s", got, model.RunWorking)
	}
}

// see SCENARIOS GH-109
func TestUnmovedHeadIsAnswered(t *testing.T) {
	t.Run("GH-109_a_report_on_the_head_with_the_red_check_names_the_check_and_the_missing_push", func(t *testing.T) {
		r, run := redOnce(t)
		r.answeredOnce(run, string(prompt.NudgeFix), checkBuild)
	})

	t.Run("GH-109_a_report_on_the_head_of_the_not_ready_review_names_the_open_findings", func(t *testing.T) {
		r, run := notReadyOnce(t)
		r.answeredOnce(run, "nudge-review", "M1", "fix M1")
	})

	t.Run("GH-109_a_stop_with_the_stored_report_counts_as_a_report", func(t *testing.T) {
		r, run := redOnce(t)
		r.send(run.Worker.Agent, idle())
		r.nudgedWith(run, 2)
		r.quiet()
		if diff := cmp.Diff([]string{string(prompt.NudgeFix), noPushNudge}, r.events("a1", model.EventWorkerNudged)); diff != "" {
			t.Errorf("nudges (-want +got):\n%s", diff)
		}
	})

	t.Run("GH-109_a_stop_before_the_answer_is_sent_is_no_second_report", func(t *testing.T) {
		log := &heldFailLog{hold: newStepHold()}
		r, run := redOnce(t, asksOwner, func(r *mergeRig) { r.failLog = log })
		r.quiet()
		log.armed.Store(true)
		r.report(run, donePR)
		r.untilOff(log.hold.reached)
		r.sendOff(run.Worker.Agent, idle())
		if got := r.task("a1").State; got != model.TaskRunning {
			t.Errorf("task = %s, want %s: the worker has not seen the answer", got, model.TaskRunning)
		}
		close(log.hold.release)
		r.nudgedWith(run, 2)
		r.send(run.Worker.Agent, idle())
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
	})

	t.Run("GH-109_the_answer_uses_up_no_fix_round", func(t *testing.T) {
		r, run := redOnce(t)
		r.unmovedRound(run, 2)
		if got := r.run(run.ID).Budget.FixRounds; got != 1 {
			t.Errorf("fix rounds = %d, want 1", got)
		}
	})

	t.Run("GH-109_a_restart_before_the_report_keeps_the_rule", func(t *testing.T) {
		r, run := redOnce(t)
		r.quiet()
		r.restart()
		r.report(run, donePR)
		r.until(func() bool { return len(r.events("a1", model.EventWorkerNudged)) >= 2 })
		if diff := cmp.Diff([]string{string(prompt.NudgeFix), noPushNudge}, r.events("a1", model.EventWorkerNudged)); diff != "" {
			t.Errorf("nudges (-want +got):\n%s", diff)
		}
	})
}

// see SCENARIOS GH-110
func TestUnmovedHeadTwiceAsksTheOwner(t *testing.T) {
	for name, tc := range map[string]struct {
		rig  func(*testing.T, ...func(*mergeRig)) (*mergeRig, model.Run)
		want string
	}{
		"red_check":        {redOnce, checkBuild},
		"not_ready_review": {notReadyOnce, "M1"},
	} {
		t.Run("GH-110_the_second_report_on_a_"+name+"_is_a_stuck_question_with_the_last_output", func(t *testing.T) {
			r, run := tc.rig(t, asksOwner)
			r.unmovedRound(run, 2)
			r.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventIdle, LastWords: lastOutput})
			r.until(r.taskIn("a1", model.TaskNeedsOwner))
			r.quiet()
			for _, w := range []string{tc.want, "h1", lastOutput} {
				if got := r.lastDetail("a1"); !strings.Contains(got, w) {
					t.Errorf("detail = %q, want %q in it", got, w)
				}
			}
			if got := r.stuckQuestion("a1").Question; !strings.Contains(got, lastOutput) {
				t.Errorf("question = %q, want the last output %q in it", got, lastOutput)
			}
			if got := len(r.events("a1", model.EventGateStarted)); got != 1 {
				t.Errorf("gate starts = %d, want 1", got)
			}
			if got := len(r.rt.sent(run.Worker.Agent)); got != 2 {
				t.Errorf("prompts = %d, want 2: the second report gets no answer", got)
			}
		})
	}

	t.Run("GH-110_the_question_recommends_resume_and_names_a_diagnosis_run_that_pushed_nothing", func(t *testing.T) {
		r, _ := failuresRig(t, modelOpus, usageLog)
		run := r.startPR("a1", "")
		r.causeRound(run, 1, "TestX")
		r.f.answer(causePR("TestX", 2))
		r.report(run, donePR)
		r.until(r.runIn(RunID("a1", 2), model.RunWorking))
		run = r.run(RunID("a1", 2))
		r.unmovedRound(run, 1)
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		q := r.stuckQuestion("a1")
		for _, w := range []string{DiagnosisFailedNote, usageTest} {
			if !strings.Contains(q.Question, w) {
				t.Errorf("question = %q, want %q in it", q.Question, w)
			}
		}
		if got := q.Options[q.Recommended].Label; got != owner.StuckResume {
			t.Errorf("recommended = %q, want %q", got, owner.StuckResume)
		}
	})

	t.Run("GH-110_the_owners_retry_gate_gates_the_same_head", func(t *testing.T) {
		r, run := redOnce(t, asksOwner)
		r.unmovedRound(run, 2)
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		r.retryGate()
		r.gateStarts(2)
	})
}

// see SCENARIOS GH-111
func TestUnmovedHeadStillGated(t *testing.T) {
	// green is h1 with build finished green after the red verdict, under the check name of the red.
	green := func(name string) forge.PR {
		pr := headed(greenPR(), "h1")
		pr.Checks[0].Name, pr.Checks[0].UpdatedAt = name, epoch.Add(time.Hour)
		return pr
	}

	t.Run("GH-111_a_moved_head_is_gated", func(t *testing.T) {
		r, run := redOnce(t)
		r.f.answer(greenAt("h2"))
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		r.neverAnswered()
	})

	t.Run("GH-111_a_red_check_that_runs_again_is_gated", func(t *testing.T) {
		r, run := redOnce(t)
		pr := buildRedPR("h1")
		pr.Checks[0].State = forge.CheckPending
		r.f.answer(pr)
		r.report(run, donePR)
		r.gateStarts(2)
		r.neverAnswered()
	})

	t.Run("GH-111_a_description_check_that_went_green_on_the_same_head_merges", func(t *testing.T) {
		red := buildRedPR("h1")
		red.Checks[0].Name = descriptionChecks[0]
		r := prRig(t, mergeConfig(), red)
		r.start()
		run := r.startPR("a1", "")
		r.redRound(run, 1)
		r.f.answer(green(descriptionChecks[0]))
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		r.neverAnswered()
	})

	t.Run("GH-111_an_edited_PR_body_is_gated_while_its_check_still_shows_the_old_red", func(t *testing.T) {
		r, run := redOnce(t)
		pr := buildRedPR("h1")
		pr.Body = "the body the check asked for"
		r.f.answer(pr)
		r.report(run, donePR)
		r.gateStarts(2)
		r.neverAnswered()
	})

	t.Run("GH-111_an_edited_PR_body_after_a_not_ready_review_is_reviewed_again", func(t *testing.T) {
		r, run := notReadyOnce(t)
		r.reportEdited(run)
		r.gateStarts(2)
		r.neverAnswered()
	})

	t.Run("GH-111_an_edited_PR_body_is_seen_in_the_PR_read_of_the_report", func(t *testing.T) {
		r, run := notReadyOnce(t, func(r *mergeRig) { r.prs = errView{} })
		r.reportEdited(run)
		r.quiet()
		if r.neverAnswered(); !t.Failed() {
			r.gateStarts(2)
		}
	})

	t.Run("GH-111_a_red_only_on_the_scope_status_is_gated", func(t *testing.T) {
		pr := buildRedPR("h1")
		pr.Checks[0].Name = scope.Context
		r := prRig(t, mergeConfig(), pr)
		r.start()
		run := r.startPR("a1", "")
		r.redRound(run, 1)
		r.report(run, donePR)
		r.gateStarts(2)
		r.neverAnswered()
	})

	t.Run("GH-111_a_red_only_on_the_checks_of_a_ci_hold_parks_on_the_hold", func(t *testing.T) {
		r, run := redOnce(t)
		r.ciHoldOnBuild()
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskPaused))
		r.neverAnswered()
	})
}

// see SCENARIOS GH-111
func TestOpenReview(t *testing.T) {
	const never = int64(1) << 40
	accepted := openBlocker("M1", model.BlockerMustFix)
	accepted.Status = model.BlockerAccepted
	for name, tc := range map[string]struct {
		sent  int64
		text  string
		setup func(*mergeRig, *fakeReviewer)
		want  bool
	}{
		"the_open_finding_the_worker_was_sent_back_with": {sent: never, want: true},
		"not_a_review_newer_than_the_send_back":          {sent: 1},
		"not_a_finding_the_worker_disputes":              {sent: never, text: "M1: disputed: the rule does not apply"},
		"not_a_blocker_the_owner_accepted": {sent: never, setup: func(r *mergeRig, _ *fakeReviewer) {
			r.tx(func(ctx context.Context, tx *store.Tx) error {
				task, err := tx.Task(ctx, "a1")
				if err != nil {
					return err
				}
				_, err = tx.SaveBlockers(ctx, task, prNumber, []model.Blocker{accepted}, nil, model.BlockerProgress{Rounds: 1})
				return err
			})
		}},
		"not_a_review_whose_failed_fact_passes_now": {sent: never, setup: func(_ *mergeRig, rv *fakeReviewer) {
			rv.setFactsNow("h1", factOK)
		}},
	} {
		t.Run("GH-111_"+name, func(t *testing.T) {
			r, rv := freshRig(t, 0, factBroken, []model.Blocker{openBlocker("M1", model.BlockerMustFix)})
			rv.setFactsNow("h1", factBroken)
			r.arbiter = &fakeArbiter{}
			r.start()
			run := r.startPR("a1", "")
			r.redRound(run, 1)
			if tc.setup != nil {
				tc.setup(r, rv)
			}
			run.Result = &model.Result{Kind: model.ResultDonePR, PR: prNumber, Text: tc.text}
			r.onLoop(func(ctx context.Context) {
				got, err := r.s.openReview(ctx, r.alpha(), run, prNumber, headed(greenPR(), "h1"), tc.sent)
				if err != nil || got != tc.want {
					t.Errorf("openReview = %v, %v, want %v", got, err, tc.want)
				}
			})
		})
	}
}

func TestUnmovedReportUnreadableStore(t *testing.T) {
	t.Run("GH-109_an_unreadable_store_is_an_error_never_a_verdict", func(t *testing.T) {
		clk := clock.NewManual(epoch)
		s := loopSched(t, closedStore(t, clk), clk)
		s.heads.gated["a1"] = "h1"
		p, run := mergeConfig().Projects[0], model.Run{ID: RunID("a1", 1), TaskID: "a1", State: model.RunReported, Result: &donePR}
		pr := buildRedPR("h1")
		if handled, err := s.unmovedReport(t.Context(), p, run, prNumber, pr); err == nil || handled {
			t.Errorf("unmovedReport = %v, %v, want an error", handled, err)
		}
		if _, err := s.openChecks(t.Context(), p, run, pr); err == nil {
			t.Error("openChecks = nil error, want one")
		}
		if _, err := s.redElsewhere(t.Context(), p, run, model.GateVerdict{Head: "h1"}); err == nil {
			t.Error("redElsewhere = nil error, want one")
		}
		if _, err := s.openReview(t.Context(), p, run, prNumber, pr, 1); err == nil {
			t.Error("openReview = nil error, want one")
		}
		if err := s.answerUnmoved(t.Context(), p, run, prNumber, "h1", openRed{checks: []string{checkBuild}}); err == nil {
			t.Error("answerUnmoved = nil error, want one")
		}
		if err := s.askUnmoved(t.Context(), p, run, prNumber, "h1", openRed{review: true}); err == nil {
			t.Error("askUnmoved = nil error, want one")
		}
	})
}

// see SCENARIOS GH-109
func TestOpenChecksOfTheVerdict(t *testing.T) {
	r := prRig(t, mergeConfig(), buildRedPR("h1"))
	r.start()
	run := r.startPR("a1", "")
	open := func() (checks []string, err error) {
		r.onLoop(func(ctx context.Context) { checks, err = r.s.openChecks(ctx, r.alpha(), run, buildRedPR("h1")) })
		return checks, err
	}
	if got, err := open(); err != nil || len(got) != 0 {
		t.Errorf("GH-109: open checks without a verdict = %q, %v, want none", got, err)
	}
	r.tx(func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventGateVerdict, Project: projAlpha, TaskID: "a1", RunID: run.ID,
			Detail: "junk"})
		return err
	})
	if got, err := open(); err == nil {
		t.Errorf("GH-109: open checks of an unreadable verdict = %q, want an error", got)
	}
}
