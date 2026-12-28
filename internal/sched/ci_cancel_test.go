package sched

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/arbiter"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/review"
)

// ciRunID is the workflow run of the rig's CI check.
const ciRunID = 7

// runOfH1 is ciRunID on h1 as ciEvents shows it.
const runOfH1 = "h1 7"

// arbiterMode lets the arbiter rule on a disputed blocker.
const arbiterMode = "recommend"

// fakeCIRuns is a CIRuns whose runs of head go on until they are cancelled; it records every call.
type fakeCIRuns struct {
	mu sync.Mutex
	// head is the PR's head, active its runs still going.
	head   string
	active []int64
	// listErr fails ActiveRuns, cancelErr CancelRun; rerunErrs and notEnded answer the first RerunCancelled calls.
	listErr, cancelErr error
	rerunErrs          []error
	notEnded           int
	// noneLeft answers RerunCancelled as if every run ended by itself; else each of them ended cancelled.
	noneLeft bool
	// onCancel and onRerun run inside each call, as the forge's own change of the checks would.
	onCancel func(id int64)
	onRerun  func()

	asked     []string
	cancelled []int64
	// refused are the runs whose cancel fails, ended those that had ended before it; attempt is the runs' newest one.
	refused, ended []int64
	attempt        int64
	// called, when set, gets a value as a cancel begins, which then hangs until the scheduler stops.
	called chan struct{}
	tries  int
	reruns [][]int64
	// stops are the stop times RerunCancelled was called with.
	stops []time.Time
	// on are the heads RerunCancelled was called for.
	on []string
}

func (f *fakeCIRuns) ActiveRuns(_ context.Context, _ config.Project, _ int, head string) ([]forge.RunAttempt, error) {
	offLoop("CIRuns.ActiveRuns")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, head)
	if f.listErr != nil || head != f.head {
		return nil, f.listErr
	}
	var runs []forge.RunAttempt
	for _, id := range f.active {
		runs = append(runs, forge.RunAttempt{ID: id, Attempt: 1})
	}
	return runs, nil
}

func (f *fakeCIRuns) CancelRun(ctx context.Context, _ config.Project, id int64) (bool, error) {
	offLoop("CIRuns.CancelRun")
	if f.called != nil {
		f.called <- struct{}{}
		<-ctx.Done()
		return false, ctx.Err()
	}
	if f.onCancel != nil {
		f.onCancel(id)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancelled = append(f.cancelled, id)
	if slices.Contains(f.refused, id) {
		return false, forge.ErrNetwork
	}
	return f.cancelErr == nil && !slices.Contains(f.ended, id), f.cancelErr
}

func (f *fakeCIRuns) RerunCancelled(_ context.Context, _ config.Project, st gate.StoppedCI) (CIRerun, bool, error) {
	offLoop("CIRuns.RerunCancelled")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stops, f.on = append(f.stops, st.At), append(f.on, st.Head)
	f.tries++
	if f.tries <= len(f.rerunErrs) {
		return CIRerun{}, false, f.rerunErrs[f.tries-1]
	}
	if f.tries <= f.notEnded {
		return CIRerun{}, false, nil
	}
	if f.noneLeft {
		return CIRerun{}, true, nil
	}
	var ids, lost []int64
	for _, r := range st.All {
		if r.Attempt == max(f.attempt, 1) && slices.Contains(st.Runs, r) {
			ids = append(ids, r.ID)
		} else {
			lost = append(lost, r.ID)
		}
	}
	if len(lost) > 0 {
		return CIRerun{Lost: lost}, true, nil
	}
	f.reruns = append(f.reruns, ids)
	if f.onRerun != nil {
		f.onRerun()
	}
	return CIRerun{Runs: ids, Ended: stoppedEnd}, true, nil
}

// calls are the heads asked for, the runs cancelled and the reruns so far.
func (f *fakeCIRuns) calls() (asked []string, cancelled []int64, reruns [][]int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.asked), slices.Clone(f.cancelled), slices.Clone(f.reruns)
}

// rerunHeads are the heads RerunCancelled was called for so far.
func (f *fakeCIRuns) rerunHeads() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.on)
}

func (f *fakeCIRuns) rerunTries() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tries
}

// ciOfRun is pr with its CI check in state of run ciRunID; a cancelled one ended one minute after the test's epoch, so
// after a stop at the epoch.
func ciOfRun(pr forge.PR, state forge.CheckState) forge.PR {
	pr.Checks = slices.Clone(pr.Checks)
	pr.Checks[0].State, pr.Checks[0].RunID = state, ciRunID
	if state == forge.CheckCancelled {
		pr.Checks[0].UpdatedAt = epoch.Add(time.Minute)
	}
	return pr
}

// stoppedEnd is when the forge says the stopped attempt of ciRunID ended.
var stoppedEnd = epoch.Add(2 * time.Minute)

// rerunOfRun is ciOfRun whose CI check is of the attempt that started after stoppedEnd.
func rerunOfRun(pr forge.PR, state forge.CheckState) forge.PR {
	pr = ciOfRun(pr, state)
	pr.Checks[0].StartedAt, pr.Checks[0].UpdatedAt = stoppedEnd.Add(time.Minute), stoppedEnd.Add(2*time.Minute)
	return pr
}

// stopConfig is parallelConfig whose gate stops the CI of a sent back head.
func stopConfig() config.Config {
	cfg := parallelConfig(true)
	cfg.Projects[0].Gate.GitHub.CancelRejectedCI = true
	return cfg
}

// stopRig is a parallel review rig on head h1 whose CI run ciRunID is going while its reviews are Not ready with
// blockers; the live PR title lets a test ask for a fresh review of the same head.
func stopRig(t *testing.T, cfg config.Config, blockers ...model.Blocker) (*mergeRig, *fakeReviewer, *fakeCIRuns, *livePR) {
	t.Helper()
	r, rv := reviewRig(t, cfg, ciOfRun(noReviewPR("h1"), forge.CheckPending),
		ciOfRun(headed(reviewRedPR(), "h1"), forge.CheckPending))
	rv.verdict, rv.blockers = model.ReviewNotReady, [][]model.Blocker{blockers}
	rv.desc = review.Fingerprint(forge.PR{Title: titleBefore})
	live := &livePR{title: titleBefore}
	r.prs = live
	ci := &fakeCIRuns{head: "h1", active: []int64{ciRunID}}
	r.runStopper = ci
	return r, rv, ci, live
}

// cancelledRuns waits until nothing is under way and returns the runs cancelled; fewer than n fail the test.
func (r *mergeRig) cancelledRuns(ci *fakeCIRuns, n int) []int64 {
	r.t.Helper()
	r.noBackground()
	_, got, _ := ci.calls()
	if len(got) < n {
		r.t.Fatalf("cancelled runs = %v, want %d; log:\n%s", got, n, r.logs.String())
	}
	return got
}

// ciStops are the head and runs of each ci_cancelled of a1.
func (r *mergeRig) ciStops() []string { return r.ciEvents(model.EventCICancelled) }

func (r *mergeRig) ciEvents(typ model.EventType) []string {
	r.t.Helper()
	var out []string
	for _, ev := range r.eventsOf("a1", typ) {
		out = append(out, ev.Attrs[model.AttrHead]+" "+ev.Attrs[model.AttrRuns])
	}
	return out
}

func mustFix() model.Blocker { return openBlocker("B1", model.BlockerMustFix) }

// see SCENARIOS GH-121
func TestCIOfARejectedHeadIsCancelled(t *testing.T) {
	parallel(t)
	t.Run("GH-121_the_runs_of_the_head_are_cancelled_after_the_nudge_and_the_event_comes_first", func(t *testing.T) {
		r, _, ci, _ := stopRig(t, stopConfig(), mustFix())
		ci.active = []int64{ciRunID, 8}
		var stored, nudged []int
		var agent string
		ci.onCancel = func(int64) {
			evs, err := r.st.TaskEventsOfType(r.ctx(), "a1", model.EventCICancelled)
			if err != nil {
				t.Error(err)
			}
			stored, nudged = append(stored, len(evs)), append(nudged, len(r.rt.sent(agent)))
		}
		r.start()
		run := r.startPR("a1", "")
		agent = run.Worker.Agent
		text := r.redRound(run, 1)
		if got := r.cancelledRuns(ci, 2); !slices.Equal(got, []int64{ciRunID, 8}) {
			t.Errorf("cancelled runs = %v, want both active runs of the head", got)
		}
		if diff := cmp.Diff([]string{"h1 7,8"}, r.ciStops()); diff != "" {
			t.Errorf("ci_cancelled events (-want +got):\n%s", diff)
		}
		if !slices.Equal(stored, []int{1, 1}) || !slices.Equal(nudged, []int{1, 1}) {
			t.Errorf("at each cancel: events %v, nudges %v; want one of each before the call", stored, nudged)
		}
		if !strings.Contains(text, reviewNote) {
			t.Errorf("nudge = %q, want the review", text)
		}
	})

	t.Run("GH-121_a_known_CI_failure_beside_the_review_stays_in_the_nudge_and_its_run_is_cancelled", func(t *testing.T) {
		r, rv, ci, _ := stopRig(t, stopConfig(), mustFix())
		rv.posts = []forge.PR{ciOfRun(headed(reviewRedPR(), "h1"), forge.CheckFailure)}
		r.start()
		run := r.startPR("a1", "")
		text := r.redRound(run, 1)
		if !strings.Contains(text, "failed: ci") || !strings.Contains(text, reviewNote) {
			t.Errorf("nudge = %q, want the CI failure and the review", text)
		}
		if got := r.cancelledRuns(ci, 1); !slices.Equal(got, []int64{ciRunID}) {
			t.Errorf("cancelled runs = %v, want the run of the failed check", got)
		}
	})

	t.Run("GH-121_a_cancel_that_fails_is_logged_with_the_run_and_the_worker_goes_on", func(t *testing.T) {
		r, _, ci, _ := stopRig(t, stopConfig(), mustFix())
		ci.cancelErr = forge.ErrNetwork
		r.start()
		run := r.startPR("a1", "")
		r.redRound(run, 1)
		r.cancelledRuns(ci, 1)
		if log := r.logs.String(); !strings.Contains(log, CICancelFailed) || !strings.Contains(log, "ci_run=7") {
			t.Errorf("log lacks %q with ci_run=7", CICancelFailed)
		}
		if got := r.task("a1").State; got != model.TaskRunning {
			t.Errorf("task state = %s, want %s", got, model.TaskRunning)
		}
		r.f.answer(ciOfRun(greenAt("h2"), forge.CheckSuccess))
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
	})

	t.Run("GH-121_a_run_list_the_forge_fails_is_logged_and_nothing_is_recorded", func(t *testing.T) {
		r, _, ci, _ := stopRig(t, stopConfig(), mustFix())
		ci.listErr = forge.ErrNetwork
		r.start()
		run := r.startPR("a1", "")
		r.redRound(run, 1)
		r.until(r.logged(CIStopSkipped))
		if got := r.ciStops(); len(got) != 0 {
			t.Errorf("ci_cancelled events = %v, want none", got)
		}
		if got := r.task("a1").State; got != model.TaskRunning {
			t.Errorf("task state = %s, want %s", got, model.TaskRunning)
		}
	})
}

// see SCENARIOS GH-122
func TestCIOfAHeadThatNeedsNoCommitRunsOn(t *testing.T) {
	parallel(t)
	off := stopConfig()
	off.Projects[0].Gate.GitHub.CancelRejectedCI = false
	followUp := openBlocker("F1", model.BlockerFollowUp)
	desc := openBlocker("D1", model.BlockerDescription)
	for _, tc := range []struct {
		name     string
		cfg      config.Config
		blockers []model.Blocker
	}{
		{"GH-122_only_description_blockers", stopConfig(), []model.Blocker{desc}},
		{"GH-122_a_follow_up_beside_a_description_blocker", stopConfig(), []model.Blocker{desc, followUp}},
		{"GH-122_the_setting_is_off", off, []model.Blocker{mustFix()}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _, ci, _ := stopRig(t, tc.cfg, tc.blockers...)
			r.start()
			run := r.startPR("a1", "")
			if text := r.redRound(run, 1); !strings.Contains(text, reviewNote) {
				t.Errorf("nudge = %q, want the review", text)
			}
			r.noBackground()
			if asked, cancelled, _ := ci.calls(); len(asked)+len(cancelled) != 0 {
				t.Errorf("forge asked for %v, cancelled %v; want no call", asked, cancelled)
			}
		})
	}

	t.Run("GH-122_the_head_moved_before_the_cancel", func(t *testing.T) {
		r, _, ci, _ := stopRig(t, stopConfig(), mustFix())
		ci.head = "h2"
		r.start()
		run := r.startPR("a1", "")
		r.redRound(run, 1)
		r.untilOff(func() bool { asked, _, _ := ci.calls(); return len(asked) == 1 })
		r.noBackground()
		if asked, cancelled, _ := ci.calls(); !slices.Equal(asked, []string{"h1"}) || len(cancelled) != 0 {
			t.Errorf("asked for %v, cancelled %v; want the reviewed head and no cancel", asked, cancelled)
		}
		if got := r.ciStops(); len(got) != 0 {
			t.Errorf("ci_cancelled events = %v, want none", got)
		}
	})

	t.Run("GH-122_the_worker_reported_again_before_the_cancel", func(t *testing.T) {
		r, _, ci, _ := stopRig(t, stopConfig(), mustFix())
		r.start()
		run := r.startPR("a1", "")
		r.redRound(run, 1)
		r.cancelledRuns(ci, 1)
		r.f.answer(ciOfRun(noReviewPR("h2"), forge.CheckPending))
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskGating))
		r.onLoop(func(ctx context.Context) {
			if err := r.s.cancelRuns(ctx, r.alpha(), run, "h2", []forge.RunAttempt{{ID: 9, Attempt: 1}}); err != nil {
				t.Errorf("cancelRuns = %v", err)
			}
		})
		r.quiet()
		if diff := cmp.Diff([]string{runOfH1}, r.ciStops()); diff != "" {
			t.Errorf("ci_cancelled events (-want +got):\n%s", diff)
		}
	})

	t.Run("GH-122_an_accepted_review", func(t *testing.T) {
		r, rv, ci, _ := stopRig(t, stopConfig(), openBlocker("B1", model.BlockerOwnerDecision))
		r.withOwner()
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskPaused))
		answer(t, r.questions.(*owner.Service), "a1", r.openQuestion("a1"), "2")
		r.until(r.taskIn("a1", model.TaskDone))
		if got := rv.accepted(); !slices.Equal(got, []string{"h1"}) {
			t.Errorf("accepted heads = %v, want h1", got)
		}
		if asked, cancelled, _ := ci.calls(); len(asked)+len(cancelled) != 0 {
			t.Errorf("forge asked for %v, cancelled %v; want no call", asked, cancelled)
		}
	})

	t.Run("GH-122_a_ruling_arbiter", func(t *testing.T) {
		cfg := stopConfig()
		cfg.Projects[0].Arbiter = arbiterMode
		r, rv, ci, _ := stopRig(t, cfg, mustFix())
		rv.posts = append(rv.posts, ciOfRun(headed(reviewRedPR(), "h2"), forge.CheckPending))
		rv.blockers = append(rv.blockers, []model.Blocker{mustFix()})
		ar := &fakeArbiter{rulings: []arbiter.Result{ruled(false, confirm("B1"))}, wait: make(chan struct{})}
		r.arbiter = ar
		r.start()
		run := r.startPR("a1", "")
		r.redRound(run, 1)
		r.cancelledRuns(ci, 1)
		ci.mu.Lock()
		ci.head = "h2"
		ci.mu.Unlock()
		r.f.answer(ciOfRun(noReviewPR("h2"), forge.CheckPending))
		r.report(run, model.Result{Kind: model.ResultDonePR, PR: prNumber, Text: disputeB1})
		r.onLoopUntil(func() bool { return r.s.arbiterRules("a1") })
		r.onLoop(func(ctx context.Context) { r.s.stopRejectedCI(ctx, r.alpha(), run, prNumber, "h2") })
		if asked, _, _ := ci.calls(); !slices.Equal(asked, []string{"h1"}) {
			t.Errorf("heads asked for while the arbiter rules = %v, want only the earlier h1", asked)
		}
		if got := len(r.rt.sent(run.Worker.Agent)); got != 1 {
			t.Errorf("nudges while the arbiter rules = %d, want the one of h1", got)
		}
		close(ar.wait)
		r.nudgedWith(run, 2)
		if got := r.cancelledRuns(ci, 2); !slices.Equal(got, []int64{ciRunID, ciRunID}) {
			t.Errorf("cancelled runs = %v, want h2 cancelled once the ruling sent the worker back", got)
		}
	})
}

// stoppedRound plays the review round that stops the CI of h1; the forge then shows the CI check as cancelled.
func stoppedRound(t *testing.T) (*mergeRig, *fakeReviewer, *fakeCIRuns, *livePR, model.Run) {
	t.Helper()
	r, rv, ci, live := stopRig(t, stopConfig(), mustFix())
	r.start()
	run := r.startPR("a1", "")
	r.redRound(run, 1)
	r.cancelledRuns(ci, 1)
	r.f.answer(ciOfRun(headed(reviewRedPR(), "h1"), forge.CheckCancelled))
	return r, rv, ci, live, run
}

// readyAgain lets the fresh review of the unchanged h1 be ready while its CI check still reads cancelled.
func readyAgain(rv *fakeReviewer, live *livePR) {
	rv.mu.Lock()
	rv.readyFrom = 2
	rv.posts = append(rv.posts, ciOfRun(greenAt("h1"), forge.CheckCancelled))
	rv.mu.Unlock()
	live.set(titleAfter)
}

// see SCENARIOS GH-123
func TestStoppedCIRunsAgain(t *testing.T) {
	parallel(t)
	t.Run("GH-123_a_fresh_ready_review_of_the_head_reruns_the_runs_once_and_waits_for_them", func(t *testing.T) {
		r, rv, ci, live, run := stoppedRound(t)
		ci.onRerun = func() { r.f.answer(rerunOfRun(greenAt("h1"), forge.CheckPending)) }
		readyAgain(rv, live)
		r.report(run, donePR)
		r.until(r.hasEvent("a1", model.EventCIRerun))
		r.noBackground()
		r.advance(gate.WatchInterval)
		r.noBackground()
		if got := r.task("a1").State; got != model.TaskGating {
			t.Errorf("task state while the runs go = %s, want %s", got, model.TaskGating)
		}
		r.noMerge()
		r.f.answer(rerunOfRun(greenAt("h1"), forge.CheckSuccess))
		r.advance(gate.WatchInterval)
		r.until(r.taskIn("a1", model.TaskDone))
		if _, _, reruns := ci.calls(); !cmp.Equal([][]int64{{ciRunID}}, reruns) {
			t.Errorf("reruns = %v, want the recorded run once", reruns)
		}
		if at := r.eventsOf("a1", model.EventCICancelled)[0].At; len(ci.stops) != 1 || !ci.stops[0].Equal(at) {
			t.Errorf("stop times = %v, want the one of ci_cancelled, %v", ci.stops, at)
		}
		if diff := cmp.Diff([]string{runOfH1}, r.ciEvents(model.EventCIRerun)); diff != "" {
			t.Errorf("ci_rerun events (-want +got):\n%s", diff)
		}
		if got := len(r.rt.sent(run.Worker.Agent)); got != 1 {
			t.Errorf("nudges = %d, want only the review's: the cancelled check is no red", got)
		}
	})

	t.Run("GH-123_a_restart_between_cancel_and_rerun_still_reruns_once", func(t *testing.T) {
		r, rv, ci, live, run := stoppedRound(t)
		ci.onRerun = func() { r.f.answer(rerunOfRun(greenAt("h1"), forge.CheckSuccess)) }
		r.quiet()
		r.restart()
		readyAgain(rv, live)
		r.report(r.run(run.ID), donePR)
		r.until(r.hasEvent("a1", model.EventCIRerun))
		r.noBackground()
		r.advance(gate.WatchInterval)
		r.until(r.taskIn("a1", model.TaskDone))
		if _, _, reruns := ci.calls(); !cmp.Equal([][]int64{{ciRunID}}, reruns) {
			t.Errorf("reruns = %v, want the recorded run once", reruns)
		}
	})

	t.Run("GH-123_a_failed_or_early_rerun_is_tried_again_at_the_next_read", func(t *testing.T) {
		r, rv, ci, live, run := stoppedRound(t)
		ci.rerunErrs, ci.notEnded = []error{forge.ErrNetwork}, 2
		ci.onRerun = func() { r.f.answer(rerunOfRun(greenAt("h1"), forge.CheckSuccess)) }
		readyAgain(rv, live)
		r.report(run, donePR)
		r.until(r.logged(CIRerunFailed))
		r.noBackground()
		r.advance(gate.WatchInterval)
		r.until(r.logged(CIRerunNotEnded))
		if got := r.ciEvents(model.EventCIRerun); len(got) != 0 {
			t.Errorf("ci_rerun events before a rerun = %v, want none", got)
		}
		r.noBackground()
		r.advance(gate.WatchInterval)
		r.until(r.hasEvent("a1", model.EventCIRerun))
		r.noBackground()
		r.advance(gate.WatchInterval)
		r.until(r.taskIn("a1", model.TaskDone))
		if got := ci.rerunTries(); got != 3 {
			t.Errorf("rerun tries = %d, want 3: failed, not ended, started", got)
		}
	})

	t.Run("GH-123_a_skipped_check_of_the_stopped_attempt_does_not_merge", func(t *testing.T) {
		r, rv, ci, live, run := stoppedRound(t)
		ci.onRerun = func() { r.f.answer(ciOfRun(greenAt("h1"), forge.CheckSkipped)) }
		readyAgain(rv, live)
		r.report(run, donePR)
		r.until(r.hasEvent("a1", model.EventCIRerun))
		r.noBackground()
		r.advance(gate.WatchInterval)
		r.noBackground()
		if got := r.task("a1").State; got != model.TaskGating {
			t.Errorf("task state = %s, want %s", got, model.TaskGating)
		}
		r.noMerge()
		r.f.answer(rerunOfRun(greenAt("h1"), forge.CheckSuccess))
		r.advance(gate.WatchInterval)
		r.until(r.taskIn("a1", model.TaskDone))
	})

	t.Run("GH-123_a_failure_of_its_own_is_red_recorded_and_sticks_to_the_head", func(t *testing.T) {
		r, rv, ci, live, run := stoppedRound(t)
		ci.noneLeft = true
		readyAgain(rv, live)
		rv.mu.Lock()
		rv.posts[1] = ciOfRun(greenAt("h1"), forge.CheckFailure)
		rv.posts[1].Checks[0].UpdatedAt = r.clk.Now().Add(time.Minute)
		rv.mu.Unlock()
		r.report(run, donePR)
		r.until(r.hasEvent("a1", model.EventCIRerun))
		r.noBackground()
		r.advance(gate.WatchInterval)
		if text := r.nudgedWith(run, 2); !strings.Contains(text, "failed: ci") {
			t.Errorf("nudge = %q, want the failed check", text)
		}
		red, ok := earlierCIRed(r.eventsOf("a1", model.EventGateVerdict), "h1")
		if !ok || !slices.Equal(red.Red, []string{"ci"}) {
			t.Errorf("recorded CI red of h1 = %+v, %v; want ci", red, ok)
		}
	})

	t.Run("GH-123_a_run_that_ended_on_its_own_is_recorded_without_a_rerun", func(t *testing.T) {
		r, rv, ci, live, run := stoppedRound(t)
		ci.noneLeft = true
		readyAgain(rv, live)
		rv.mu.Lock()
		rv.posts[1] = ciOfRun(greenAt("h1"), forge.CheckSuccess)
		rv.mu.Unlock()
		r.report(run, donePR)
		r.until(r.hasEvent("a1", model.EventCIRerun))
		r.noBackground()
		r.advance(gate.WatchInterval)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{"h1 "}, r.ciEvents(model.EventCIRerun)); diff != "" {
			t.Errorf("ci_rerun events (-want +got):\n%s", diff)
		}
	})
}

// see SCENARIOS GH-124
func TestCICancelledBySomeoneElse(t *testing.T) {
	parallel(t)
	t.Run("GH-124_a_check_somebody_else_cancelled_is_a_CI_red", func(t *testing.T) {
		r, _ := reviewRig(t, stopConfig(), ciOfRun(greenAt("h1"), forge.CheckCancelled))
		ci := &fakeCIRuns{head: "h1"}
		r.runStopper = ci
		r.start()
		run := r.startPR("a1", "")
		if text := r.redRound(run, 1); !strings.Contains(text, "failed: ci cancelled") {
			t.Errorf("nudge = %q, want the cancelled check", text)
		}
		r.noBackground()
		if asked, cancelled, _ := ci.calls(); ci.rerunTries()+len(asked)+len(cancelled) != 0 {
			t.Errorf("CI calls: %d reruns, asked %v, cancelled %v; want none", ci.rerunTries(), asked, cancelled)
		}
	})
}

// timedOutBeforeStop is pr, whose CI check ended cancelled one minute before the stop, beside lint of another run in
// state, ended minute minutes after the stop.
func timedOutBeforeStop(pr forge.PR, state forge.CheckState, minute int) forge.PR {
	const lintRun = 9
	pr = ciOfRun(pr, forge.CheckCancelled)
	pr.Checks[0].StartedAt, pr.Checks[0].UpdatedAt = epoch.Add(-time.Hour), epoch.Add(-time.Minute)
	at := epoch.Add(time.Duration(minute) * time.Minute)
	pr.Checks = append(pr.Checks, forge.Check{Name: verifyLint, State: state, RunID: lintRun, StartedAt: at, UpdatedAt: at})
	return pr
}

// see SCENARIOS GH-91, GH-124
func TestTimeoutBeforeTheStopIsRed(t *testing.T) {
	parallel(t)
	t.Run("GH-124_a_job_that_timed_out_before_the_stop_is_red_recorded_and_never_rerun", func(t *testing.T) {
		r, rv, ci, live := stopRig(t, stopConfig(), mustFix())
		rv.posts, rv.readyFrom = append(rv.posts, timedOutBeforeStop(greenAt("h1"), forge.CheckSuccess, 3)), 2
		r.start()
		run := r.startPR("a1", "")
		r.redRound(run, 1)
		r.cancelledRuns(ci, 1)
		r.f.answer(timedOutBeforeStop(headed(reviewRedPR(), "h1"), forge.CheckSuccess, 3))
		live.set(titleAfter)
		r.report(run, donePR)
		if text := r.nudgedWith(run, 2); !strings.Contains(text, "failed: ci cancelled") {
			t.Errorf("nudge = %q, want the timed out check", text)
		}
		r.noBackground()
		r.noMerge()
		if got := ci.rerunTries(); got != 0 {
			t.Errorf("rerun tries = %d, want none", got)
		}
		red, ok := earlierCIRed(r.eventsOf("a1", model.EventGateVerdict), "h1")
		if !ok || !slices.Contains(red.Red, "ci") {
			t.Errorf("recorded CI red of h1 = %+v, %v; want ci", red, ok)
		}
	})

	t.Run("GH-124_a_body_edit_that_replaces_another_red_never_reruns_the_timed_out_job", func(t *testing.T) {
		r, rv, ci, live := stopRig(t, stopConfig(), mustFix())
		first := timedOutBeforeStop(headed(reviewRedPR(), "h1"), forge.CheckFailure, -30)
		first.Checks[0].State = forge.CheckPending
		edited := func(pr forge.PR) forge.PR {
			pr = timedOutBeforeStop(pr, forge.CheckSuccess, 3)
			pr.Title = titleAfter
			return pr
		}
		rv.posts, rv.readyFrom = []forge.PR{first, edited(greenAt("h1"))}, 2
		ci.onRerun = func() { r.f.answer(rerunOfRun(edited(greenAt("h1")), forge.CheckSuccess)) }
		r.start()
		run := r.startPR("a1", "")
		if text := r.redRound(run, 1); !strings.Contains(text, "lint failure") {
			t.Errorf("nudge = %q, want the red of lint beside the review", text)
		}
		r.cancelledRuns(ci, 1)
		r.f.answer(edited(headed(reviewRedPR(), "h1")))
		live.set(titleAfter)
		r.report(run, donePR)
		for range int(r.alpha().Gate.GitHub.RequiredWait.Std()/gate.WatchInterval) + 2 {
			r.noBackground()
			if len(r.rt.sent(run.Worker.Agent)) > 1 || r.task("a1").State == model.TaskDone {
				break
			}
			r.advance(gate.WatchInterval)
		}
		r.noMerge()
		if got := ci.rerunTries(); got != 0 {
			t.Errorf("rerun tries = %d, want none", got)
		}
		if got := r.rt.sent(run.Worker.Agent); len(got) != 2 || !strings.Contains(got[1], "failed: ci cancelled") {
			t.Errorf("nudges = %q, want a second one with the timed out check", got)
		}
	})
}

// timeoutLater answers a ready review of h1 whose CI check, of run id, ended cancelled 30 minutes after the stop.
func (r *mergeRig) timeoutLater(rv *fakeReviewer, live *livePR, id int64) {
	r.t.Helper()
	late := func(pr forge.PR) forge.PR {
		pr = ciOfRun(pr, forge.CheckCancelled)
		pr.Checks[0].RunID, pr.Checks[0].UpdatedAt = id, epoch.Add(30*time.Minute)
		return pr
	}
	rv.mu.Lock()
	rv.readyFrom, rv.posts = 2, append(rv.posts, late(greenAt("h1")))
	rv.mu.Unlock()
	r.f.answer(late(headed(reviewRedPR(), "h1")))
	live.set(titleAfter)
}

// redOnCI waits for the worker's second nudge and checks that it names the cancelled CI check and nothing merged.
func (r *mergeRig) redOnCI(ci *fakeCIRuns, run model.Run) {
	r.t.Helper()
	if text := r.nudgedWith(run, 2); !strings.Contains(text, "failed: ci cancelled") {
		r.t.Errorf("nudge = %q, want the cancelled check", text)
	}
	r.noBackground()
	r.noMerge()
	if _, _, reruns := ci.calls(); len(reruns) != 0 {
		r.t.Errorf("reruns = %v, want none", reruns)
	}
}

// see SCENARIOS GH-124
func TestOnlyAnAcceptedCancelIsHeld(t *testing.T) {
	parallel(t)
	for _, tc := range []struct {
		name string
		set  func(*fakeCIRuns)
		// late is the run whose job times out after the stop; accepted the runs the ci_cancel_accepted names.
		late     int64
		accepted []string
	}{
		{"GH-124_a_job_that_times_out_after_a_cancel_that_failed_is_red", func(ci *fakeCIRuns) { ci.refused = []int64{ciRunID} },
			ciRunID, nil},
		{"GH-124_a_run_that_had_ended_before_the_cancel_is_not_held", func(ci *fakeCIRuns) { ci.ended = []int64{ciRunID} },
			ciRunID, nil},
		{"GH-124_of_two_runs_the_one_whose_cancel_failed_is_red", func(ci *fakeCIRuns) {
			ci.active, ci.refused = []int64{ciRunID, 8}, []int64{8}
		}, 8, []string{runOfH1}},
		{"GH-124_a_later_attempt_of_the_stopped_run_that_times_out_is_red", func(ci *fakeCIRuns) { ci.attempt = 2 },
			ciRunID, []string{runOfH1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, rv, ci, live := stopRig(t, stopConfig(), mustFix())
			tc.set(ci)
			r.start()
			run := r.startPR("a1", "")
			r.redRound(run, 1)
			r.cancelledRuns(ci, len(ci.active))
			if diff := cmp.Diff(tc.accepted, r.ciEvents(model.EventCICancelAccepted)); diff != "" {
				t.Errorf("ci_cancel_accepted events (-want +got):\n%s", diff)
			}
			r.timeoutLater(rv, live, tc.late)
			r.report(run, donePR)
			if ci.attempt > 1 {
				r.until(r.hasEvent("a1", model.EventCIRerun))
				r.noBackground()
				r.advance(gate.WatchInterval)
			}
			r.redOnCI(ci, run)
		})
	}

	t.Run("GH-124_a_restart_before_the_cancel_was_answered_holds_no_cancelled_check", func(t *testing.T) {
		r, rv, ci, live := stopRig(t, stopConfig(), mustFix())
		ci.called = make(chan struct{}, 1)
		r.start()
		run := r.startPR("a1", "")
		r.redRound(run, 1)
		r.await(ci.called)
		r.restart()
		if stops, accepted := r.ciStops(), r.ciEvents(model.EventCICancelAccepted); len(stops) != 1 || len(accepted) != 0 {
			t.Errorf("ci_cancelled = %v, ci_cancel_accepted = %v; want one stop and no accepted run", stops, accepted)
		}
		r.timeoutLater(rv, live, ciRunID)
		r.report(r.run(run.ID), donePR)
		r.until(func() bool { return len(r.eventsOf("a1", model.EventGateVerdict)) > 1 })
		red, ok := earlierCIRed(r.eventsOf("a1", model.EventGateVerdict), "h1")
		if !ok || !slices.Equal(red.Red, []string{"ci"}) {
			t.Errorf("recorded CI red of h1 = %+v, %v; want ci", red, ok)
		}
		r.noBackground()
		r.noMerge()
		if got := ci.rerunTries(); got != 0 {
			t.Errorf("rerun tries = %d, want none", got)
		}
	})
}

// endedAs answers a ready review of h1 whose CI check, of run id, ended in state one minute after the stop.
func (r *mergeRig) endedAs(rv *fakeReviewer, live *livePR, id int64, state forge.CheckState) {
	r.t.Helper()
	as := func(pr forge.PR) forge.PR {
		pr = ciOfRun(pr, state)
		pr.Checks[0].RunID, pr.Checks[0].UpdatedAt = id, epoch.Add(time.Minute)
		return pr
	}
	rv.mu.Lock()
	rv.readyFrom, rv.posts = 2, append(rv.posts, as(greenAt("h1")))
	rv.mu.Unlock()
	r.f.answer(as(headed(reviewRedPR(), "h1")))
	live.set(titleAfter)
}

// settle lets the gate read until the run has more than nudges nudges, the end of the task or three reads.
func (r *mergeRig) settle(run model.Run, nudges int) {
	r.t.Helper()
	for range 3 {
		r.noBackground()
		if len(r.rt.sent(run.Worker.Agent)) > nudges || r.task("a1").State == model.TaskDone {
			break
		}
		r.advance(gate.WatchInterval)
	}
	r.noBackground()
}

// The answers to a cancel, and the ends of a stopped head.
const (
	accepted, refused, unknown      = "accepted", "not_accepted", "unknown"
	endMerged, endRerun, endWaiting = "merged", "rerun", "waiting"
	lostRun                         = "CI run 7 ended cancelled"
)

// see SCENARIOS GH-123, GH-124
func TestStoppedCIStateTable(t *testing.T) {
	parallel(t)
	const ciCancelled, ciFailure = "failed: ci cancelled", "failed: ci failure"
	states := []forge.CheckState{forge.CheckSuccess, forge.CheckSkipped, forge.CheckCancelled, forge.CheckFailure, forge.CheckPending}
	for _, tc := range []struct {
		answer   string
		byItself bool
		// want is the end for each of states: endMerged, endRerun, endWaiting or the red the worker is nudged with.
		want []string
	}{
		{accepted, false, []string{endRerun, endRerun, endRerun, endRerun, endWaiting}},
		{refused, false, []string{lostRun, lostRun, ciCancelled, ciFailure, endWaiting}},
		{unknown, false, []string{lostRun, lostRun, ciCancelled, ciFailure, endWaiting}},
		{accepted, true, []string{endMerged, endMerged, ciCancelled, ciFailure, endWaiting}},
		{refused, true, []string{endMerged, endMerged, ciCancelled, ciFailure, endWaiting}},
		{unknown, true, []string{endMerged, endMerged, ciCancelled, ciFailure, endWaiting}},
	} {
		end := "ended_cancelled"
		if tc.byItself {
			end = "ended_by_itself"
		}
		for i, state := range states {
			t.Run("GH-124_cancel_"+tc.answer+"_run_"+end+"_check_"+string(state), func(t *testing.T) {
				r, rv, ci, live := stopRig(t, stopConfig(), mustFix())
				switch tc.answer {
				case refused:
					ci.ended = []int64{ciRunID}
				case unknown:
					ci.cancelErr = forge.ErrNetwork
				}
				ci.noneLeft = tc.byItself
				if state == forge.CheckPending {
					ci.notEnded = 100
				}
				ci.onRerun = func() { r.f.answer(rerunOfRun(greenAt("h1"), forge.CheckPending)) }
				r.start()
				run := r.startPR("a1", "")
				r.redRound(run, 1)
				r.cancelledRuns(ci, 1)
				r.endedAs(rv, live, ciRunID, state)
				r.report(run, donePR)
				r.settle(run, 1)
				_, _, reruns := ci.calls()
				got, nudges := endWaiting, r.rt.sent(run.Worker.Agent)
				switch {
				case r.task("a1").State == model.TaskDone:
					got = endMerged
				case len(reruns) > 0:
					got = endRerun
				case len(nudges) > 1:
					got = nudges[1]
				}
				if !strings.Contains(got, tc.want[i]) {
					t.Errorf("end = %q, want %q; log:\n%s", got, tc.want[i], r.logs.String())
				}
				if tc.want[i] != endMerged {
					r.noMerge()
				}
				if tc.want[i] != endRerun && len(reruns) != 0 {
					t.Errorf("reruns = %v, want none", reruns)
				}
			})
		}
	}
}

// see SCENARIOS GH-124
func TestAnUnconfirmedCancelNeverMergesOnSkippedChecks(t *testing.T) {
	parallel(t)
	t.Run("GH-124_the_accept_could_not_be_stored", func(t *testing.T) {
		r, rv, ci, live := stopRig(t, stopConfig(), mustFix())
		r.start()
		run := r.startPR("a1", "")
		r.sql(`CREATE TRIGGER fault_accept BEFORE INSERT ON events WHEN NEW.detail LIKE 'cancel of runs %' ` +
			`BEGIN SELECT RAISE(ABORT, 'injected fault'); END`)
		r.redRound(run, 1)
		r.cancelledRuns(ci, 1)
		r.endedAs(rv, live, ciRunID, forge.CheckSkipped)
		r.report(run, donePR)
		if text := r.nudgedWith2(run); !strings.Contains(text, lostRun) {
			t.Errorf("nudge = %q, want %q", text, lostRun)
		}
		r.noMerge()
	})

	t.Run("GH-124_of_two_runs_one_cancel_lost_its_answer", func(t *testing.T) {
		r, rv, ci, live := stopRig(t, stopConfig(), mustFix())
		ci.active, ci.refused = []int64{ciRunID, 8}, []int64{8}
		r.start()
		run := r.startPR("a1", "")
		r.redRound(run, 1)
		r.cancelledRuns(ci, 2)
		r.endedAs(rv, live, 8, forge.CheckSkipped)
		r.report(run, donePR)
		if text := r.nudgedWith2(run); !strings.Contains(text, "CI run 8 ended cancelled") {
			t.Errorf("nudge = %q, want run 8 named", text)
		}
		r.noMerge()
		if _, _, reruns := ci.calls(); len(reruns) != 0 {
			t.Errorf("reruns = %v, want none on a head that needs a commit", reruns)
		}
	})

	t.Run("GH-124_a_restart_between_the_cancel_and_its_answer", func(t *testing.T) {
		r, rv, ci, live := stopRig(t, stopConfig(), mustFix())
		ci.called = make(chan struct{}, 1)
		r.start()
		run := r.startPR("a1", "")
		r.redRound(run, 1)
		r.await(ci.called)
		r.restart()
		r.endedAs(rv, live, ciRunID, forge.CheckSkipped)
		r.report(r.run(run.ID), donePR)
		r.until(r.hasEvent("a1", model.EventCIRerun))
		r.noBackground()
		r.advance(gate.WatchInterval)
		r.until(func() bool { return len(r.eventsOf("a1", model.EventGateVerdict)) > 1 })
		r.noBackground()
		r.noMerge()
		if log := r.logs.String(); !strings.Contains(log, lostRun) {
			t.Errorf("log lacks %q", lostRun)
		}
	})

	t.Run("GH-124_a_cancel_still_being_answered_is_not_judged", func(t *testing.T) {
		r, _, ci, _ := stopRig(t, stopConfig(), mustFix())
		ci.called = make(chan struct{}, 1)
		r.start()
		run := r.startPR("a1", "")
		r.redRound(run, 1)
		r.await(ci.called)
		r.onLoop(func(ctx context.Context) {
			if err := r.s.rerunStopped(ctx, r.alpha(), run, "h1"); err != nil {
				t.Errorf("rerunStopped = %v", err)
			}
		})
		if got := ci.rerunTries(); got != 0 {
			t.Errorf("rerun tries = %d, want none while the cancel is under way", got)
		}
	})
}

// nudgedWith2 lets the gate settle and returns the run's second nudge, "" for none.
func (r *mergeRig) nudgedWith2(run model.Run) string {
	r.t.Helper()
	r.settle(run, 1)
	if sent := r.rt.sent(run.Worker.Agent); len(sent) > 1 {
		return sent[1]
	}
	return ""
}
