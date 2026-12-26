package sched

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/ledger"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

func openBlocker(id string, class model.BlockerClass) model.Blocker {
	return model.Blocker{ID: id, Class: class, Summary: "fix " + id, Evidence: "x.go:1", Acceptance: "done " + id,
		Status: model.BlockerOpen}
}

func doneBlocker(id string) model.Blocker {
	b := openBlocker(id, model.BlockerMustFix)
	b.Status = model.BlockerDone
	return b
}

// blockerRig is a review rig whose reviews are Not ready and post a red fanin/review on heads h1, h2, ...; the
// i-th review returns rounds[i].
func blockerRig(t *testing.T, rounds ...[]model.Blocker) (*mergeRig, *fakeReviewer) {
	t.Helper()
	return blockerRigCfg(t, mergeConfig(), rounds...)
}

// blockerRigCfg is blockerRig on the project config cfg.
func blockerRigCfg(t *testing.T, cfg config.Config, rounds ...[]model.Blocker) (*mergeRig, *fakeReviewer) {
	t.Helper()
	var posts []forge.PR
	for i := range rounds {
		posts = append(posts, headed(reviewRedPR(), fmt.Sprintf("h%d", i+1)))
	}
	r, rv := reviewRig(t, cfg, noReviewPR("h1"), posts...)
	rv.verdict = model.ReviewNotReady
	rv.blockers = rounds
	return r, rv
}

// blockerRound reports the PR on a new head and waits for the nudge that follows its Not ready review.
func (r *mergeRig) blockerRound(run model.Run, n int) {
	r.t.Helper()
	if n > 1 {
		r.f.answer(noReviewPR(fmt.Sprintf("h%d", n)))
	}
	r.redRound(run, n)
}

// blockerRoundText is blockerRound returning the nudge text.
func (r *mergeRig) blockerRoundText(run model.Run, n int) string {
	r.t.Helper()
	return r.redRound(run, n)
}

func (r *mergeRig) progress(project string, pr int) model.BlockerProgress {
	r.t.Helper()
	_, prog, err := r.st.BlockerLedger(r.t.Context(), project, pr)
	if err != nil {
		r.t.Fatal(err)
	}
	return prog
}

// see SCENARIOS OC-26
func TestBlockerProgressBudget(t *testing.T) {
	parallel(t)
	t.Run("OC-26_a_round_that_shrinks_the_open_must_fix_set_uses_no_budget", func(t *testing.T) {
		r, _ := blockerRig(t,
			[]model.Blocker{openBlocker("B1", model.BlockerMustFix), openBlocker("B2", model.BlockerMustFix)},
			[]model.Blocker{doneBlocker("B1"), openBlocker("B2", model.BlockerMustFix)},
			[]model.Blocker{doneBlocker("B2")})
		r.start()
		run := r.startPR("a1", "")
		r.blockerRound(run, 1)
		r.blockerRound(run, 2)
		if got := r.progress(projAlpha, 42); got != (model.BlockerProgress{Rounds: 2}) {
			t.Errorf("progress after a shrinking round = %+v, want 2 rounds and none stalled", got)
		}
		if got := r.task("a1").State; got != model.TaskRunning {
			t.Errorf("task state = %s, want %s", got, model.TaskRunning)
		}
	})
}

// see SCENARIOS OC-27
func TestBlockerEscalation(t *testing.T) {
	parallel(t)
	t.Run("OC-27_two_rounds_without_progress_hand_the_task_to_the_owner", func(t *testing.T) {
		b := []model.Blocker{openBlocker("B1", model.BlockerMustFix)}
		r, _ := blockerRig(t, b, b, b)
		r.start()
		run := r.startPR("a1", "")
		r.blockerRound(run, 1)
		r.blockerRound(run, 2)
		if got := r.progress(projAlpha, 42); got.Stalled != 1 || r.task("a1").State != model.TaskRunning {
			t.Fatalf("after one stalled round: progress %+v, state %s; want 1 stalled and running", got,
				r.task("a1").State)
		}
		r.f.answer(noReviewPR("h3"))
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if got := r.progress(projAlpha, 42); got.Stalled != ledger.MaxStalled {
			t.Errorf("stalled rounds = %d, want %d", got.Stalled, ledger.MaxStalled)
		}
		if d := r.lastDetail("a1"); !strings.Contains(d, "B1") || !strings.Contains(d, "without progress") {
			t.Errorf("task detail = %q, want the open blocker and the lack of progress", d)
		}
	})
}

// withImpact is b with an impact.
func withImpact(b model.Blocker, impact model.BlockerImpact) model.Blocker {
	b.Impact = impact
	return b
}

// followUpIDs lists the blockers the queued follow-up tasks came from, by their "fix <id>" summary.
func (r *mergeRig) followUpIDs() []string {
	r.t.Helper()
	var ids []string
	for _, task := range r.queuedFollowUps() {
		ids = append(ids, strings.TrimPrefix(task.Title, store.FollowUpTitle+"fix "))
	}
	return ids
}

// droppedLine reports whether a log line msg counts n blockers.
func (r *mergeRig) droppedLine(msg string, n int) bool {
	for _, l := range strings.Split(r.logs.String(), "\n") {
		if strings.Contains(l, msg) && strings.Contains(l, fmt.Sprintf("count=%d ", n)) {
			return true
		}
	}
	return false
}

// see SCENARIOS OC-28
func TestBlockerFollowUp(t *testing.T) {
	parallel(t)
	t.Run("OC-28_only_a_follow_up_with_an_impact_becomes_a_queued_task", func(t *testing.T) {
		round := []model.Blocker{openBlocker("B1", model.BlockerMustFix), openBlocker("N1", model.BlockerFollowUp)}
		var want []string
		for _, impact := range model.AllBlockerImpacts {
			round = append(round, withImpact(openBlocker(string(impact), model.BlockerFollowUp), impact))
			want = append(want, string(impact))
		}
		r, _ := blockerRig(t, round)
		r.start()
		run := r.startPR("a1", "")
		r.blockerRound(run, 1)
		if diff := cmp.Diff(want, r.followUpIDs()); diff != "" {
			t.Errorf("queued follow-ups (-want +got):\n%s", diff)
		}
		if !r.droppedLine(FollowUpNoImpactLog, 1) {
			t.Errorf("logs lack one dropped follow-up:\n%s", r.logs)
		}
		if got := len(r.ledgerOf(42)); got != len(round) {
			t.Errorf("ledger entries = %d, want all %d kept", got, len(round))
		}
	})
	t.Run("OC-25_a_demoted_late_finding_queues_a_task_only_with_an_impact", func(t *testing.T) {
		b1 := openBlocker("B1", model.BlockerMustFix)
		round := []model.Blocker{b1, openBlocker("N1", model.BlockerMustFix)}
		var want []string
		for _, impact := range model.AllBlockerImpacts {
			round = append(round, withImpact(openBlocker(string(impact), model.BlockerMustFix), impact))
			want = append(want, string(impact))
		}
		r, _ := blockerRig(t, []model.Blocker{b1}, round)
		r.start()
		run := r.startPR("a1", "")
		r.blockerRound(run, 1)
		r.blockerRound(run, 2)
		if diff := cmp.Diff(want, r.followUpIDs()); diff != "" {
			t.Errorf("queued follow-ups (-want +got):\n%s", diff)
		}
		if !r.droppedLine(FollowUpNoImpactLog, 1) {
			t.Errorf("logs lack one dropped follow-up:\n%s", r.logs)
		}
	})
	t.Run("OC-28_two_follow_ups_with_one_summary_queue_one_task", func(t *testing.T) {
		first := withImpact(openBlocker("F1", model.BlockerFollowUp), model.ImpactDataLoss)
		second := first
		second.ID = "F2"
		r, _ := blockerRig(t, []model.Blocker{openBlocker("B1", model.BlockerMustFix), first, second})
		r.start()
		run := r.startPR("a1", "")
		r.blockerRound(run, 1)
		if diff := cmp.Diff([]string{"F1"}, r.followUpIDs()); diff != "" {
			t.Errorf("queued follow-ups (-want +got):\n%s", diff)
		}
		if !r.droppedLine(FollowUpDuplicateLog, 1) {
			t.Errorf("logs lack the duplicate:\n%s", r.logs)
		}
	})
}

// see SCENARIOS OC-29
func TestBlockerOwnerDecision(t *testing.T) {
	parallel(t)
	t.Run("OC-29_an_owner_decision_parks_the_PR_with_one_question_with_options_and_keeps_the_run", func(t *testing.T) {
		r, _ := blockerRig(t, []model.Blocker{openBlocker("B1", model.BlockerOwnerDecision)})
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskPaused))
		qs, err := r.st.TaskQuestions(t.Context(), "a1")
		if err != nil {
			t.Fatal(err)
		}
		var open []model.OwnerQuestion
		for _, q := range qs {
			if q.Kind == model.QuestionBlocker && q.AnsweredAt.IsZero() {
				open = append(open, q)
			}
		}
		if len(open) != 1 || len(open[0].Options) < model.MinOptions || !strings.Contains(open[0].Question, "B1") {
			t.Fatalf("open blocker questions = %+v, want one naming B1 with options", open)
		}
		if got := model.ClassOf(r.task("a1").State, false, false); got != model.ClassParked {
			t.Errorf("task class = %v, want parked", got)
		}
		if diff := cmp.Diff(model.RunReported, r.run(run.ID).State); diff != "" {
			t.Errorf("run state (-want +got):\n%s", diff)
		}
	})
}

// see SCENARIOS OC-27
func TestBlockerRoundCap(t *testing.T) {
	parallel(t)
	t.Run("OC-27_the_sixth_review_round_with_a_blocker_open_hands_the_task_to_the_owner", func(t *testing.T) {
		stored := []model.Blocker{openBlocker("B1", model.BlockerMustFix), openBlocker("B2", model.BlockerMustFix),
			openBlocker("B3", model.BlockerMustFix)}
		r, _ := blockerRig(t, []model.Blocker{doneBlocker("B1"), openBlocker("B2", model.BlockerMustFix),
			openBlocker("B3", model.BlockerMustFix)})
		r.start()
		run := r.startPR("a1", "")
		prior := ledger.Outcome{Ledger: stored, Progress: model.BlockerProgress{Rounds: ledger.MaxRounds - 1}}
		parent := r.task("a1")
		err := r.st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.SaveBlockers(ctx, parent, 42, prior.Ledger, prior.FollowUps, prior.Progress)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if d := r.lastDetail("a1"); !strings.Contains(d, CapDetail) {
			t.Errorf("task detail = %q, want the round cap", d)
		}
		if got := r.progress(projAlpha, 42); got.Stalled != 0 || got.Rounds != ledger.MaxRounds {
			t.Errorf("progress = %+v, want %d rounds and none stalled", got, ledger.MaxRounds)
		}
	})
}

// see SCENARIOS OC-26
func TestBlockerLedgerUnreadable(t *testing.T) {
	parallel(t)
	t.Run("OC-26_an_unreadable_ledger_is_an_error_not_a_verdict", func(t *testing.T) {
		r, _ := blockerRig(t, []model.Blocker{openBlocker("B1", model.BlockerMustFix)})
		r.start()
		run := r.startPR("a1", "")
		r.sql(`DROP TABLE blocker_ledgers`)
		r.report(run, donePR)
		r.until(r.logged(stepFailed))
		if got := r.events("a1", model.EventReviewPosted); len(got) != 0 {
			t.Errorf("review posted events = %q, want none while the ledger is unreadable", got)
		}
	})
}

// see SCENARIOS OC-28
func TestBlockerLedgerWriteFails(t *testing.T) {
	parallel(t)
	t.Run("OC-28_a_ledger_that_cannot_be_saved_records_no_review_result", func(t *testing.T) {
		r, _ := blockerRig(t, []model.Blocker{openBlocker("B1", model.BlockerFollowUp)})
		r.fault("blocker_ledgers", "INSERT")
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.logged(stepFailed))
		if got := r.events("a1", model.EventReviewResult); len(got) != 0 {
			t.Errorf("review results = %q, want none: the round is one transaction", got)
		}
		if got := r.events("a1", model.EventReviewPosted); len(got) != 0 {
			t.Errorf("review posted = %q, want none: the round is one transaction", got)
		}
	})
}

// see SCENARIOS OC-47
func TestReviewChecklistNudge(t *testing.T) {
	parallel(t)
	t.Run("OC-47_the_fix_nudge_lists_every_open_blocker_of_every_round_as_one_checklist", func(t *testing.T) {
		late := openBlocker("B3", model.BlockerMustFix)
		late.InFixDiff = true
		r, _ := blockerRig(t,
			[]model.Blocker{openBlocker("B1", model.BlockerMustFix), openBlocker("B2", model.BlockerMustFix)},
			[]model.Blocker{openBlocker("B1", model.BlockerMustFix), doneBlocker("B2"), late,
				openBlocker("F1", model.BlockerFollowUp)})
		r.start()
		run := r.startPR("a1", "")
		first := r.blockerRoundText(run, 1)
		for _, id := range []string{"B1", "B2"} {
			if !strings.Contains(first, "- [ ] "+id) {
				t.Errorf("OC-47: round 1 nudge lacks the checklist item %s: %q", id, first)
			}
		}
		r.f.answer(noReviewPR("h2"))
		second := r.blockerRoundText(run, 2)
		for _, id := range []string{"B1", "B3"} {
			if !strings.Contains(second, "- [ ] "+id) {
				t.Errorf("OC-47: round 2 nudge lacks the open blocker %s: %q", id, second)
			}
		}
		if strings.Contains(second, "- [ ] F1") {
			t.Errorf("OC-47: round 2 nudge lists the follow-up F1: %q", second)
		}
		if strings.Contains(second, "B2") {
			t.Errorf("OC-47: round 2 nudge lists the closed blocker B2: %q", second)
		}
	})
}
