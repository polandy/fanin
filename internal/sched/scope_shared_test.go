package sched

import (
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/scope"
)

const sharedBaseline = "quality/baseline.json"

var (
	tightBaseline = forge.FilePatch{Path: sharedBaseline,
		Patch: "@@ -1 +1 @@\n-  \"scenario_open\": 116,\n+  \"scenario_open\": 115,\n"}
	looseBaseline = forge.FilePatch{Path: sharedBaseline,
		Patch: "@@ -1 +1 @@\n-  \"scenario_open\": 116,\n+  \"scenario_open\": 117,\n"}
)

// sharedConfig is widenConfig with the baseline as a shared path.
func sharedConfig() config.Config {
	cfg := widenConfig()
	cfg.Projects[0].ScopeSharedPaths = []string{sharedBaseline}
	return cfg
}

// see SCENARIOS SC-34
func TestScopeSharedTightenedSC34(t *testing.T) {
	parallel(t)
	t.Run("SC-34_a_tightened_shared_path_is_never_widened_into_and_the_rest_widens", func(t *testing.T) {
		files := append(slices.Clone(plainFiles), sharedBaseline)
		r, sc := widenRig(t, sharedConfig(), files)
		r.f.patches = []forge.FilePatch{tightBaseline}
		sc.stateFor = func(allowed []string) forge.StatusState {
			if len(scope.Outside(allowed, plainFiles)) == 0 {
				return forge.StatusSuccess
			}
			return forge.StatusFailure
		}
		r.start()
		run := r.startScoped("a1", widenBase)
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		r.drained()
		want := append(slices.Clone(widenBase), plainFiles...)
		if d := cmp.Diff(want, r.task("a1").AllowedPaths); d != "" {
			t.Errorf("allowed_paths (-want +got):\n%s", d)
		}
		if got := r.events("a1", model.EventQuestionAsked); len(got) != 0 {
			t.Errorf("questions asked %q, want none", got)
		}
	})
}

// see SCENARIOS SC-35
func TestScopeSharedLoosenedSC35(t *testing.T) {
	parallel(t)
	t.Run("SC-35_a_loosened_shared_path_goes_to_the_owner_unwidened", func(t *testing.T) {
		files := []string{sharedBaseline}
		r, _ := widenRig(t, sharedConfig(), files)
		r.f.patches = []forge.FilePatch{looseBaseline}
		r.withOwner()
		r.start()
		run := r.startScoped("a1", widenBase)
		r.report(run, donePR)
		r.checkRefused("a1", files, scope.RefusedShared)
		if got := r.task("a1").State; got != model.TaskNeedsOwner {
			t.Errorf("task state = %s, want %s", got, model.TaskNeedsOwner)
		}
	})
}

// see SCENARIOS SC-34
func TestSerialDisjointSharedSC34(t *testing.T) {
	parallel(t)
	t.Run("SC-34_two_tasks_that_share_only_a_shared_path_run_side_by_side", func(t *testing.T) {
		cfg := testConfig()
		p := &cfg.Projects[0]
		p.MaxParallel, p.MaxActivePRs, p.MaxParkedPRs, p.Serial = 2, 2, 2, true
		p.SerialParallel = config.SerialParallelDisjoint
		p.ScopeSharedPaths = []string{sharedBaseline}
		h := newHarness(t, cfg)
		h.start()
		h.addTask(withPaths("a1", "api/", sharedBaseline))
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		h.addTask(withPaths("a2", "web/", sharedBaseline))
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
	})
}
