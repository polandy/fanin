package sched

import (
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clash"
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

const (
	adrPattern = `adr/(\d{4})-`
	adrOld     = "docs/dev/adr/0027-x.md"
	adrNew     = "docs/dev/adr/0028-x.md"
)

// reserveConfig is widenConfig with reserve_numbers on.
func reserveConfig() config.Config {
	cfg := widenConfig()
	cfg.Projects[0].ReserveNumbers = true
	return cfg
}

// gateImplied is what fanin/scope takes as implied for files outside allowed under f: the verdict the widening
// reader follows.
func gateImplied(t *testing.T, f scope.Facts, files []string, patches []forge.FilePatch) []scope.Implied {
	t.Helper()
	series, err := clash.ParseSeries(nil)
	if err != nil {
		t.Fatal(err)
	}
	f.Series = series
	f.Reserved = func() (map[string][]int, error) { return map[string][]int{adrPattern: {28}}, nil }
	f.AtHead = func(string) (bool, error) { return false, nil }
	_, im, err := scope.Resolve(f, scope.Outside(f.Allowed, files), patches)
	if err != nil {
		t.Fatal(err)
	}
	return im
}

// see SCENARIOS CH-106
func TestScopeRenumberedCH106(t *testing.T) {
	t.Run("CH-106_a_file_the_gate_takes_as_renumbered_is_never_widened_into", func(t *testing.T) {
		files := append(slices.Clone(plainFiles), adrNew)
		base := append(slices.Clone(widenBase), adrOld)
		patches := []forge.FilePatch{{Path: adrNew, From: adrOld}}
		r, sc := widenRig(t, reserveConfig(), files)
		r.f.patches = patches
		sc.implied = gateImplied(t, scope.Facts{Allowed: base}, files, patches)
		if len(sc.implied) != 1 {
			t.Fatalf("gate implied %v, want %s", sc.implied, adrNew)
		}
		sc.stateFor = func(allowed []string) forge.StatusState {
			if len(scope.Outside(allowed, plainFiles)) == 0 {
				return forge.StatusSuccess
			}
			return forge.StatusFailure
		}
		r.start()
		run := r.startScoped("a1", base)
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		r.drained()
		if d := cmp.Diff(append(slices.Clone(base), plainFiles...), r.task("a1").AllowedPaths); d != "" {
			t.Errorf("allowed_paths (-want +got):\n%s", d)
		}
	})
}

// see SCENARIOS CH-108
func TestScopeRenumberedStrictCH108(t *testing.T) {
	widened := []struct {
		name    string
		target  string
		patches []forge.FilePatch
	}{
		{"CH-108_A_another_slug_is_widened_as_today", "docs/dev/adr/0028-y.md",
			[]forge.FilePatch{{Path: "docs/dev/adr/0028-y.md", From: adrOld}}},
		{"CH-108_B_two_targets_of_one_source_are_widened_as_today", adrNew,
			[]forge.FilePatch{{Path: adrNew, Added: true}, {Path: "docs/dev/adr/0029-x.md", Added: true},
				{Path: adrOld, Deleted: true}}},
	}
	for _, tt := range widened {
		t.Run(tt.name, func(t *testing.T) {
			files := []string{tt.target}
			base := append(slices.Clone(widenBase), adrOld)
			r, sc := widenRig(t, reserveConfig(), files)
			r.f.patches = tt.patches
			sc.implied = gateImplied(t, scope.Facts{Allowed: base}, files, tt.patches)
			r.start()
			run := r.startScoped("a1", base)
			r.report(run, donePR)
			r.until(r.taskIn("a1", model.TaskDone))
			r.drained()
			if d := cmp.Diff(append(slices.Clone(base), tt.target), r.task("a1").AllowedPaths); d != "" {
				t.Errorf("allowed_paths (-want +got):\n%s", d)
			}
		})
	}
	t.Run("CH-108_C_a_secret_like_file_goes_to_the_owner", func(t *testing.T) {
		const old, target = "docs/dev/adr/0027-secret.md", "docs/dev/adr/0028-secret.md"
		files := []string{target}
		base := append(slices.Clone(widenBase), old)
		patches := []forge.FilePatch{{Path: target, From: old}}
		r, sc := widenRig(t, reserveConfig(), files)
		r.f.patches = patches
		sc.implied = gateImplied(t, scope.Facts{Allowed: base}, files, patches)
		r.withOwner()
		r.start()
		run := r.startScoped("a1", base)
		r.report(run, donePR)
		r.checkRefusedFrom("a1", base, files, scope.RefusedProtected)
	})
	t.Run("CH-108_D_a_loosened_shared_target_goes_to_the_owner", func(t *testing.T) {
		files := []string{adrNew}
		base := append(slices.Clone(widenBase), adrOld)
		patches := []forge.FilePatch{{Path: adrNew, From: adrOld, Patch: "@@ -1 +1,2 @@\n+loosen\n"}}
		cfg := reserveConfig()
		cfg.Projects[0].ScopeSharedPaths = []string{adrNew}
		r, sc := widenRig(t, cfg, files)
		r.f.patches = patches
		sc.implied = gateImplied(t, scope.Facts{Allowed: base, Shared: []string{adrNew}}, files, patches)
		r.withOwner()
		r.start()
		run := r.startScoped("a1", base)
		r.report(run, donePR)
		r.checkRefusedFrom("a1", base, files, scope.RefusedShared)
	})
}
