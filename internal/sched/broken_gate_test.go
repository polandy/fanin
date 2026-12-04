package sched

import (
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
)

const projGamma, pathGamma = "gamma", "/r/gamma"

// unpostedCheck is the required check nobody posts.
const unpostedCheck = "deploy"

// brokenGateConfig is mergeConfig with alpha's gate waiting once and a second fanin project gamma.
func brokenGateConfig() config.Config {
	cfg := mergeConfig()
	cfg.Projects[0].Gate = config.Gate{GitHub: config.GitHubGate{WatchTimeout: config.Duration(30 * time.Minute),
		MaxWaits: 1, MaxWatchFailures: 1, RequiredWait: config.Duration(15 * time.Minute)}}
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
		{"GH-20_a_required_check_nobody_posts_stops_the_project", "required check " + unpostedCheck + " never started",
			func(t *testing.T) *mergeRig {
				r := prRig(t, brokenGateConfig(), unpostedPR())
				r.withOwner()
				r.start()
				run := r.startPR("a1", "")
				r.report(run, donePR)
				r.until(r.logged(GateWaits))
				r.advance(30 * time.Minute)
				return r
			}},
		{"GH-20_an_analysis_PR_with_a_required_check_nobody_posts_stops_the_project", "required check " + unpostedCheck + " never started",
			func(t *testing.T) *mergeRig {
				r := prRig(t, brokenGateConfig(), unpostedPR())
				r.withOwner()
				r.start()
				run := r.startAnalysis("a1")
				r.report(run, donePR)
				r.until(r.logged(GateWaits))
				r.advance(30 * time.Minute)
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
