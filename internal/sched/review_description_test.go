package sched

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/review"
)

// The titles of the PR before and after the worker edits it.
const (
	titleBefore = "before"
	titleAfter  = "after"
)

// livePR is a PRViews whose title the test changes between rounds.
type livePR struct {
	mu    sync.Mutex
	title string
}

func (l *livePR) PRView(context.Context, config.Project, int) (forge.PR, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return forge.PR{Title: l.title}, nil
}

func (l *livePR) set(title string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.title = title
}

// see SCENARIOS OC-30
func TestDescriptionBlocker(t *testing.T) {
	parallel(t)
	desc := openBlocker("D1", model.BlockerDescription)
	t.Run("OC-30_the_nudge_asks_for_the_description_fix", func(t *testing.T) {
		r, rv := blockerRig(t, []model.Blocker{desc})
		rv.desc = review.Fingerprint(forge.PR{Title: titleBefore})
		r.prs = &livePR{title: titleBefore}
		r.start()
		run := r.startPR("a1", "")
		if got := r.blockerRoundText(run, 1); !strings.Contains(got, DescriptionHint) {
			t.Errorf("OC-30: nudge lacks %q:\n%s", DescriptionHint, got)
		}
	})
	t.Run("OC-30_a_changed_description_runs_the_review_again_without_a_second_nudge", func(t *testing.T) {
		r, rv := blockerRig(t, []model.Blocker{desc}, []model.Blocker{desc})
		rv.desc = review.Fingerprint(forge.PR{Title: titleBefore})
		live := &livePR{title: titleBefore}
		r.prs = live
		r.start()
		run := r.startPR("a1", "")
		r.blockerRound(run, 1)
		live.set(titleAfter)
		r.report(run, donePR)
		r.until(reviewedAgain(rv))
		if got := len(r.rt.sent(run.Worker.Agent)); got != 1 {
			t.Errorf("OC-30: nudges = %d, want 1: a new description reviews again, it does not nudge again", got)
		}
	})
}

// reviewedAgain holds from the second review on: the fake's fixed fingerprint keeps reviewing, so a count can pass 2.
func reviewedAgain(rv *fakeReviewer) func() bool {
	return func() bool { return len(rv.reviewed()) >= 2 }
}

// descRestartRig runs one description-only red review, then restarts fanind with the live title set to title.
func descRestartRig(t *testing.T, title string) (*mergeRig, *fakeReviewer, model.Run) {
	t.Helper()
	return descRestartRound(t, title, []model.Blocker{openBlocker("D1", model.BlockerDescription)})
}

// descRestartRound is descRestartRig for a not-ready review that returns round (nil: no blockers).
func descRestartRound(t *testing.T, title string, round []model.Blocker) (*mergeRig, *fakeReviewer, model.Run) {
	t.Helper()
	r, rv := blockerRig(t, round, round)
	rv.desc = review.Fingerprint(forge.PR{Title: titleBefore})
	live := &livePR{title: titleBefore}
	r.prs = live
	r.start()
	run := r.startPR("a1", "")
	r.blockerRound(run, 1)
	r.quiet()
	r.restart()
	live.set(title)
	return r, rv, r.run(run.ID)
}

// see SCENARIOS OC-30
func TestDescriptionBlockerRestart(t *testing.T) {
	parallel(t)
	t.Run("OC-30_a_changed_description_reviews_again_after_a_restart", func(t *testing.T) {
		r, rv, run := descRestartRig(t, titleAfter)
		r.report(run, donePR)
		r.until(reviewedAgain(rv))
	})
	t.Run("OC-30_an_unchanged_description_does_not_review_again_after_a_restart", func(t *testing.T) {
		r, rv, run := descRestartRig(t, titleBefore)
		r.report(run, donePR)
		r.quiet()
		if got := len(rv.reviewed()); got != 1 {
			t.Errorf("OC-30: reviews = %d, want 1: the description did not change", got)
		}
	})
}

// see SCENARIOS OC-30
func TestDescriptionRestartKeepsHint(t *testing.T) {
	parallel(t)
	t.Run("OC-30_the_description_hint_survives_a_restart", func(t *testing.T) {
		r, _, run := descRestartRig(t, titleBefore)
		r.report(run, donePR)
		if got := r.nudgedWith(run, 1); !strings.Contains(got, DescriptionHint) {
			t.Errorf("OC-30: nudge after a restart lacks %q:\n%s", DescriptionHint, got)
		}
	})
	t.Run("OC-30_a_not_ready_review_without_blockers_keeps_its_fingerprint_over_a_restart", func(t *testing.T) {
		r, rv, run := descRestartRound(t, titleAfter, nil)
		r.report(run, donePR)
		r.until(reviewedAgain(rv))
	})
	t.Run("OC-30_an_unchanged_description_without_blockers_does_not_review_again_after_a_restart", func(t *testing.T) {
		r, rv, run := descRestartRound(t, titleBefore, nil)
		r.report(run, donePR)
		r.quiet()
		if got := len(rv.reviewed()); got != 1 {
			t.Errorf("OC-30: reviews = %d, want 1: the description did not change", got)
		}
	})
}

// see SCENARIOS OC-30
func TestDescriptionSeenCleared(t *testing.T) {
	parallel(t)
	t.Run("OC-30_a_ready_review_clears_the_stored_description", func(t *testing.T) {
		r, rv := blockerRig(t, []model.Blocker{openBlocker("D1", model.BlockerDescription)}, nil)
		rv.desc = review.Fingerprint(forge.PR{Title: titleBefore})
		rv.readyFrom = 2
		live := &livePR{title: titleBefore}
		r.prs = live
		r.start()
		run := r.startPR("a1", "")
		r.blockerRound(run, 1)
		if got, err := r.st.DescriptionSeen(t.Context(), projAlpha, 42); err != nil || got == "" {
			t.Fatalf("OC-30: stored description = %q, %v; want the fingerprint of round 1", got, err)
		}
		live.set(titleAfter)
		r.report(run, donePR)
		r.until(reviewedAgain(rv))
		r.until(func() bool {
			got, err := r.st.DescriptionSeen(t.Context(), projAlpha, 42)
			return err == nil && got == ""
		})
	})
}

// errView is a PRViews whose read always fails.
type errView struct{}

func (errView) PRView(context.Context, config.Project, int) (forge.PR, error) {
	return forge.PR{}, errors.New("forge down")
}

// see SCENARIOS OC-30
func TestDescriptionChangedUnreadable(t *testing.T) {
	t.Run("OC-30_an_unreadable_PR_is_no_description_change", func(t *testing.T) {
		id := model.TaskID("t1")
		s := wired(&Scheduler{
			d:          Deps{PRs: errView{}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))},
			descReview: map[model.TaskID]string{id: "seen"},
		})
		if s.descriptionChanged(context.Background(), config.Project{Name: "p"}, model.Run{TaskID: id}, 1) {
			t.Error("OC-30: an unreadable PR counted as a changed description, want no re-review")
		}
		if _, ok := s.descReview[id]; !ok {
			t.Error("OC-30: the seen description was dropped on a read error, want it kept for the next try")
		}
	})
}

// see SCENARIOS OC-30
func TestDescriptionEditAfterNotReady(t *testing.T) {
	parallel(t)
	mixed := []model.Blocker{openBlocker("M1", model.BlockerMustFix)}
	for name, rounds := range map[string][][]model.Blocker{
		"a_mixed_blocker": {mixed, mixed},
		"no_blockers":     {nil, nil},
	} {
		t.Run("OC-30_"+name+"_a_body_edit_on_the_same_head_reviews_again", func(t *testing.T) {
			r, rv := blockerRig(t, rounds...)
			rv.desc = review.Fingerprint(forge.PR{Title: titleBefore})
			live := &livePR{title: titleBefore}
			r.prs = live
			r.start()
			run := r.startPR("a1", "")
			r.blockerRound(run, 1)
			live.set(titleAfter)
			r.report(run, donePR)
			r.until(reviewedAgain(rv))
		})
		t.Run("OC-30_"+name+"_no_body_edit_reviews_once", func(t *testing.T) {
			r, rv := blockerRig(t, rounds...)
			rv.desc = review.Fingerprint(forge.PR{Title: titleBefore})
			r.prs = &livePR{title: titleBefore}
			r.start()
			run := r.startPR("a1", "")
			r.blockerRound(run, 1)
			r.report(run, donePR)
			r.quiet()
			if got := len(rv.reviewed()); got != 1 {
				t.Errorf("OC-30: reviews = %d, want 1: the description did not change", got)
			}
		})
	}
}
