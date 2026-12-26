package sched

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
)

// see SCENARIOS GH-59
func TestNeverStartedIsPRScoped(t *testing.T) {
	parallel(t)
	completed := forge.RunState{LastActivity: epoch}
	t.Run("GH-59_a_head_behind_the_base_is_asked_to_catch_up_without_a_hold", func(t *testing.T) {
		r := prRig(t, brokenGateConfig(), unpostedPR())
		r.f.setRuns(completed)
		r.f.behind = 3
		r.withOwner()
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.logged(GateWaits))
		r.advance(30 * time.Minute)
		catchUp := "behind " + baseMain + ": merge " + baseMain + " into the branch and push"
		r.until(func() bool {
			return slices.ContainsFunc(r.rt.sent(run.Worker.Agent), func(m string) bool { return strings.Contains(m, catchUp) })
		})
		r.until(r.runIn(run.ID, model.RunWorking))
		if hs := r.holds(); len(hs) != 0 {
			t.Errorf("holds = %+v, want none", hs)
		}
		if n := r.questionsOf("a1"); n != 0 {
			t.Errorf("open questions of a1 = %d, want none", n)
		}
	})
	for _, tc := range []struct {
		name  string
		start func(r *mergeRig) model.Run
	}{
		{"GH-59_a_current_head_whose_check_never_started_asks_the_owner_for_this_PR_only",
			func(r *mergeRig) model.Run { return r.startPR("a1", "") }},
		{"GH-59_an_analysis_PR_whose_check_never_started_asks_the_owner_for_this_PR_only",
			func(r *mergeRig) model.Run { return r.startAnalysis("a1") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := prRig(t, brokenGateConfig(), unpostedPR())
			r.f.setRuns(completed)
			r.withOwner()
			r.start()
			run := tc.start(r)
			r.report(run, donePR)
			r.until(r.logged(GateWaits))
			r.advance(30 * time.Minute)
			r.until(r.taskIn("a1", model.TaskNeedsOwner))
			cause := "required check " + unpostedCheck + " never started"
			if d := r.lastDetail("a1"); !strings.Contains(d, cause) || strings.Contains(d, "fanin hold lift") {
				t.Errorf("task detail = %q, want %q and no hold", d, cause)
			}
			if hs := r.holds(); len(hs) != 0 {
				t.Errorf("holds = %+v, want none: the verdict is the PR's, not the project's", hs)
			}
			if n := r.holdsSet(); n != 0 {
				t.Errorf("hold_set events = %d, want none", n)
			}

			other := ownerTask("a2")
			r.addTask(other)
			r.until(r.runIn(RunID("a2", 1), model.RunWorking))
		})
	}
}
