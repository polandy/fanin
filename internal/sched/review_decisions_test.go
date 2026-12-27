package sched

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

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
}

func (f *fakeDecisions) Missing(context.Context, model.Run, int) (model.DescriptionRead, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	return model.DescriptionRead{Head: headFirst, Missing: f.missing}, f.err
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
