package sched

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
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
