package sched

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// The test-first facts a review saw and a recheck finds.
var (
	factBroken = []model.Fact{{Name: model.FactTestFirst, Pass: false, Reason: "source first changes in 1111"}}
	factOK     = []model.Fact{{Name: model.FactTestFirst, Pass: true, Reason: "tests first change in 1111"}}
)

// freshRig is a review rig on head h1 whose reviews are Not ready and post a red fanin/review on h1, and from review
// readyFrom (1-based, zero never) Ready with a green h1. Each review returns blockers[i] and the facts seen.
func freshRig(t *testing.T, readyFrom int, seen []model.Fact, blockers ...[]model.Blocker) (*mergeRig, *fakeReviewer) {
	t.Helper()
	posts := make([]forge.PR, 0, 4)
	for i := 1; i <= 4; i++ {
		if readyFrom > 0 && i >= readyFrom {
			posts = append(posts, greenAt("h1"))
			continue
		}
		posts = append(posts, headed(reviewRedPR(), "h1"))
	}
	r, rv := reviewRig(t, mergeConfig(), noReviewPR("h1"), posts...)
	rv.verdict, rv.readyFrom, rv.blockers = model.ReviewNotReady, readyFrom, blockers
	rv.facts = seen
	return r, rv
}

// pauseOnReview spends run's review nudges, reports its PR and waits until the task pauses on the review of this head
// (OC-31).
func (r *mergeRig) pauseOnReview(run model.Run) {
	r.t.Helper()
	b := r.run(run.ID).Budget
	b.ReviewNudges = ReviewNudges
	r.tx(func(ctx context.Context, tx *store.Tx) error {
		return tx.SetRunCounts(ctx, run.ID, b)
	})
	r.report(run, donePR)
	r.until(r.taskIn(run.TaskID, model.TaskPaused))
}

// pollArmed reports whether a gate poll of task id is armed.
func (r *mergeRig) pollArmed(id model.TaskID) bool {
	_, ok := r.timers(id)[gate.TimerPoll]
	return ok
}

// requested is the head and reason of each review_requested event of task id.
func (r *mergeRig) requested(id model.TaskID) []string {
	r.t.Helper()
	evs, err := r.st.Events(r.t.Context(), id)
	if err != nil {
		r.t.Fatal(err)
	}
	var out []string
	for _, ev := range evs {
		if ev.Type == model.EventReviewRequested {
			out = append(out, ev.Attrs[model.AttrHead]+" "+ev.Attrs[model.AttrReason])
		}
	}
	return out
}

// see SCENARIOS OC-63
func TestFreshReviewOnFactFlip(t *testing.T) {
	parallel(t)
	t.Run("OC-63_a_failed_fact_that_passes_on_the_same_head_reviews_again_without_a_nudge", func(t *testing.T) {
		r, rv := freshRig(t, 2, factBroken, []model.Blocker{openBlocker("B1", model.BlockerMustFix)})
		rv.setFactsNow("h1", factOK)
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if got := rv.reviewed(); !slices.Equal(got, []string{"h1", "h1"}) {
			t.Errorf("OC-63: reviewed heads = %q, want h1 twice: the flipped fact asks a fresh review", got)
		}
		if got := r.requested("a1"); !slices.Equal(got, []string{"h1 " + model.ReviewRequestFact}) {
			t.Errorf("OC-63: review_requested events = %q, want one on h1 for the fact", got)
		}
		if got := len(r.rt.sent(run.Worker.Agent)); got != 0 {
			t.Errorf("OC-63: nudges sent = %d, want none: the review rested on a fact that now passes", got)
		}
	})

	t.Run("OC-63_a_fact_that_still_fails_nudges_with_the_one_review", func(t *testing.T) {
		r, rv := freshRig(t, 0, factBroken, []model.Blocker{openBlocker("B1", model.BlockerMustFix)})
		rv.setFactsNow("h1", factBroken)
		r.start()
		run := r.startPR("a1", "")
		r.redRound(run, 1)
		if got := len(rv.reviewed()); got != 1 {
			t.Errorf("OC-63: reviews = %d, want 1: the fact still fails", got)
		}
		if got := rv.factReads(); got != 1 {
			t.Errorf("OC-63: fact reads = %d, want one recheck before the nudge", got)
		}
		if got := r.requested("a1"); len(got) != 0 {
			t.Errorf("OC-63: review_requested events = %q, want none", got)
		}
	})

	t.Run("OC-63_the_facts_of_one_review_are_rechecked_once", func(t *testing.T) {
		r, rv := freshRig(t, 0, factBroken, []model.Blocker{openBlocker("B1", model.BlockerMustFix)})
		rv.setFactsNow("h1", factBroken)
		r.start()
		run := r.startPR("a1", "")
		r.redRound(run, 1)
		rv.setFactsNow("h1", factOK)
		r.onLoop(func(ctx context.Context) {
			handled, err := r.s.freshReviewTurn(ctx, r.alpha(), run, prNumber, "h1", PausedDetail)
			if err != nil || handled {
				t.Errorf("OC-63: freshReviewTurn = %v, %v, want the nudge to go on", handled, err)
			}
		})
		if got := rv.factReads(); got != 1 {
			t.Errorf("OC-63: fact reads = %d, want the one recheck of this review", got)
		}
	})

	t.Run("OC-63_an_unreadable_fact_is_no_verdict_and_nudges", func(t *testing.T) {
		r, rv := freshRig(t, 0, factBroken, []model.Blocker{openBlocker("B1", model.BlockerMustFix)})
		rv.setFactsErr(errReview)
		r.start()
		run := r.startPR("a1", "")
		r.redRound(run, 1)
		if got := len(rv.reviewed()); got != 1 {
			t.Errorf("OC-63: reviews = %d, want 1: an unreadable fact keeps the review", got)
		}
	})

	t.Run("OC-63_a_review_without_recorded_facts_rechecks_the_fact_its_blocker_names", func(t *testing.T) {
		order := openBlocker("B1", model.BlockerMustFix)
		order.Summary = "the test-first order is broken"
		r, rv := freshRig(t, 2, nil, []model.Blocker{order})
		rv.setFactsNow("h1", factOK)
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if got := r.requested("a1"); !slices.Equal(got, []string{"h1 " + model.ReviewRequestFact}) {
			t.Errorf("OC-63: review_requested events = %q, want one on h1 for the fact", got)
		}
	})

	t.Run("OC-63_a_review_that_saw_only_passing_facts_reads_no_fact", func(t *testing.T) {
		r, rv := freshRig(t, 0, factOK, []model.Blocker{openBlocker("B1", model.BlockerMustFix)})
		r.start()
		run := r.startPR("a1", "")
		r.redRound(run, 1)
		if got := rv.factReads(); got != 0 {
			t.Errorf("OC-63: fact reads = %d, want none: no fact failed", got)
		}
	})

	t.Run("OC-63_the_facts_of_one_review_are_rechecked_once", func(t *testing.T) {
		r, rv := freshRig(t, 0, factBroken, []model.Blocker{openBlocker("B1", model.BlockerMustFix)})
		rv.setFactsNow("h1", factBroken)
		r.start()
		run := r.startPR("a1", "")
		r.redRound(run, 1)
		rv.setFactsNow("h1", factOK)
		r.onLoop(func(ctx context.Context) {
			handled, err := r.s.freshReviewTurn(ctx, r.alpha(), run, prNumber, "h1", PausedDetail)
			if err != nil || handled {
				t.Errorf("OC-63: freshReviewTurn = %v, %v, want the nudge to go on", handled, err)
			}
		})
		if got := rv.factReads(); got != 1 {
			t.Errorf("OC-63: fact reads = %d, want the one recheck of this review", got)
		}
	})
}

// see SCENARIOS OC-67
func TestFreshReviewStillNotReady(t *testing.T) {
	parallel(t)
	t.Run("OC-67_a_fresh_review_that_is_still_not_ready_pauses_once_with_its_findings", func(t *testing.T) {
		r, rv := freshRig(t, 0, factBroken, []model.Blocker{openBlocker("B1", model.BlockerMustFix)},
			[]model.Blocker{openBlocker("N1", model.BlockerMustFix)})
		rv.setFactsNow("h1", factOK)
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskPaused))
		if got := r.lastDetail("a1"); !strings.Contains(got, "N1") || !strings.Contains(got, FreshNotReadyDetail) {
			t.Errorf("OC-67: pause detail = %q, want %q and the new blocker N1", got, FreshNotReadyDetail)
		}
		r.advance(ReviewRepoll)
		if got := len(rv.reviewed()); got != 2 {
			t.Errorf("OC-67: reviews = %d, want 2: one fresh review, no loop", got)
		}
		if got := len(r.rt.sent(run.Worker.Agent)); got != 0 {
			t.Errorf("OC-67: nudges sent = %d, want none", got)
		}
		if got := r.requested("a1"); len(got) != 1 {
			t.Errorf("OC-67: review_requested events = %q, want one", got)
		}
	})
}

// see SCENARIOS OC-64
func TestFreshReviewOnResume(t *testing.T) {
	parallel(t)
	t.Run("OC-64_a_resume_on_an_unchanged_head_reviews_it_again_before_a_worker_starts", func(t *testing.T) {
		r, rv := freshRig(t, 0, nil)
		r.start()
		run := r.startPR("a1", "")
		r.pauseOnReview(run)
		rv.setReadyFrom(2)
		rv.setPosts(greenAt("h1"))
		r.resumeTask("a1")
		next := RunID("a1", 2)
		r.until(r.runIn(next, model.RunWorking))
		if got := r.requested("a1"); !slices.Equal(got, []string{"h1 " + model.ReviewRequestResume}) {
			t.Errorf("OC-64: review_requested events = %q, want one on h1 for the resume", got)
		}
		if got := rv.reviewed(); !slices.Equal(got, []string{"h1", "h1"}) {
			t.Errorf("OC-64: reviewed heads = %q, want h1 twice before the worker starts", got)
		}
		if got := r.startSpec(AgentName("a1", 2)).Prompt; !strings.Contains(got, fmt.Sprintf(FreshReadyNote, prNumber, "h1")) {
			t.Errorf("OC-64: worker prompt lacks the ready note:\n%s", got)
		}
		r.report(r.run(next), donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if got := len(r.rt.sent(run.Worker.Agent)); got != 0 {
			t.Errorf("OC-64: nudges sent = %d, want none: the task paused with its review nudges spent", got)
		}
	})

	t.Run("OC-64_a_fresh_review_after_a_resume_that_is_still_not_ready_pauses_once", func(t *testing.T) {
		r, rv := freshRig(t, 0, nil)
		r.start()
		run := r.startPR("a1", "")
		r.pauseOnReview(run)
		r.resumeTask("a1")
		r.until(func() bool { return len(rv.reviewed()) == 2 })
		r.until(r.taskIn("a1", model.TaskPaused))
		r.advance(ReviewRepoll)
		if got := len(rv.reviewed()); got != 2 {
			t.Errorf("OC-64: reviews = %d, want 2: no loop", got)
		}
		if got := len(r.runs("a1")); got != 1 {
			t.Errorf("OC-64: runs = %d, want 1: no done_pr loop of a new worker", got)
		}
	})

	t.Run("OC-64_a_fresh_review_that_fails_starts_the_worker_as_before", func(t *testing.T) {
		r, rv := freshRig(t, 0, nil)
		r.start()
		run := r.startPR("a1", "")
		r.pauseOnReview(run)
		rv.setErrs(nil, errReview)
		r.resumeTask("a1")
		r.until(r.runIn(RunID("a1", 2), model.RunWorking))
		if got := len(rv.reviewed()); got != 2 {
			t.Errorf("OC-64: reviews = %d, want the failed fresh one before the worker", got)
		}
		if got := r.startSpec(AgentName("a1", 2)).Prompt; strings.Contains(got, "and the review is ready") {
			t.Errorf("OC-64: worker prompt carries the ready note after a failed review:\n%s", got)
		}
	})

	t.Run("OC-64_a_second_resume_on_the_same_head_continues_with_a_worker", func(t *testing.T) {
		r, rv := freshRig(t, 0, nil)
		r.start()
		run := r.startPR("a1", "")
		r.pauseOnReview(run)
		r.resumeTask("a1")
		r.until(func() bool { return len(rv.reviewed()) == 2 })
		r.until(r.taskIn("a1", model.TaskPaused))
		r.resumeTask("a1")
		r.until(r.runIn(RunID("a1", 2), model.RunWorking))
		if got := len(rv.reviewed()); got != 2 {
			t.Errorf("OC-64: reviews = %d, want 2: one fresh review per head", got)
		}
	})
}

// see SCENARIOS OC-65
func TestFreshReviewAfterRestart(t *testing.T) {
	parallel(t)
	t.Run("OC-65_a_paused_task_whose_failed_fact_now_passes_is_reviewed_again_after_a_restart", func(t *testing.T) {
		r, rv := freshRig(t, 0, factBroken, []model.Blocker{openBlocker("B1", model.BlockerMustFix)})
		rv.setFactsNow("h1", factBroken)
		r.start()
		run := r.startPR("a1", "")
		r.pauseOnReview(run)
		r.quiet()
		rv.setReadyFrom(2)
		rv.setPosts(greenAt("h1"))
		rv.setFactsNow("h1", factOK)
		r.restart()
		next := RunID("a1", 2)
		r.until(r.runIn(next, model.RunWorking))
		if got := r.requested("a1"); !slices.Equal(got, []string{"h1 " + model.ReviewRequestRestart}) {
			t.Errorf("OC-65: review_requested events = %q, want one on h1 for the restart", got)
		}
		if got := len(rv.reviewed()); got != 2 {
			t.Errorf("OC-65: reviews = %d, want 2", got)
		}
		r.report(r.run(next), donePR)
		r.until(r.taskIn("a1", model.TaskDone))
	})

	t.Run("OC-65_a_paused_task_whose_fact_still_fails_stays_paused", func(t *testing.T) {
		r, rv := freshRig(t, 0, factBroken, []model.Blocker{openBlocker("B1", model.BlockerMustFix)})
		rv.setFactsNow("h1", factBroken)
		r.start()
		run := r.startPR("a1", "")
		r.pauseOnReview(run)
		r.quiet()
		before := rv.factReads()
		r.restart()
		r.until(func() bool { return rv.factReads() > before })
		r.quiet()
		if !r.taskIn("a1", model.TaskPaused)() {
			t.Errorf("OC-65: task %s, want paused: its fact still fails", r.task("a1").State)
		}
		if got := len(rv.reviewed()); got != 1 {
			t.Errorf("OC-65: reviews = %d, want 1", got)
		}
	})

	t.Run("OC-65_a_moved_head_is_no_recheck_verdict", func(t *testing.T) {
		r, rv := freshRig(t, 0, factBroken, []model.Blocker{openBlocker("B1", model.BlockerMustFix)})
		rv.setFactsNow("h1", factBroken)
		r.start()
		run := r.startPR("a1", "")
		r.pauseOnReview(run)
		r.quiet()
		before := rv.factReads()
		rv.setFactsNow("h9", factOK)
		r.restart()
		r.until(func() bool { return rv.factReads() > before })
		r.quiet()
		if !r.taskIn("a1", model.TaskPaused)() {
			t.Errorf("OC-65: task %s, want paused: the facts are of another head", r.task("a1").State)
		}
	})
}

// see SCENARIOS OC-66
func TestNudgeEvidenceOfCurrentHead(t *testing.T) {
	parallel(t)
	old := model.Blocker{ID: "B1", Class: model.BlockerMustFix, Summary: "no test", Evidence: "old.go:9 on h1",
		Acceptance: "a test", Status: model.BlockerOpen}
	t.Run("OC-66_a_blocker_whose_evidence_is_of_an_older_head_is_listed_without_it", func(t *testing.T) {
		r, _ := blockerRig(t, []model.Blocker{old}, []model.Blocker{openBlocker("B2", model.BlockerMustFix)})
		r.start()
		run := r.startPR("a1", "")
		if got := r.blockerRoundText(run, 1); !strings.Contains(got, old.Evidence) {
			t.Errorf("OC-66: round 1 nudge lacks the evidence of its head %q:\n%s", old.Evidence, got)
		}
		r.f.answer(noReviewPR("h2"))
		got := r.blockerRoundText(run, 2)
		if strings.Contains(got, old.Evidence) {
			t.Errorf("OC-66: round 2 nudge quotes evidence of head h1 on head h2:\n%s", got)
		}
		if !strings.Contains(got, "B1") || !strings.Contains(got, "h2") {
			t.Errorf("OC-66: round 2 nudge = %q, want B1 to recheck on head h2", got)
		}
	})
}

// see SCENARIOS OC-66
func TestBlockerChecklistHead(t *testing.T) {
	b := model.Blocker{ID: "B1", Class: model.BlockerMustFix, Summary: "s", Evidence: "e.go:1", Acceptance: "a",
		Status: model.BlockerOpen}
	for _, tc := range []struct {
		name, at, head string
		quoted         bool
	}{
		{"the_current_head_quotes_it", "h2", "h2", true},
		{"an_older_head_drops_it", "h1", "h2", false},
		{"an_unknown_head_drops_it", "", "h2", false},
	} {
		t.Run("OC-66_"+tc.name, func(t *testing.T) {
			bl := b
			bl.Head = tc.at
			got := blockerChecklist([]model.Blocker{bl}, tc.head)
			if strings.Contains(got, b.Evidence) != tc.quoted {
				t.Errorf("OC-66: checklist = %q, quoted %q = %t, want %t", got, b.Evidence, !tc.quoted, tc.quoted)
			}
		})
	}
}

// Facts answers the facts of the PR's current head set by setFactsNow, or factsErr.
func (r *fakeReviewer) Facts(_ context.Context, _ config.Project, _ int) (string, []model.Fact, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.factCalls++
	return r.nowHead, slices.Clone(r.factsNow), r.factsErr
}

func (r *fakeReviewer) setFactsNow(head string, facts []model.Fact) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nowHead, r.factsNow, r.factsErr = head, facts, nil
}

func (r *fakeReviewer) setFactsErr(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.factsErr = err
}

func (r *fakeReviewer) factReads() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.factCalls
}

func (r *fakeReviewer) setErrs(errs ...error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.errs = errs
}

func (r *fakeReviewer) setReadyFrom(n int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.readyFrom = n
}

// setPosts makes the reviews from the next one on answer posts in turn.
func (r *fakeReviewer) setPosts(posts ...forge.PR) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.posts = append(r.posts[:len(r.heads):len(r.heads)], posts...)
}
