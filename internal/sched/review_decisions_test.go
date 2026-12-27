package sched

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
)

const decisionItem = "Two policies or one?"

var errDecisionsRead = errors.New("forge: rate limited")

// fakeDecisions answers a read with the items and error it holds now.
type fakeDecisions struct {
	mu      sync.Mutex
	missing []string
	err     error
	reads   int
	// head is the head the answer names; empty names none.
	head string
}

func (f *fakeDecisions) Missing(context.Context, model.Run, int) (model.DescriptionRead, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	return model.DescriptionRead{Head: f.head, Missing: f.missing}, f.err
}

func (f *fakeDecisions) set(missing ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.missing = missing
}

func (f *fakeDecisions) readCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reads
}

// decisionsRig is a review rig whose scheduler reads dec before it starts a review.
func decisionsRig(t *testing.T, dec *fakeDecisions) (*mergeRig, *fakeReviewer) {
	t.Helper()
	r, rv := reviewRig(t, mergeConfig(), noReviewPR(headFirst), greenAt(headFirst))
	r.decisions = dec
	return r, rv
}

// decisionNudges are the worker_nudged events of nudge-decisions.
func (r *mergeRig) decisionNudges() []model.Event {
	var out []model.Event
	for _, ev := range r.eventsOf("a1", model.EventWorkerNudged) {
		if ev.Detail == string(prompt.NudgeDecisions) {
			out = append(out, ev)
		}
	}
	return out
}

// see SCENARIOS AW-74
func TestReviewWaitsForDecisions(t *testing.T) {
	parallel(t)
	t.Run("AW-74_a_missing_decision_sends_the_worker_back_and_the_review_waits", func(t *testing.T) {
		dec := &fakeDecisions{missing: []string{decisionItem}}
		r, rv := decisionsRig(t, dec)
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		text := r.backAtWork(run, 1)
		if !strings.Contains(text, decisionItem) || !strings.Contains(text, "fanin_push") {
			t.Errorf("nudge = %q, want the item and the fix", text)
		}
		r.quiet()
		if got := rv.reviewed(); len(got) != 0 {
			t.Errorf("reviewed heads = %v, want none: the review waits for the description", got)
		}
		if got := r.decisionNudges(); len(got) != 1 || got[0].Attrs[model.AttrHead] != headFirst {
			t.Errorf("nudges = %+v, want one for head %s", got, headFirst)
		}
		dec.set()
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{headFirst}, rv.reviewed()); diff != "" {
			t.Errorf("reviewed heads (-want +got):\n%s", diff)
		}
	})
	t.Run("AW-74_a_complete_description_starts_the_review_without_a_nudge", func(t *testing.T) {
		dec := &fakeDecisions{}
		r, rv := decisionsRig(t, dec)
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if got := rv.reviewed(); len(got) != 1 || len(r.decisionNudges()) != 0 || dec.readCount() == 0 {
			t.Errorf("reviewed = %v, nudges = %d, reads = %d; want one review, no nudge, a read", got,
				len(r.decisionNudges()), dec.readCount())
		}
	})
	t.Run("AW-74_the_same_head_is_sent_back_once_also_after_a_restart", func(t *testing.T) {
		dec := &fakeDecisions{missing: []string{decisionItem}}
		r, rv := decisionsRig(t, dec)
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.backAtWork(run, 1)
		r.quiet()
		r.restart()
		r.report(r.run(run.ID), donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if got := len(r.decisionNudges()); got != 1 {
			t.Errorf("nudges = %d, want 1: a head is sent back once", got)
		}
		if diff := cmp.Diff([]string{headFirst}, rv.reviewed()); diff != "" {
			t.Errorf("reviewed heads (-want +got):\n%s", diff)
		}
	})
	t.Run("AW-74_a_failing_forge_read_starts_the_review_and_warns", func(t *testing.T) {
		dec := &fakeDecisions{missing: []string{decisionItem}, err: errDecisionsRead}
		r, rv := decisionsRig(t, dec)
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if got := rv.reviewed(); len(got) != 1 || len(r.decisionNudges()) != 0 {
			t.Errorf("reviewed = %v, nudges = %d; want one review and no nudge", got, len(r.decisionNudges()))
		}
		if log := r.logs.String(); !strings.Contains(log, "PR description unread") || !strings.Contains(log, "rate limited") {
			t.Errorf("log lacks the warning with its cause: %q", log)
		}
	})
}

// decisionSite is a gating run of a1 whose review start reads dec and whose reviewer is rv.
func decisionSite(t *testing.T, dec *fakeDecisions, set string) (*siteRig, *fakeReviewer) {
	t.Helper()
	r := newSiteRig(t, model.TaskGating, model.RunReported, model.Result{Kind: model.ResultDonePR, PR: heldPR})
	rv := &fakeReviewer{f: r.f}
	r.s.d.Reviewer, r.s.d.Decisions = rv, dec
	if set != "" {
		r.h.sql(fmt.Sprintf(`UPDATE runs SET %s WHERE id = '%s'`, set, r.run.ID))
	}
	return r, rv
}

// see SCENARIOS AW-74
func TestReviewDecisionsLetTheReviewRun(t *testing.T) {
	parallel(t)
	for _, tc := range []struct{ name, set string }{
		{"a_worker_that_is_gone", ""},
		{"a_spent_nudge_budget", fmt.Sprintf(`pane = 'p1', review_nudges = %d`, ReviewNudges)},
	} {
		t.Run("AW-74_"+tc.name+"_lets_the_review_run_as_today", func(t *testing.T) {
			dec := &fakeDecisions{missing: []string{decisionItem}}
			r, rv := decisionSite(t, dec, tc.set)
			if err := r.s.review(t.Context(), r.p, r.run, heldPR, headFirst); err != nil {
				t.Fatal(err)
			}
			r.step(t)
			<-r.s.done
			if got := rv.reviewed(); len(got) != 1 {
				t.Errorf("reviewed = %v, want one: nothing to send back to", got)
			}
			if evs := r.h.eventsOf(deferredTask, model.EventWorkerNudged); len(evs) != 0 {
				t.Errorf("nudges = %v, want none", evs)
			}
		})
	}
}

// gatedDecisions answers each read only when the test releases it.
type gatedDecisions struct {
	entered chan struct{}
	// releases holds one gate per read, in the order the reads start.
	releases [3]chan struct{}
	calls    atomic.Int32
	// head is the head every read answers for.
	head string
}

func newGatedDecisions() *gatedDecisions {
	return &gatedDecisions{entered: make(chan struct{}, 4),
		releases: [3]chan struct{}{make(chan struct{}, 1), make(chan struct{}, 1), make(chan struct{}, 1)}}
}

// release lets the n-th read (from 0) answer.
func (g *gatedDecisions) release(n int) { g.releases[n] <- struct{}{} }

func (g *gatedDecisions) Missing(context.Context, model.Run, int) (model.DescriptionRead, error) {
	n := g.calls.Add(1) - 1
	g.entered <- struct{}{}
	<-g.releases[n]
	return model.DescriptionRead{Head: g.head, Missing: []string{decisionItem}}, nil
}

const headOther = "h2"

// see SCENARIOS AW-74
func TestReviewDecisionsReadMovedOn(t *testing.T) {
	parallel(t)
	t.Run("AW-74_a_read_that_returns_after_the_task_moved_on_starts_no_review_and_no_nudge", func(t *testing.T) {
		g := newGatedDecisions()
		r, rv := decisionSite(t, nil, "pane = 'p1'")
		r.s.d.Decisions = g
		if err := r.s.review(t.Context(), r.p, r.run, heldPR, headFirst); err != nil {
			t.Fatal(err)
		}
		<-g.entered
		r.h.sql(`UPDATE tasks SET state = 'running' WHERE id = 'a1'`)
		g.release(0)
		r.step(t)
		if got := rv.reviewed(); len(got) != 0 {
			t.Errorf("reviewed = %v, want none: the task left the state the read started in", got)
		}
		if evs := r.h.eventsOf(deferredTask, model.EventWorkerNudged); len(evs) != 0 {
			t.Errorf("nudges = %v, want none", evs)
		}
	})
	t.Run("AW-74_a_new_head_gets_its_own_read_and_the_old_answer_is_dropped", func(t *testing.T) {
		g := newGatedDecisions()
		r, rv := decisionSite(t, nil, "")
		r.s.d.Decisions = g
		for _, head := range []string{headFirst, headOther} {
			if err := r.s.review(t.Context(), r.p, r.run, heldPR, head); err != nil {
				t.Fatal(err)
			}
			<-g.entered
		}
		g.release(0)
		r.step(t)
		if r.s.inFlight(deferredTask, model.LeaseReview) {
			t.Fatal("a review runs on the answer of the old head's read")
		}
		g.release(1)
		r.step(t)
		if !r.s.inFlight(deferredTask, model.LeaseReview) {
			t.Error("no review runs on the answer of the new head's read")
		}
		<-r.s.done
		if got := rv.reviewed(); len(got) != 1 {
			t.Errorf("reviewed = %v, want one", got)
		}
	})
}

// see SCENARIOS AW-74
func TestFreshReviewWaitsForDecisionsRead(t *testing.T) {
	parallel(t)
	t.Run("AW-74_a_fresh_review_holds_the_queued_task_while_the_description_is_read", func(t *testing.T) {
		r, rv := freshRig(t, 0, nil)
		r.decisions = &fakeDecisions{}
		r.start()
		run := r.startPR("a1", "")
		r.pauseOnReview(run)
		rv.setReadyFrom(2)
		rv.setPosts(greenAt("h1"))
		r.resumeTask("a1")
		next := RunID("a1", 2)
		r.until(r.runIn(next, model.RunWorking))
		if got := rv.reviewed(); len(got) != 2 {
			t.Errorf("reviewed heads = %v, want two before the worker starts", got)
		}
	})
	t.Run("AW-74_a_restart_keeps_the_fresh_review_ahead_of_the_worker", func(t *testing.T) {
		r, rv := freshRig(t, 0, factBroken, []model.Blocker{openBlocker("B1", model.BlockerMustFix)})
		r.decisions = &fakeDecisions{}
		rv.setFactsNow("h1", factBroken)
		r.start()
		run := r.startPR("a1", "")
		r.pauseOnReview(run)
		r.quiet()
		rv.setReadyFrom(2)
		rv.setPosts(greenAt("h1"))
		rv.setFactsNow("h1", factOK)
		r.restart()
		r.until(r.runIn(RunID("a1", 2), model.RunWorking))
		if got := rv.reviewed(); len(got) != 2 {
			t.Errorf("reviewed heads = %v, want two before the worker starts", got)
		}
	})
}

// see SCENARIOS AW-74
func TestFreshReviewHoldEndsWithoutAReview(t *testing.T) {
	parallel(t)
	t.Run("AW-74_a_rate_hold_that_begins_during_the_read_holds_the_task_until_it_ends", func(t *testing.T) {
		g := newGatedDecisions()
		r, rv := decisionSite(t, nil, "")
		r.s.d.Decisions = g
		if _, err := r.s.holdFresh(t.Context(), r.p, r.run, heldPR, headFirst); err != nil {
			t.Fatal(err)
		}
		<-g.entered
		if err := r.s.startRateHold(t.Context(), r.p, r.run, epoch.Add(resetIn)); err != nil {
			t.Fatal(err)
		}
		g.release(0)
		r.step(t)
		if got := rv.reviewed(); len(got) != 0 {
			t.Errorf("reviewed = %v, want none during the hold", got)
		}
		if !r.s.fresh.hold[deferredTask] || !r.s.fresh.until[deferredTask].Equal(r.s.rateHoldEnd(r.p)) {
			t.Errorf("hold = %v until %v, want held until the end of the rate hold %v", r.s.fresh.hold[deferredTask],
				r.s.fresh.until[deferredTask], r.s.rateHoldEnd(r.p))
		}
	})
	t.Run("AW-74_an_answer_for_another_head_starts_the_review_of_the_held_task", func(t *testing.T) {
		g := newGatedDecisions()
		r, rv := decisionSite(t, nil, "")
		r.s.d.Decisions, g.head = g, headOther
		if _, err := r.s.holdFresh(t.Context(), r.p, r.run, heldPR, headFirst); err != nil {
			t.Fatal(err)
		}
		<-g.entered
		g.release(0)
		r.step(t)
		if !r.s.inFlight(deferredTask, model.LeaseReview) || !r.s.fresh.hold[deferredTask] {
			t.Errorf("review in flight = %v, hold = %v, want the review of the head to run under the hold",
				r.s.inFlight(deferredTask, model.LeaseReview), r.s.fresh.hold[deferredTask])
		}
		<-r.s.done
		if got := rv.reviewed(); len(got) != 1 || got[0] != headFirst {
			t.Errorf("reviewed = %v, want [%s]", got, headFirst)
		}
	})
}

// slotFull is a gate host whose gate return waits for a slot.
type slotFull struct {
	gateHost
	asked int
}

func (h *slotFull) awaitSlot(context.Context, config.Project, model.Run) (bool, error) {
	h.asked++
	return true, nil
}

// see SCENARIOS AW-74
func TestReviewDecisionsBounded(t *testing.T) {
	parallel(t)
	t.Run("AW-74_an_answer_for_another_head_starts_the_review_and_reads_once", func(t *testing.T) {
		dec := &fakeDecisions{head: headOther, missing: []string{decisionItem}}
		r, rv := decisionSite(t, dec, "pane = 'p1'")
		if err := r.s.review(t.Context(), r.p, r.run, heldPR, headFirst); err != nil {
			t.Fatal(err)
		}
		r.step(t) // the answer starts the review
		if !r.s.inFlight(deferredTask, model.LeaseReview) {
			t.Fatal("the answer of another head started no review")
		}
		r.step(t) // the review returns
		for range 3 {
			if err := r.s.review(t.Context(), r.p, r.run, heldPR, headFirst); err != nil {
				t.Fatal(err)
			}
		}
		if got := dec.readCount(); got != 1 {
			t.Errorf("forge reads = %d, want 1: the head is settled after one answer", got)
		}
		if got := rv.reviewed(); len(got) == 0 || got[0] != headFirst {
			t.Errorf("reviewed = %v, want the review of %s as before the read", got, headFirst)
		}
		if evs := r.h.eventsOf(deferredTask, model.EventWorkerNudged); len(evs) != 0 {
			t.Errorf("nudges = %v, want none: the read named another head", evs)
		}
	})
	t.Run("AW-74_the_late_answer_of_a_dropped_read_leaves_a_newer_read_of_the_same_head", func(t *testing.T) {
		g := newGatedDecisions()
		r, _ := decisionSite(t, nil, "")
		r.s.d.Decisions = g
		for _, head := range []string{headFirst, headOther, headFirst} {
			if err := r.s.review(t.Context(), r.p, r.run, heldPR, head); err != nil {
				t.Fatal(err)
			}
			<-g.entered
		}
		g.release(0)
		r.step(t)
		if r.s.inFlight(deferredTask, model.LeaseReview) || len(r.h.eventsOf(deferredTask, model.EventWorkerNudged)) != 0 {
			t.Fatal("the answer of a dropped read was applied")
		}
		g.release(2)
		r.step(t)
		if !r.s.inFlight(deferredTask, model.LeaseReview) {
			t.Error("the newer read of the same head lost its answer")
		}
		g.release(1)
		r.step(t)
		<-r.s.done
	})
	t.Run("AW-74_a_nudge_for_missing_decisions_waits_for_a_free_slot", func(t *testing.T) {
		dec := &fakeDecisions{missing: []string{decisionItem}}
		r, rv := decisionSite(t, dec, "pane = 'p1'")
		host := &slotFull{gateHost: r.s.GateControl.host}
		r.s.GateControl.host = host
		if err := r.s.review(t.Context(), r.p, r.run, heldPR, headFirst); err != nil {
			t.Fatal(err)
		}
		r.step(t)
		if host.asked == 0 {
			t.Error("no slot was asked for the return of the worker")
		}
		if evs := r.h.eventsOf(deferredTask, model.EventWorkerNudged); len(evs) != 0 || len(rv.reviewed()) != 0 {
			t.Errorf("nudges = %v, reviewed = %v; want neither while no slot is free", evs, rv.reviewed())
		}
		if r.s.decided[deferredTask] != "" {
			t.Error("the head is settled although the worker was not sent back")
		}
	})
}
