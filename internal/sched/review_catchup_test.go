package sched

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/arbiter"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/hygiene"
	"github.com/polandy/fanin/internal/model"
)

// scriptHygiene answers each Tidy call from reps in turn (the last repeats) and runs onCall(n) with the 1-based
// call number first.
type scriptHygiene struct {
	mu     sync.Mutex
	reps   []hygiene.Report
	err    error
	errAt  int
	calls  int
	onCall func(n int)
}

func (h *scriptHygiene) Tidy(context.Context, config.Project, model.Task, forge.PR) (hygiene.Report, error) {
	h.mu.Lock()
	h.calls++
	n := h.calls
	h.mu.Unlock()
	if h.onCall != nil {
		h.onCall(n)
	}
	if h.errAt == n {
		return hygiene.Report{}, h.err
	}
	return h.reps[min(n, len(h.reps))-1], nil
}

// see SCENARIOS OC-21
func TestFaninReviewCatchUp(t *testing.T) {
	parallel(t)
	// The first Tidy call is the one before the gate; the second is the catch-up before the review.
	t.Run("OC-21_a_head_behind_the_base_is_merged_first_and_only_the_merged_head_is_reviewed", func(t *testing.T) {
		r, rv := reviewRig(t, mergeConfig(), noReviewPR(headFirst), greenAt(headPushed))
		r.hygiene = &scriptHygiene{reps: []hygiene.Report{{}, {Merged: true}, {}},
			onCall: func(n int) {
				if n == 2 {
					r.f.answer(noReviewPR(headPushed))
				}
			}}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{headPushed}, rv.askedFor()); diff != "" {
			t.Errorf("heads asked for (-want +got):\n%s", diff)
		}
	})

	t.Run("OC-21_a_head_that_is_not_behind_is_reviewed_at_once", func(t *testing.T) {
		r, rv := reviewRig(t, mergeConfig(), noReviewPR(headFirst), greenAt(headFirst))
		hy := &scriptHygiene{reps: []hygiene.Report{{}}}
		r.hygiene = hy
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{headFirst}, rv.askedFor()); diff != "" {
			t.Errorf("heads asked for (-want +got):\n%s", diff)
		}
		if hy.calls != 2 {
			t.Errorf("tidy calls = %d, want 2: before the gate and before the review", hy.calls)
		}
	})

	t.Run("OC-21_a_failed_catch_up_asks_the_owner_and_starts_no_review", func(t *testing.T) {
		r, rv := reviewRig(t, mergeConfig(), noReviewPR(headFirst), greenAt(headFirst))
		r.hygiene = &scriptHygiene{reps: []hygiene.Report{{}}, errAt: 2, err: errors.Join(hygiene.ErrPush, errPush)}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if got := r.lastDetail("a1"); !strings.HasPrefix(got, HygieneFailedDetail+"#42: ") ||
			!strings.Contains(got, errPush.Error()) {
			t.Errorf("task detail = %q, want the hygiene failure with the push error", got)
		}
		if got := rv.askedFor(); len(got) != 0 {
			t.Errorf("heads asked for = %v, want no review", got)
		}
	})

	t.Run("OC-21_a_conflicting_base_starts_no_review_and_the_gate_reads_again", func(t *testing.T) {
		r, rv := reviewRig(t, mergeConfig(), noReviewPR(headFirst), greenAt(headFirst))
		r.hygiene = &scriptHygiene{reps: []hygiene.Report{{}, {Conflict: true}}}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(func() bool { return strings.Contains(r.logs.String(), ReviewCatchUpConflict) })
		if got := rv.askedFor(); len(got) != 0 {
			t.Errorf("heads asked for = %v, want no review on a conflicting base", got)
		}
	})
}

// disputeB1 is a worker report line that disputes blocker B1 (OC-34).
const disputeB1 = "B1: disputed: the rule does not apply"

// disputeRig is the arbiter rig of OC-34 with its reviewer and a branch that is never behind: every review is Not
// ready with an open B1; parallel sets gate.review_parallel.
func disputeRig(t *testing.T, ar *fakeArbiter, parallel bool) (*mergeRig, *fakeReviewer) {
	t.Helper()
	cfg := mergeConfig()
	p := &cfg.Projects[0]
	p.Gate.ReviewParallel = parallel
	p.Arbiter = "recommend"
	p.Budgets.MaxRunsPerTask = 4
	p.Budgets.FixRoundsPerRun = 6
	p.ModelRules = config.ModelRules{Upgrade: modelOpus}
	round := []model.Blocker{openBlocker("B1", model.BlockerMustFix)}
	r, rv := blockerRigCfg(t, cfg, round, round, round, round)
	r.arbiter = ar
	r.hygiene = &scriptHygiene{reps: []hygiene.Report{{}}}
	return r, rv
}

// gatedWhileRuling reports h2 with a dispute of B1, so the arbiter rules on h2's review and holds the task's review
// lease, then moves the PR to head, green and without a review, and waits until a gate read of head is done; watch
// hands the move to the head watch as the webhook does.
func (r *mergeRig) gatedWhileRuling(run model.Run, head string, watch bool) {
	r.t.Helper()
	r.blockerRound(run, 1)
	r.f.answer(noReviewPR("h2"))
	r.report(run, model.Result{Kind: model.ResultDonePR, PR: 42, Text: disputeB1})
	r.until(r.logged("sched: arbiter started"))
	r.f.answer(noReviewPR(head))
	if watch {
		r.headSeen(projAlpha, headBranch)
	}
	for range 10 {
		if r.readHead(run.TaskID) == head {
			break
		}
		r.advance(gate.RetryInterval)
	}
	r.onLoopUntil(func() bool {
		return !r.s.inFlight(run.TaskID, model.LeaseGate) && r.s.busy[run.TaskID] == turnIdle
	})
	r.quiet()
	if got := r.readHead(run.TaskID); got != head {
		r.t.Fatalf("gate reading head = %q, want %s", got, head)
	}
}

// readHead is the head of task id's stored gate reading, "" for none.
func (r *mergeRig) readHead(id model.TaskID) string {
	r.t.Helper()
	rec, _, err := r.st.GateRecord(r.t.Context(), id)
	if err != nil {
		r.t.Fatal(err)
	}
	return rec.Reading.Head
}

// see SCENARIOS OC-80
func TestReviewAfterArbiterLease(t *testing.T) {
	parallel(t)
	cases := []struct {
		name            string
		ar              *fakeArbiter
		parallel, watch bool
	}{
		{"OC-80_a_head_gated_while_the_dispute_arbiter_rules_is_reviewed_after_a_ruling_that_keeps_it_gating",
			&fakeArbiter{rulings: []arbiter.Result{ruled(false, confirm("B1"))}}, false, false},
		{"OC-80_a_head_gated_while_the_dispute_arbiter_runs_is_reviewed_after_the_arbiter_failed",
			&fakeArbiter{err: errors.New("arbiter down")}, false, false},
		{"OC-80_with_review_parallel_a_head_watch_move_keeps_the_arbiter_and_the_new_head_is_reviewed_after_the_ruling",
			&fakeArbiter{rulings: []arbiter.Result{ruled(false, confirm("B1"))}}, true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.ar.wait = make(chan struct{})
			r, rv := disputeRig(t, tc.ar, tc.parallel)
			r.start()
			run := r.startPR("a1", "")
			r.gatedWhileRuling(run, "h3", tc.watch)
			if got := rv.reviewed(); slices.Contains(got, "h3") {
				t.Fatalf("reviewed heads = %v, want no review of h3 while the arbiter holds the review lease", got)
			}
			if !r.logged(ReviewLeaseWaits)() {
				t.Errorf("logs lack %q for h3:\n%s", ReviewLeaseWaits, r.logs)
			}
			close(tc.ar.wait)
			r.until(func() bool { return slices.Contains(rv.reviewed(), "h3") })
			if diff := cmp.Diff([]string{"h1", "h2", "h3"}, rv.reviewed()[:3]); diff != "" {
				t.Errorf("reviewed heads (-want +got):\n%s", diff)
			}
		})
	}
}
