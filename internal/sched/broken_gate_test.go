package sched

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/verify/featuremap"
)

const projGamma, pathGamma = "gamma", "/r/gamma"

// unpostedCheck is the required check nobody posts.
const unpostedCheck = "deploy"

// brokenGateConfig is mergeConfig with alpha's gate waiting once and a second fanin project gamma.
func brokenGateConfig() config.Config {
	cfg := mergeConfig()
	cfg.Projects[0].Gate = config.Gate{GitHub: config.GitHubGate{WatchTimeout: config.Duration(30 * time.Minute),
		MaxWaits: 1, RequiredWait: config.Duration(15 * time.Minute)}}
	gamma := cfg.Projects[0]
	gamma.Name, gamma.Path = projGamma, pathGamma
	cfg.Projects = append(cfg.Projects, gamma)
	return cfg
}

// unpostedPR is greenPR with a required deploy check nobody ever posts.
func unpostedPR() forge.PR {
	pr := greenPR()
	pr.Checks = append(pr.Checks, forge.Check{Name: unpostedCheck, State: forge.CheckPending, Expected: true})
	return pr
}

// holdsSet counts every hold_set event.
func (r *mergeRig) holdsSet() int {
	r.t.Helper()
	evs, err := r.st.EventsAfter(r.t.Context(), 0, 10_000)
	if err != nil {
		r.t.Fatal(err)
	}
	n := 0
	for _, ev := range evs {
		if ev.Type == model.EventHoldSet {
			n++
		}
	}
	return n
}

// see SCENARIOS GH-20
func TestBrokenGate(t *testing.T) {
	parallel(t)
	for _, tc := range []struct {
		name  string
		cause string
		rig   func(t *testing.T) *mergeRig
	}{
		{"GH-20_a_review_that_fails_every_attempt_stops_the_project", "failed 3 of 3 times",
			func(t *testing.T) *mergeRig {
				r, rv := reviewRig(t, brokenGateConfig(), noReviewPR(headFirst))
				for range ReviewAttempts {
					rv.errs = append(rv.errs, errReview)
				}
				r.withOwner()
				r.start()
				run := r.startPR("a1", "")
				r.report(run, donePR)
				failures := r.failures()
				for i := 1; i < ReviewAttempts; i++ {
					r.until(func() bool { return failures() == i })
					r.advance(gate.RetryInterval)
				}
				return r
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := tc.rig(t)
			r.until(r.taskIn("a1", model.TaskNeedsOwner))
			hs := r.holds()
			if len(hs) != 1 || hs[0].Kind != model.HoldStop {
				t.Fatalf("holds = %+v, want one %s hold on %s", hs, model.HoldStop, projAlpha)
			}
			lift := "fanin hold lift " + hs[0].ID
			detail := r.lastDetail("a1")
			if !strings.Contains(detail, tc.cause) || !strings.Contains(detail, lift) {
				t.Errorf("task detail = %q, want %q and %q", detail, tc.cause, lift)
			}
			q := r.stuckQuestion("a1")
			if !strings.Contains(q.Question, tc.cause) || !strings.Contains(q.Question, lift) {
				t.Errorf("question = %q, want %q and %q", q.Question, tc.cause, lift)
			}

			next := ownerTask("a2")
			next.PR = prNumber
			r.addTask(next)
			other := ownerTask("g1")
			other.Project = projGamma
			r.addTask(other)
			r.until(r.runIn(RunID("g1", 1), model.RunWorking))
			r.advance(gate.RetryInterval)
			r.advance(30 * time.Minute)
			if runs := r.runs("a2"); len(runs) != 0 {
				t.Errorf("a2 runs = %d, want none while %s is held", len(runs), projAlpha)
			}
			if n := r.questionsOf("a1"); n != 1 {
				t.Errorf("open questions of a1 = %d, want 1", n)
			}
			if got := r.holds(); len(got) != 1 || got[0].ID != hs[0].ID {
				t.Errorf("holds after more ticks = %+v, want only %s", got, hs[0].ID)
			}
			if n := r.holdsSet(); n != 1 {
				t.Errorf("hold_set events = %d, want one", n)
			}

			if err := r.owner().LiftHold(t.Context(), hs[0].ID); err != nil {
				t.Fatal(err)
			}
			r.until(r.runIn(RunID("a2", 1), model.RunWorking))
		})
	}
}

// featureMapBlocker is fanind's own blocker for an invalid feature map the PR changes.
func featureMapBlocker() model.Blocker {
	return review.FeatureMapBlocker(".claude/skills/verify-web/features", []string{"x.md"},
		fmt.Errorf("%w: x.md key paths: 22 entries", featuremap.ErrInvalid), "3d993e4d0a1b")
}

// see SCENARIOS VF-67
func TestReviewInvalidFeatureMapVF67(t *testing.T) {
	parallel(t)
	fm := featureMapBlocker()
	t.Run("VF-67_fanind's_feature_map_blocker_is_a_review_round_without_a_stop_hold", func(t *testing.T) {
		r, _ := blockerRig(t, []model.Blocker{fm})
		r.start()
		run := r.startPR("a1", "")
		text := r.blockerRoundText(run, 1)
		if !strings.Contains(text, reviewNote) {
			t.Errorf("nudge = %q, want the review", text)
		}
		if got := r.ledgerOf(prNumber); len(got) != 1 || got[0].ID != fm.ID {
			t.Errorf("blocker ledger = %+v, want %s", got, fm.ID)
		}
		if hs, n := r.holds(), r.holdsSet(); len(hs) != 0 || n != 0 {
			t.Errorf("holds = %+v, hold_set events = %d; want none", hs, n)
		}
		if got := r.task("a1").State; got != model.TaskRunning {
			t.Errorf("task state = %s, want %s", got, model.TaskRunning)
		}
	})
	t.Run("VF-67_raised_in_round_2_after_an_accepted_owner_decision_it_posts_no_success_and_merges_nothing", func(t *testing.T) {
		r, rv := blockerRig(t,
			[]model.Blocker{openBlocker("B1", model.BlockerOwnerDecision), openBlocker("B2", model.BlockerMustFix)},
			[]model.Blocker{doneBlocker("B2"), fm})
		r.withOwner()
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskPaused))
		answer(t, r.questions.(*owner.Service), "a1", r.openQuestion("a1"), "2")
		r.until(r.runIn(run.ID, model.RunWorking))
		r.f.answer(noReviewPR("h2"))
		r.reportEdited(run)
		r.until(func() bool { return len(rv.reviewed()) == 2 })
		r.until(r.runIn(run.ID, model.RunWorking))
		if got := r.statusOf(prNumber, fm.ID); got != model.BlockerOpen {
			t.Errorf("%s = %s, want %s", fm.ID, got, model.BlockerOpen)
		}
		for _, b := range r.ledgerOf(prNumber) {
			if b.ID == fm.ID && b.Class != model.BlockerMustFix {
				t.Errorf("%s class = %s, want %s", fm.ID, b.Class, model.BlockerMustFix)
			}
		}
		if got := rv.accepted(); len(got) != 0 {
			t.Errorf("accepted heads = %q, want none", got)
		}
		r.noMerge()
	})
	t.Run("VF-67_an_invalid_map_the_PR_does_not_change_still_breaks_the_gate", func(t *testing.T) {
		cause := fmt.Errorf("%w: project %q feature map: %w", review.ErrEvidence, projAlpha, featuremap.ErrInvalid)
		r, rv := reviewRig(t, mergeConfig(), noReviewPR(headFirst))
		for range ReviewAttempts {
			rv.errs = append(rv.errs, cause)
		}
		r.withOwner()
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		failures := r.failures()
		for i := 1; i < ReviewAttempts; i++ {
			r.until(func() bool { return failures() == i })
			r.advance(gate.RetryInterval)
		}
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		hs := r.holds()
		if len(hs) != 1 || hs[0].Kind != model.HoldStop || !strings.HasPrefix(hs[0].Reason, BrokenGateReason) {
			t.Errorf("holds = %+v, want one broken gate stop hold", hs)
		}
	})
}
