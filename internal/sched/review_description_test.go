package sched

import (
	"context"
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
		r.until(func() bool { return len(rv.reviewed()) == 2 })
		if got := len(r.rt.sent(run.Worker.Agent)); got != 1 {
			t.Errorf("OC-30: nudges = %d, want 1: a new description reviews again, it does not nudge again", got)
		}
	})
}
