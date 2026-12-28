package sched

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/review"
)

// secondRun is the workflow run of the CI check on h2, thirdRun one a push back to h1 starts.
const (
	secondRun = 8
	thirdRun  = 9
)

// titleBetween is the PR title of the second not-ready review of h1.
const titleBetween = "feat: between"

// runOfH2 is secondRun on h2 as ciEvents shows it.
const runOfH2 = "h2 8"

// endedOn is pr whose CI check of run id ended in state one minute after the epoch, the time of every stop.
func endedOn(pr forge.PR, id int64, state forge.CheckState) forge.PR {
	pr = ciOfRun(pr, state)
	pr.Checks[0].RunID, pr.Checks[0].UpdatedAt = id, epoch.Add(time.Minute)
	return pr
}

// going lets the forge name head as the PR's and id as its only run that has not ended.
func (f *fakeCIRuns) going(head string, id int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.head, f.active = head, []int64{id}
}

// twoStops plays the review rounds that stop ciRunID on h1 and then secondRun on h2; each round resolves one of three
// blockers, so the ledger sees progress.
func twoStops(t *testing.T, set func(*fakeCIRuns)) (*mergeRig, *fakeReviewer, *fakeCIRuns, *livePR, model.Run) {
	t.Helper()
	r, rv, ci, live := stopRig(t, stopConfig(), mustFix(), openBlocker("B2", model.BlockerMustFix),
		openBlocker("B3", model.BlockerMustFix))
	if set != nil {
		set(ci)
	}
	rv.posts = append(rv.posts, endedOn(headed(reviewRedPR(), "h2"), secondRun, forge.CheckPending))
	rv.blockers = append(rv.blockers, []model.Blocker{doneBlocker("B1")})
	r.start()
	run := r.startPR("a1", "")
	r.redRound(run, 1)
	r.cancelledRuns(ci, 1)
	ci.going("h2", secondRun)
	r.f.answer(endedOn(noReviewPR("h2"), secondRun, forge.CheckPending))
	r.unmovedRound(run, 2)
	r.cancelledRuns(ci, 2)
	if diff := cmp.Diff([]string{runOfH1, runOfH2}, r.ciStops()); diff != "" {
		t.Fatalf("ci_cancelled events (-want +got):\n%s", diff)
	}
	return r, rv, ci, live, run
}

// readyOn pushes the PR to head, whose CI check of run id ended in state, and lets the next review find it ready.
func (r *mergeRig) readyOn(rv *fakeReviewer, live *livePR, head string, id int64, state forge.CheckState) {
	r.t.Helper()
	rv.mu.Lock()
	rv.posts = append(rv.posts, endedOn(greenAt(head), id, state))
	rv.readyFrom = len(rv.posts)
	rv.mu.Unlock()
	r.f.answer(endedOn(headed(reviewRedPR(), head), id, state))
	live.set(titleAfter)
}

// see SCENARIOS GH-123, GH-124
func TestTheStopBelongsToTheHead(t *testing.T) {
	parallel(t)
	states := []forge.CheckState{forge.CheckSkipped, forge.CheckSuccess, forge.CheckCancelled, forge.CheckPending}
	for _, tc := range []struct {
		name string
		set  func(*fakeCIRuns)
		// between runs after the second stop and returns the nudges the worker has by then.
		between func(*mergeRig, *fakeReviewer, *fakeCIRuns, *livePR, model.Run) int
		head    string
		run     int64
		// want is the end for each of states.
		want []string
	}{
		{name: "a_push_back_to_the_first_head", head: "h1", run: ciRunID,
			want: []string{endRerun, endRerun, endRerun, endWaiting}},
		{name: "a_restart_before_the_push_back", head: "h1", run: ciRunID,
			between: func(r *mergeRig, _ *fakeReviewer, _ *fakeCIRuns, _ *livePR, _ model.Run) int {
				r.quiet()
				r.restart()
				return 2
			}, want: []string{endRerun, endRerun, endRerun, endWaiting}},
		{name: "the_first_head_is_sent_back_a_second_time", head: "h1", run: ciRunID,
			between: func(r *mergeRig, rv *fakeReviewer, ci *fakeCIRuns, live *livePR, run model.Run) int {
				ci.going("h1", thirdRun)
				red := endedOn(headed(reviewRedPR(), "h1"), ciRunID, forge.CheckSkipped)
				rv.mu.Lock()
				rv.posts, rv.blockers = append(rv.posts, red), append(rv.blockers, []model.Blocker{doneBlocker("B2")})
				rv.desc = review.Fingerprint(forge.PR{Title: titleBetween})
				rv.mu.Unlock()
				r.f.answer(red)
				live.set(titleBetween)
				r.unmovedRound(run, 3)
				r.noBackground()
				return 3
			}, want: []string{endRerun, endRerun, endRerun, endWaiting}},
		{name: "a_cancel_on_the_first_head_that_was_not_accepted", head: "h1", run: ciRunID,
			set:  func(ci *fakeCIRuns) { ci.refused = []int64{ciRunID} },
			want: []string{lostRun, lostRun, "failed: ci cancelled", endWaiting}},
		{name: "control_the_newest_head", head: "h2", run: secondRun,
			want: []string{endRerun, endRerun, endRerun, endWaiting}},
	} {
		for i, state := range states {
			t.Run("GH-124_"+tc.name+"_check_"+string(state), func(t *testing.T) {
				r, rv, ci, live, run := twoStops(t, tc.set)
				nudges := 2
				if tc.between != nil {
					nudges = tc.between(r, rv, ci, live, run)
				}
				if state == forge.CheckPending {
					ci.notEnded = 100
				}
				ci.onRerun = func() {
					pr := rerunOfRun(greenAt(tc.head), forge.CheckPending)
					pr.Checks[0].RunID = tc.run
					r.f.answer(pr)
				}
				r.readyOn(rv, live, tc.head, tc.run, state)
				r.report(r.run(run.ID), donePR)
				r.settle(run, nudges)
				r.noMerge()
				_, _, reruns := ci.calls()
				got, sent := endWaiting, r.rt.sent(run.Worker.Agent)
				switch {
				case len(reruns) > 0:
					got = endRerun
				case len(sent) > nudges:
					got = sent[nudges]
				}
				if !strings.Contains(got, tc.want[i]) {
					t.Fatalf("end = %q, want %q; log:\n%s", got, tc.want[i], r.logs.String())
				}
				if diff := cmp.Diff([]string{runOfH1, runOfH2}, r.ciStops()); diff != "" {
					t.Errorf("ci_cancelled events (-want +got):\n%s", diff)
				}
				if got != endRerun {
					return
				}
				if !cmp.Equal([][]int64{{tc.run}}, reruns) || !slices.Equal(ci.rerunHeads(), []string{tc.head}) {
					t.Errorf("reruns = %v on %v, want run %d of %s once", reruns, ci.rerunHeads(), tc.run, tc.head)
				}
				green := rerunOfRun(greenAt(tc.head), forge.CheckSuccess)
				green.Checks[0].RunID = tc.run
				r.f.answer(green)
				r.advance(gate.WatchInterval)
				r.until(r.taskIn("a1", model.TaskDone))
			})
		}
	}
}

// see SCENARIOS GH-122, GH-124
func TestAHeadIsStoppedOnce(t *testing.T) {
	parallel(t)
	t.Run("GH-122_two_stops_of_one_head_under_way_record_and_cancel_once", func(t *testing.T) {
		r, _, ci, _ := stopRig(t, stopConfig(), mustFix())
		ci.listErr = forge.ErrNetwork
		r.start()
		run := r.startPR("a1", "")
		r.redRound(run, 1)
		r.until(r.logged(CIStopSkipped))
		r.noBackground()
		ci.mu.Lock()
		ci.listErr = nil
		ci.mu.Unlock()
		r.onLoop(func(ctx context.Context) {
			r.s.stopRejectedCI(ctx, r.alpha(), run, prNumber, "h1")
			r.s.stopRejectedCI(ctx, r.alpha(), run, prNumber, "h1")
		})
		if got := r.cancelledRuns(ci, 1); !slices.Equal(got, []int64{ciRunID}) {
			t.Errorf("cancelled runs = %v, want run %d once", got, ciRunID)
		}
		if diff := cmp.Diff([]string{runOfH1}, r.ciStops()); diff != "" {
			t.Errorf("ci_cancelled events (-want +got):\n%s", diff)
		}
	})
}
