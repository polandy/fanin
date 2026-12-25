package sched

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/scope"
	"github.com/polandy/fanin/internal/store"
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

// see SCENARIOS CH-95
func TestScopeRenumberedCH95(t *testing.T) {
	t.Run("CH-95_a_file_renamed_to_the_reserved_number_is_never_widened_into", func(t *testing.T) {
		files := append(slices.Clone(plainFiles), adrNew)
		r, sc := widenRig(t, reserveConfig(), files)
		r.f.patches = []forge.FilePatch{{Path: adrNew, From: adrOld}}
		sc.stateFor = func(allowed []string) forge.StatusState {
			if len(scope.Outside(allowed, plainFiles)) == 0 {
				return forge.StatusSuccess
			}
			return forge.StatusFailure
		}
		r.start()
		base := append(slices.Clone(widenBase), adrOld)
		run := r.startScoped("a1", base)
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.ReserveNumber(ctx, projAlpha, adrPattern, "a1", 27)
			return err
		})
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		r.drained()
		want := append(slices.Clone(base), plainFiles...)
		if d := cmp.Diff(want, r.task("a1").AllowedPaths); d != "" {
			t.Errorf("allowed_paths (-want +got):\n%s", d)
		}
	})
}

// see SCENARIOS CH-96
func TestScopeRenumberedCH96(t *testing.T) {
	t.Run("CH-96_a_file_renamed_to_an_unreserved_number_is_widened_as_today", func(t *testing.T) {
		files := []string{adrNew}
		r, _ := widenRig(t, reserveConfig(), files)
		r.f.patches = []forge.FilePatch{{Path: adrNew, From: adrOld}}
		r.start()
		base := append(slices.Clone(widenBase), adrOld)
		run := r.startScoped("a1", base)
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		r.drained()
		if d := cmp.Diff(append(slices.Clone(base), adrNew), r.task("a1").AllowedPaths); d != "" {
			t.Errorf("allowed_paths (-want +got):\n%s", d)
		}
	})
}

// see SCENARIOS CH-98
func TestPRScopeFactsCH98(t *testing.T) {
	r, _ := widenRig(t, reserveConfig(), nil)
	p := reserveConfig().Projects[0]
	p.ClashSeries = []string{"no-group"}
	if _, err := r.s.prScopeFacts(t.Context(), p, model.Task{ID: "a1"}); err == nil {
		t.Fatal("prScopeFacts accepted a series without a capture group")
	}
	p.ClashSeries = nil
	f, err := r.s.prScopeFacts(t.Context(), p, model.Task{ID: "a1"})
	if err != nil || len(f.Series) == 0 {
		t.Fatalf("prScopeFacts = %+v, %v, want the default series", f, err)
	}
	errClosed := errors.New("store closed")
	r.f.files, r.f.patches = []string{adrNew}, []forge.FilePatch{{Path: adrNew, From: adrOld}}
	f.Allowed = []string{adrOld}
	f.Reserved = func() (map[string][]int, error) { return nil, errClosed }
	if _, err := prFilesOutside(t.Context(), r.f, gate.Target{Repo: repoAlpha, Number: prNumber}, f); !errors.Is(err,
		errClosed) {
		t.Fatalf("prFilesOutside = %v, want %v: an unreadable reservation fails closed", err, errClosed)
	}
}

// see SCENARIOS CH-97
func TestPRScopeFactsGuardCH97(t *testing.T) {
	r, _ := widenRig(t, reserveConfig(), nil)
	p := reserveConfig().Projects[0]
	r.f.files, r.f.patches = []string{adrNew}, []forge.FilePatch{{Path: adrNew, From: adrOld}}
	target := gate.Target{Repo: repoAlpha, Number: prNumber}
	held := func() (map[string][]int, error) { return map[string][]int{adrPattern: {28}}, nil }
	f, err := r.s.prScopeFacts(t.Context(), p, model.Task{ID: "a1", AllowedPaths: []string{adrOld}})
	if err != nil {
		t.Fatal(err)
	}
	f.Reserved = held
	if out, err := prFilesOutside(t.Context(), r.f, target, f); err != nil || len(out) != 0 {
		t.Fatalf("prFilesOutside = %v, %v, want none without a guard path", out, err)
	}
	p.Quality = &config.Quality{GuardPaths: []string{"docs/dev/adr/"}}
	if f, err = r.s.prScopeFacts(t.Context(), p, model.Task{ID: "a1", AllowedPaths: []string{adrOld}}); err != nil {
		t.Fatal(err)
	}
	f.Reserved = held
	out, err := prFilesOutside(t.Context(), r.f, target, f)
	if d := cmp.Diff([]string{adrNew}, out); err != nil || d != "" {
		t.Fatalf("prFilesOutside = %v (-want +got):\n%s: a guard-path file stays outside as at the gate", err, d)
	}
}
